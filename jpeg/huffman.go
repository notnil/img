package jpeg

import "encoding/binary"

const lutBits = 10

// Decode table entries. The low byte is the number of bits to drop.
//
//	hFull: code and magnitude both fit the table: value<<16 | run<<8
//	otherwise: symbol<<16, magnitude bits still to be read
const (
	hFull = 1 << 12
	hSlow = 1 << 13 // longer than the table, or not a code
	hEOB  = 1 << 14
)

type huffTable struct {
	lut     [1 << lutBits]uint32
	limit   [18]uint32 // first 16-bit left aligned code longer than each length
	delta   [17]int32
	symbols [256]uint8
	n       int
}

// init builds the table from a DHT segment body: 16 counts then symbols.
func (t *huffTable) init(counts *[16]uint8, symbols []byte) error {
	n := 0
	for _, c := range counts {
		n += int(c)
	}
	if n == 0 {
		return FormatError("Huffman table has zero length")
	}
	if n > 256 || n > len(symbols) {
		return FormatError("Huffman table has excessive length")
	}
	*t = huffTable{n: n}
	copy(t.symbols[:], symbols[:n])
	for i := range t.lut {
		t.lut[i] = hSlow
	}
	code, k := uint32(0), 0
	for l := 1; l <= 16; l++ {
		t.delta[l] = int32(k) - int32(code)
		for range counts[l-1] {
			if code >= 1<<l {
				return FormatError("bad Huffman code lengths")
			}
			if l <= lutBits {
				t.fill(code, l, symbols[k])
			}
			code++
			k++
		}
		t.limit[l] = code << (16 - l)
		code <<= 1
	}
	return nil
}

func (t *huffTable) fill(code uint32, l int, sym uint8) {
	base := code << (lutBits - l)
	size := int(sym & 15)
	run := uint32(sym >> 4)
	for i := range uint32(1) << (lutBits - l) {
		e := uint32(sym)<<16 | uint32(l)
		switch {
		case sym == 0:
			e |= hEOB
		case size > 0 && l+size <= lutBits:
			v := int32(i>>(lutBits-l-size)) & (1<<size - 1)
			if v < 1<<(size-1) {
				v += -1<<size + 1
			}
			e = uint32(v)<<16 | hFull | run<<8 | uint32(l+size)
		}
		t.lut[base+i] = e
	}
}

// bitReader reads bits, most significant first, from unstuffed data.
type bitReader struct {
	p   []byte
	pos int
	bb  uint64 // left aligned
	n   int    // valid bits
}

func (r *bitReader) refill() {
	if r.pos+8 <= len(r.p) {
		r.bb |= binary.BigEndian.Uint64(r.p[r.pos:]) >> (r.n & 63)
		r.pos += (63 - r.n) >> 3
		r.n |= 56
		return
	}
	// Bits below n may hold a preview of the next bytes; drop it.
	if r.n < 64 {
		r.bb &^= 1<<(64-r.n) - 1
	}
	for r.n <= 56 {
		if r.pos < len(r.p) {
			r.bb |= uint64(r.p[r.pos]) << (56 - r.n)
		}
		r.pos++
		r.n += 8
	}
}

func (r *bitReader) drop(n int) {
	r.bb <<= n & 63
	r.n -= n
}

// bitPos returns the number of bits consumed.
func (r *bitReader) bitPos() int { return r.pos*8 - r.n }

// overrun reports whether more bits were consumed than exist.
func (r *bitReader) overrun() bool { return r.bitPos() > len(r.p)*8 }

// symbol decodes one symbol; at least 16 bits must be buffered.
func (r *bitReader) symbol(t *huffTable) (uint8, bool) {
	top := uint32(r.bb >> 48)
	for l := 1; l <= 16; l++ {
		if top < t.limit[l] {
			r.drop(l)
			return t.symbols[uint8(int32(top>>(16-l))+t.delta[l])], true
		}
	}
	return 0, false
}

// extend reads a magnitude of s bits, 0 < s <= 16.
func (r *bitReader) extend(s int) int32 {
	v := int32(r.bb >> (64 - s&63))
	r.drop(s)
	if v < 1<<(s-1) {
		v += -1<<s + 1
	}
	return v
}
