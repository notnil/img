// Package bitio writes bits least significant first.
package bitio

import "encoding/binary"

// Bits is a string of bits, least significant first.
type Bits struct {
	B []byte
	N int
}

// Append joins c to b.
func (b *Bits) Append(c Bits) {
	shift := uint(b.N & 7)
	if shift == 0 {
		b.B = append(b.B[:b.N>>3], c.B...)
	} else {
		carry := uint64(b.B[b.N>>3])
		b.B = b.B[:b.N>>3]
		p := c.B
		for len(p) >= 4 {
			carry |= uint64(binary.LittleEndian.Uint32(p)) << shift
			b.B = binary.LittleEndian.AppendUint32(b.B, uint32(carry))
			carry >>= 32
			p = p[4:]
		}
		for _, v := range p {
			carry |= uint64(v) << shift
			b.B = append(b.B, byte(carry))
			carry >>= 8
		}
		b.B = append(b.B, byte(carry))
	}
	b.N += c.N
	b.B = b.B[:(b.N+7)>>3]
}

// Writer appends bits to a buffer.
type Writer struct {
	buf []byte
	bb  uint64
	bn  uint
}

// Put appends the low n bits of v, n at most 32. The rest of v must be zero.
func (w *Writer) Put(v uint32, n uint) {
	w.bb |= uint64(v) << (w.bn & 63)
	w.bn += n
	if w.bn >= 32 {
		w.buf = binary.LittleEndian.AppendUint32(w.buf, uint32(w.bb))
		w.bb >>= 32
		w.bn -= 32
	}
}

// Bits returns everything written so far. The writer must not be used after.
func (w *Writer) Bits() Bits {
	n := len(w.buf)*8 + int(w.bn)
	for bn := int(w.bn); bn > 0; bn -= 8 {
		w.buf = append(w.buf, byte(w.bb))
		w.bb >>= 8
	}
	return Bits{w.buf, n}
}

// From returns a writer that continues b.
func From(b Bits) Writer {
	w := Writer{buf: b.B[:b.N>>3]}
	if r := b.N & 7; r != 0 {
		w.bb, w.bn = uint64(b.B[b.N>>3])&(1<<r-1), uint(r)
	}
	return w
}

// NewWriter returns a writer that uses the memory of buf.
func NewWriter(buf []byte) Writer { return Writer{buf: buf[:0]} }
