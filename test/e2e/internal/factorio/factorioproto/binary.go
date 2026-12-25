package factorioproto

import (
	"encoding/binary"
	"errors"
)

var errShort = errors.New("message is too short")

// reader reads little-endian values. After the first short read, err is set
// and every read returns zero.
type reader struct {
	b   []byte
	err error
}

func (r *reader) take(n int) []byte {
	if r.err != nil || n > len(r.b) {
		r.err = errShort
		r.b = nil
		return make([]byte, min(n, 8))
	}
	v := r.b[:n]
	r.b = r.b[n:]
	return v
}

func (r *reader) byte() byte     { return r.take(1)[0] }
func (r *reader) uint16() uint16 { return binary.LittleEndian.Uint16(r.take(2)) }
func (r *reader) uint32() uint32 { return binary.LittleEndian.Uint32(r.take(4)) }
func (r *reader) uint64() uint64 { return binary.LittleEndian.Uint64(r.take(8)) }

// varUint reads one byte, or a 32-bit number behind the marker 255.
func (r *reader) varUint() uint32 {
	if v := r.byte(); v != 0xff {
		return uint32(v)
	}
	return r.uint32()
}

// varUint16 reads one byte, or a 16-bit number behind the marker 255.
func (r *reader) varUint16() uint16 {
	if v := r.byte(); v != 0xff {
		return uint16(v)
	}
	return r.uint16()
}

func (r *reader) string() string {
	n := r.varUint()
	if r.err != nil || uint64(n) > uint64(len(r.b)) {
		r.err = errShort
		return ""
	}
	return string(r.take(int(n)))
}

// skipPlayers skips the list of connected players in a login answer.
func (r *reader) skipPlayers() {
	r.string() // server's own player name
	r.byte()   // map saving progress
	for range r.byte() {
		r.varUint16() // peers the map is being saved for
	}
	for range r.varUint() {
		if r.err != nil {
			return
		}
		r.varUint16() // peer id
		r.string()    // name
		flags := r.byte()
		for bit := range 5 { // one progress byte for each flag
			if flags&(1<<bit) != 0 {
				r.byte()
			}
		}
	}
}

// appendString writes a string shorter than 255 bytes.
func appendString(b []byte, s string) []byte {
	return append(append(b, byte(len(s))), s...)
}
