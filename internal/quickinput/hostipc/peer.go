package hostipc

import (
	"context"
	"io"
	"time"
)

// Delivery wraps an outbound host message with an optional write completion signal.
type Delivery struct {
	Message Message
	Written chan error
}

// Peer owns a child host's single writer and bounded command reader.
type Peer struct {
	Ctx      context.Context
	Session  string
	Out      chan Delivery
	In       chan Message
	Failures chan error
}

// NewPeer creates a Peer backed by the inherited parent pipes and starts its
// background reader and writer loops.
func NewPeer(ctx context.Context, input io.Reader, output io.Writer, session string) *Peer {
	p := &Peer{
		Ctx:      ctx,
		Session:  session,
		Out:      make(chan Delivery, 32),
		In:       make(chan Message, 32),
		Failures: make(chan error, 1),
	}
	go p.readLoop(input)
	go p.writeLoop(output)
	return p
}

func (p *Peer) Fail(err error) {
	select {
	case p.Failures <- err:
	default:
	}
}

func (p *Peer) Send(m Message) error { return p.enqueue(Delivery{Message: m}) }

func (p *Peer) enqueue(delivery Delivery) error {
	delivery.Message.Version, delivery.Message.Session = Version, p.Session
	select {
	case p.Out <- delivery:
		return nil
	case <-p.Ctx.Done():
		return p.Ctx.Err()
	default:
		return ErrProtocol
	}
}

func (p *Peer) TerminalFailure(code string) {
	written := make(chan error, 1)
	if p.enqueue(Delivery{Message: Message{Kind: Failure, Code: code}, Written: written}) != nil {
		return
	}
	// Flush the bounded diagnostic before process exit; never wait on a broken
	// parent indefinitely. It contains a fixed error code, not editor text.
	select {
	case <-written:
	case <-p.Ctx.Done():
	case <-time.After(time.Second):
	}
}

func (p *Peer) readLoop(input io.Reader) {
	for {
		m, err := Read(input, false)
		if err != nil {
			p.Fail(err)
			return
		}
		if m.Session != p.Session || m.Kind == Initialize {
			p.Fail(ErrProtocol)
			return
		}
		select {
		case p.In <- m:
		case <-p.Ctx.Done():
			return
		}
	}
}

func (p *Peer) writeLoop(output io.Writer) {
	for {
		select {
		case delivery := <-p.Out:
			err := Write(output, delivery.Message, true)
			if delivery.Written != nil {
				delivery.Written <- err
			}
			if err != nil {
				p.Fail(err)
				return
			}
		case <-p.Ctx.Done():
			return
		}
	}
}
