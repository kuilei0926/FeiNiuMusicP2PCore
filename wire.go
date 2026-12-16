package fnp2p

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const maxFrame = 1 << 20

type field struct {
	number  int
	wire    int
	integer uint64
	data    []byte
}

func fields(b []byte) ([]field, error) {
	var out []field
	for len(b) > 0 {
		tag, n := binary.Uvarint(b)
		if n <= 0 || tag>>3 == 0 || tag>>3 > (1<<29)-1 {
			return nil, errors.New("invalid protobuf tag")
		}
		b = b[n:]
		f := field{number: int(tag >> 3), wire: int(tag & 7)}
		switch f.wire {
		case 0:
			v, n := binary.Uvarint(b)
			if n <= 0 {
				return nil, errors.New("truncated protobuf varint")
			}
			f.integer, b = v, b[n:]
		case 1, 5:
			size := 8
			if f.wire == 5 {
				size = 4
			}
			if len(b) < size {
				return nil, io.ErrUnexpectedEOF
			}
			f.data, b = b[:size], b[size:]
		case 2:
			size, n := binary.Uvarint(b)
			if n <= 0 || size > uint64(len(b)-n) {
				return nil, io.ErrUnexpectedEOF
			}
			b = b[n:]
			f.data, b = b[:int(size)], b[int(size):]
		default:
			return nil, fmt.Errorf("unsupported protobuf wire type %d", f.wire)
		}
		out = append(out, f)
	}
	return out, nil
}

func uintField(number int, v uint64) []byte {
	b := binary.AppendUvarint(nil, uint64(number)<<3)
	return binary.AppendUvarint(b, v)
}
func bytesField(number int, v []byte) []byte {
	b := binary.AppendUvarint(nil, uint64(number)<<3|2)
	b = binary.AppendUvarint(b, uint64(len(v)))
	return append(b, v...)
}
func stringField(number int, v string) []byte { return bytesField(number, []byte(v)) }

// msg.proto has a separate typed field for every message, not a shared bytes body.
func wrap(typ int, body []byte) []byte {
	return append(uintField(1, uint64(typ)), bytesField(typ+1, body)...)
}

func unwrap(b []byte) (int, []byte, error) {
	fs, err := fields(b)
	if err != nil {
		return 0, nil, err
	}
	typ := 0
	for _, f := range fs {
		if f.number == 1 {
			if f.wire != 0 || f.integer < 1 || f.integer > 19 {
				return 0, nil, errors.New("invalid message type")
			}
			typ = int(f.integer)
		}
	}
	if typ == 0 {
		return 0, nil, errors.New("missing message type")
	}
	var body []byte
	found := false
	for _, f := range fs {
		if f.number >= 2 && f.number <= 20 {
			if f.number != typ+1 || f.wire != 2 || found {
				return 0, nil, fmt.Errorf("message type %d requires body field %d, got %d", typ, typ+1, f.number)
			}
			body, found = f.data, true
		}
	}
	if !found {
		return 0, nil, errors.New("missing typed message body")
	}
	return typ, body, nil
}

func writeFrame(w io.Writer, typ int, body []byte) error {
	payload := wrap(typ, body)
	if len(payload) > maxFrame {
		return errors.New("frame too large")
	}
	framed := make([]byte, 8, 8+len(payload))
	binary.BigEndian.PutUint64(framed, uint64(len(payload)))
	framed = append(framed, payload...)
	for len(framed) > 0 {
		n, err := w.Write(framed)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		framed = framed[n:]
	}
	return nil
}

func readFrame(r io.Reader) (int, []byte, error) {
	var prefix [8]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		return 0, nil, fmt.Errorf("frame prefix: %w", err)
	}
	size := binary.BigEndian.Uint64(prefix[:])
	if size == 0 || size > maxFrame {
		return 0, nil, fmt.Errorf("invalid frame size %d", size)
	}
	payload := make([]byte, int(size))
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, fmt.Errorf("frame payload: %w", err)
	}
	return unwrap(payload)
}

func textValue(fs []field, number int) string {
	for _, f := range fs {
		if f.number == number && f.wire == 2 {
			return string(f.data)
		}
	}
	return ""
}
