package webp

import "encoding/binary"

// bitReader reads bits least significant first. Past the end of the input it
// returns zeros and sets over.
type bitReader struct {
	src  []byte
	p    int
	bb   uint64
	bn   int
	over bool
}

// fill makes at least 56 bits available.
func (r *bitReader) fill() {
	if r.p+8 <= len(r.src) {
		r.bb |= binary.LittleEndian.Uint64(r.src[r.p:]) << r.bn
		r.p += (63 - r.bn) >> 3
		r.bn |= 56
		return
	}
	r.fillSlow()
}

func (r *bitReader) fillSlow() {
	if r.bn < 64 {
		r.bb &= 1<<r.bn - 1
	}
	for r.bn <= 56 {
		if r.p < len(r.src) {
			r.bb |= uint64(r.src[r.p]) << r.bn
		} else if r.p > len(r.src)+8 {
			r.over = true
		}
		r.p++
		r.bn += 8
	}
}

// read returns the next n bits, n at most 32.
func (r *bitReader) read(n int) int {
	if r.bn < n {
		r.fill()
	}
	v := int(r.bb & (1<<n - 1))
	r.bb >>= n
	r.bn -= n
	return v
}
