package managementipc

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"unicode/utf8"
)

// JSON encodes each piece as base64. Leave room in every frame for that
// expansion and a complete session header, including the final short piece.
const pieceBytes = 64 << 10

type header struct {
	Version int       `json:"version"`
	Session string    `json:"session"`
	Epoch   uint64    `json:"epoch"`
	From    Direction `json:"from"`
}

type packet struct {
	header
	Message
	Part *piece `json:"part,omitempty"`
}

type piece struct {
	Control bool   `json:"control,omitempty"`
	Offset  int    `json:"offset"`
	Total   int    `json:"total"`
	Data    []byte `json:"data"`
}

func (h header) valid() bool {
	return h.Version == Version && identifier.MatchString(h.Session) && h.Epoch != 0 &&
		(h.From == FromNode || h.From == FromHost)
}

func encode(h header, m Message) ([]byte, error) {
	if !h.valid() {
		return nil, ErrProtocol
	}
	if err := Validate(m, h.From); err != nil {
		return nil, err
	}
	// This JSON travels over a pipe, not through HTML. Preserve script body
	// budgets when arguments contain literal <, > and &.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(packet{header: h, Message: m}); err != nil {
		return nil, ErrProtocol
	}
	data := bytes.TrimSuffix(buf.Bytes(), []byte{'\n'})
	if len(data) > MaxMessageBytes {
		return nil, ErrTooLarge
	}
	return data, nil
}

func decode(data []byte) (packet, error) {
	var p packet
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if !utf8.Valid(data) || d.Decode(&p) != nil || d.Decode(new(any)) != io.EOF || !p.header.valid() {
		return packet{}, ErrProtocol
	}
	return p, nil
}

func readFrame(r io.Reader) (packet, error) {
	var length [4]byte
	if _, err := io.ReadFull(r, length[:]); err != nil {
		return packet{}, err
	}
	n := binary.LittleEndian.Uint32(length[:])
	if n == 0 || n > MaxFrameBytes {
		return packet{}, ErrProtocol
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(r, data); err != nil {
		return packet{}, err
	}
	return decode(data)
}

func writeFrame(w io.Writer, data []byte) error {
	if len(data) == 0 || len(data) > MaxFrameBytes {
		return ErrProtocol
	}
	var length [4]byte
	binary.LittleEndian.PutUint32(length[:], uint32(len(data)))
	for _, b := range [][]byte{length[:], data} {
		n, err := w.Write(b)
		if err != nil {
			return err
		}
		if n != len(b) {
			return io.ErrShortWrite
		}
	}
	return nil
}

func (h header) writePiece(w io.Writer, data []byte, offset int, control bool) error {
	end := min(offset+pieceBytes, len(data))
	part := &piece{Control: control, Offset: offset, Total: len(data), Data: data[offset:end]}
	b, err := json.Marshal(packet{header: h, Message: Message{Type: Chunk}, Part: part})
	if err != nil {
		return err
	}
	return writeFrame(w, b)
}

// Each lane is FIFO. Only a control message can interrupt normal
// reassembly, so two bounded buffers suffice regardless of request IDs.
type receiver struct {
	reader  io.Reader
	expect  header
	normal  []byte
	control []byte
}

func (r *receiver) read() (Message, error) {
	for {
		p, err := readFrame(r.reader)
		if err != nil {
			return Message{}, err
		}
		// A host learns the session from the inherited node pipe exactly once.
		if r.expect.Version == 0 && p.From == FromNode {
			r.expect = p.header
		}
		if p.header != r.expect {
			return Message{}, ErrProtocol
		}
		if p.Type == Chunk {
			complete, err := r.join(p)
			if err != nil {
				return Message{}, err
			}
			if complete == nil {
				continue
			}
			p = *complete
		}
		if p.Part != nil || len(r.control) != 0 || (len(r.normal) != 0 && !p.Message.control()) {
			return Message{}, ErrProtocol
		}
		if err := Validate(p.Message, p.From); err != nil {
			return Message{}, err
		}
		return p.Message, nil
	}
}

func (r *receiver) join(p packet) (*packet, error) {
	part := p.Part
	if part == nil || p.ID != "" || p.Op != "" || p.Failed || p.Payload != nil ||
		part.Total <= MaxFrameBytes || part.Total > MaxMessageBytes {
		return nil, ErrProtocol
	}
	dst := &r.normal
	if part.Control {
		dst = &r.control
	} else if len(r.control) != 0 {
		return nil, ErrProtocol
	}
	if part.Offset != len(*dst) || len(part.Data) != min(pieceBytes, part.Total-part.Offset) {
		return nil, ErrProtocol
	}
	if part.Offset == 0 {
		*dst = make([]byte, 0, part.Total)
	} else if part.Total != cap(*dst) {
		return nil, ErrProtocol
	}
	*dst = append(*dst, part.Data...)
	if len(*dst) < part.Total {
		return nil, nil
	}
	whole, err := decode(*dst)
	*dst = nil
	if err != nil || whole.header != r.expect || whole.Message.control() != part.Control || whole.Type == Chunk {
		return nil, ErrProtocol
	}
	return &whole, nil
}
