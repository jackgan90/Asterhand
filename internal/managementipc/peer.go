package managementipc

import (
	"context"
	"io"
	"sync"
)

type delivery struct {
	data    []byte
	control bool
	ack     chan error
}

// Peer has one reader and one writer pump. Any goroutine can submit a message.
// The process owner closes both inherited pipes to unblock I/O on teardown.
type Peer struct {
	in              receiver
	out             io.Writer
	source          header
	normal, control chan delivery
	done            chan struct{}
	mu              sync.Mutex
	started         bool
	ready           bool // reader-owned, node side only
}

// NewNode binds a fresh child to the session and epoch chosen by the node.
// The node must send Initialize first.
func NewNode(r io.Reader, w io.Writer, session string, epoch uint64) *Peer {
	return newPeer(receiver{reader: r, expect: header{Version, session, epoch, FromHost}}, w, FromNode)
}

// AcceptHost consumes the one-time Initialize handshake from the node.
func AcceptHost(r io.Reader, w io.Writer) (*Peer, Message, error) {
	in := receiver{reader: r}
	m, err := in.read()
	if err != nil {
		return nil, Message{}, err
	}
	if m.Type != Initialize {
		return nil, Message{}, ErrProtocol
	}
	return newPeer(in, w, FromHost), m, nil
}

func newPeer(in receiver, w io.Writer, from Direction) *Peer {
	source := in.expect
	source.From = from
	p := &Peer{
		in:      in,
		out:     w,
		source:  source,
		normal:  make(chan delivery, 16),
		control: make(chan delivery, 16),
		done:    make(chan struct{}),
	}
	go p.run()
	return p
}

func (p *Peer) Done() <-chan struct{} { return p.done }

func (p *Peer) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.done:
	default:
		close(p.done)
	}
	return nil
}

// Read must be called serially. A protocol or pipe failure ends the session.
func (p *Peer) Read() (Message, error) {
	select {
	case <-p.done:
		return Message{}, io.ErrClosedPipe
	default:
	}
	m, err := p.in.read()
	if err == nil {
		expectReady := p.source.From == FromNode && !p.ready
		if m.Type == Initialize || (m.Type == Ready) != expectReady {
			err = ErrProtocol
		}
	}
	if err != nil {
		p.Close()
		return Message{}, err
	}
	p.ready = true
	return m, nil
}

// Send snapshots the message and enqueues it without blocking on pipe I/O.
// A full normal lane never consumes capacity reserved for control messages.
func (p *Peer) Send(m Message) error {
	return p.enqueue(m, nil)
}

// SendAndWait additionally waits for this message's last frame to be written.
// Cancelling the wait does not retract or retry a submitted message.
func (p *Peer) SendAndWait(ctx context.Context, m Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ack := make(chan error, 1)
	if err := p.enqueue(m, ack); err != nil {
		return err
	}
	select {
	case err := <-ack:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-p.done:
		select {
		case err := <-ack:
			return err
		default:
			return io.ErrClosedPipe
		}
	}
}

func (p *Peer) enqueue(m Message, ack chan error) error {
	data, err := encode(p.source, m)
	if err != nil {
		return err
	}
	d := delivery{data: data, control: m.control(), ack: ack}
	queue := p.normal
	if d.control {
		queue = p.control
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.done:
		return io.ErrClosedPipe
	default:
	}
	// Only the first message may be the sender's handshake.
	handshake := m.Type == Initialize || m.Type == Ready
	if needHandshake := !p.started; handshake != needHandshake {
		return ErrProtocol
	}
	select {
	case queue <- d:
		p.started = true
		return nil
	default:
		return ErrQueueFull
	}
}

func (p *Peer) run() {
	defer p.Close()
	for {
		var d delivery
		select {
		case <-p.done:
			return
		case d = <-p.control:
		default:
			select {
			case <-p.done:
				return
			case d = <-p.control:
			case d = <-p.normal:
			}
		}
		if err := p.write(d); err != nil {
			return
		}
	}
}

// One writer owns both lanes. On each normal chunk boundary it drains the
// control lane before writing any more bytes of the bulk transfer.
func (p *Peer) write(d delivery) error {
	var err error
	if len(d.data) <= MaxFrameBytes {
		err = writeFrame(p.out, d.data)
	} else {
		for offset := 0; offset < len(d.data); offset += pieceBytes {
			if !d.control {
				if err = p.drainControl(); err != nil {
					break
				}
			}
			if err = p.source.writePiece(p.out, d.data, offset, d.control); err != nil {
				break
			}
		}
	}
	if d.ack != nil {
		d.ack <- err
	}
	return err
}

func (p *Peer) drainControl() error {
	for {
		select {
		case <-p.done:
			return io.ErrClosedPipe
		case d := <-p.control:
			if err := p.write(d); err != nil {
				return err
			}
		default:
			return nil
		}
	}
}
