package sourceproto

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/klauspost/compress/snappy"
)

var errShort = errors.New("message is too short")

// bitReader reads values from the lowest bit up. After the first short read,
// err is set and every read returns zero.
type bitReader struct {
	b   []byte
	pos int // in bits
	err error
}

func (r *bitReader) left() int { return len(r.b)*8 - r.pos }

// uint reads a number of up to 64 bits.
func (r *bitReader) uint(bits int) uint64 {
	if r.err != nil || bits > r.left() {
		r.err = errShort
		r.pos = len(r.b) * 8
		return 0
	}
	var v uint64
	for i := range bits {
		v |= uint64(r.b[r.pos/8]>>(r.pos%8)&1) << i
		r.pos++
	}
	return v
}

// byte, int and uint32 read a number that fits their type.
func (r *bitReader) byte() byte { return byte(r.uint(8) & math.MaxUint8) }

func (r *bitReader) uint32() uint32 { return uint32(r.uint(32) & math.MaxUint32) }

func (r *bitReader) int(bits int) int { return int(r.uint(bits) & math.MaxInt32) }

// varUint reads a number in groups of seven bits.
func (r *bitReader) varUint() int {
	var v uint64
	for shift := 0; shift < 35; shift += 7 {
		b := r.uint(8)
		v |= b & 0x7f << shift
		if b&0x80 == 0 {
			break
		}
	}
	return int(v & math.MaxInt32)
}

// string reads up to a zero byte.
func (r *bitReader) string() string {
	var s []byte
	for {
		c := r.byte()
		if c == 0 {
			return string(s)
		}
		s = append(s, c)
	}
}

// rest returns the unread whole bytes.
func (r *bitReader) rest() []byte {
	b := make([]byte, 0, r.left()/8)
	for r.left() >= 8 {
		b = append(b, r.byte())
	}
	return b
}

// bitWriter is the counterpart of bitReader.
type bitWriter struct {
	b    []byte
	bits int
}

func (w *bitWriter) uint(v uint64, bits int) *bitWriter {
	for i := range bits {
		if w.bits%8 == 0 {
			w.b = append(w.b, 0)
		}
		w.b[w.bits/8] |= byte(v>>i&1) << (w.bits % 8)
		w.bits++
	}
	return w
}

func (w *bitWriter) string(s string) *bitWriter {
	for i := range len(s) {
		w.uint(uint64(s[i]), 8)
	}
	return w.uint(0, 8)
}

var errDamaged = errors.New("source: compressed message is damaged")

// decompress unpacks the two compression formats of Source, told apart by
// their first four bytes.
func decompress(b []byte) ([]byte, error) {
	if len(b) < 4 {
		return nil, errDamaged
	}
	switch string(b[:4]) {
	case "LZSS":
		return decompressLZSS(b)
	case "SNAP":
		size, err := snappy.DecodedLen(b[4:])
		if err != nil || size > maxStream {
			return nil, errDamaged
		}
		out, err := snappy.Decode(nil, b[4:])
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errDamaged, err)
		}
		return out, nil
	}
	return nil, errDamaged
}

// decompressLZSS unpacks Valve's LZSS: an 8 byte header, then groups of eight
// items, each a literal byte or a reference to earlier output.
func decompressLZSS(b []byte) ([]byte, error) {
	if len(b) < 8 {
		return nil, errDamaged
	}
	size := int(binary.LittleEndian.Uint32(b[4:]))
	if size > maxStream {
		return nil, errDamaged
	}
	out := make([]byte, 0, size)
	kinds := byte(0) // of the current group, lowest bit first
	for i, item := 8, 0; ; item++ {
		if item%8 == 0 {
			if i >= len(b) {
				return nil, errDamaged
			}
			kinds = b[i]
			i++
		}
		reference := kinds&1 == 1
		kinds >>= 1
		if !reference {
			if i >= len(b) || len(out) == size {
				return nil, errDamaged
			}
			out = append(out, b[i])
			i++
			continue
		}
		if i+1 >= len(b) {
			return nil, errDamaged
		}
		distance := int(b[i])<<4 + int(b[i+1]>>4) + 1
		count := int(b[i+1]&0x0f) + 1
		i += 2
		if count == 1 { // end mark
			break
		}
		if distance > len(out) || len(out)+count > size {
			return nil, errDamaged
		}
		for range count {
			out = append(out, out[len(out)-distance])
		}
	}
	if len(out) != size {
		return nil, errDamaged
	}
	return out, nil
}
