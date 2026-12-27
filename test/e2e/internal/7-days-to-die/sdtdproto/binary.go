package sdtdproto

import (
	"encoding/binary"
	"io"
)

// appendString writes a string like .NET's BinaryWriter: its length in 7-bit
// groups, then UTF-8.
func appendString(b []byte, s string) []byte {
	b = binary.AppendUvarint(b, uint64(len(s)))
	return append(b, s...)
}

// reader reads .NET BinaryWriter data. After the first failure every read
// returns zero and err stays set.
type reader struct {
	b   []byte
	err error
}

func (r *reader) take(n uint64) []byte {
	if r.err == nil && n > uint64(len(r.b)) {
		r.err = io.ErrUnexpectedEOF
	}
	if r.err != nil {
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}

func (r *reader) skip(n uint64) { r.take(n) }

func (r *reader) byte() byte {
	if b := r.take(1); b != nil {
		return b[0]
	}
	return 0
}

func (r *reader) int32() int32 {
	var v int32
	if b := r.take(4); b != nil {
		_, r.err = binary.Decode(b, binary.LittleEndian, &v)
	}
	return v
}

func (r *reader) string() string {
	if r.err != nil {
		return ""
	}
	size, n := binary.Uvarint(r.b)
	if n <= 0 {
		r.err = io.ErrUnexpectedEOF
		return ""
	}
	r.b = r.b[n:]
	return string(r.take(size))
}
