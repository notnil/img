// Package lzw implements the two LZW variants found in image files: TIFF's,
// with codes packed from the most significant bit and widened one code early,
// and GIF's, packed from the least significant bit.
package lzw

import (
	"encoding/binary"
	"errors"
	"sync"
)

var (
	ErrCorrupt = errors.New("lzw: corrupt input")
	ErrShort   = errors.New("lzw: unexpected end of input")
)

const (
	maxWidth = 12
	tableLen = 1 << maxWidth
)

// Every string the decoder can refer to has already been written to the
// output, namely where the code was defined: the previous string followed by
// the first byte of the one after it. So the table only holds positions, and
// expanding a code is one copy, as with an LZ77 match.
type table struct {
	pos [tableLen]uint32
	len [tableLen]uint32
}

var tables = sync.Pool{New: func() any { return new(table) }}

// copyWithin copies out[from:from+n] to w, which may overlap it from above.
func copyWithin(out []byte, w, from, n int) {
	if n <= 16 && w+16 <= len(out) && from+16 <= w {
		*(*[16]byte)(out[w:]) = *(*[16]byte)(out[from:])
		return
	}
	if from+n <= w {
		copy(out[w:w+n], out[from:])
		return
	}
	for i := range n {
		out[w+i] = out[from+i]
	}
}

// DecodeTIFF expands src into dst and returns the number of bytes written.
// It stops quietly when dst is full.
func DecodeTIFF(dst, src []byte) (int, error) {
	if len(src) >= 2 && src[0] == 0 && src[1]&1 == 1 {
		return decodeLSB(dst, src, 8, false)
	}
	t := tables.Get().(*table)
	defer tables.Put(t)
	const clear, eoi = 256, 257
	var bb uint64 // left aligned
	bn, p, w := 0, 0, 0
	width := 9
	next := 258
	prev, prevLen := 0, 0 // the previous string; length 0 after a clear code
	for w < len(dst) {
		if bn < width {
			if p+8 <= len(src) {
				bb |= binary.BigEndian.Uint64(src[p:]) >> bn
				p += (63 - bn) >> 3
				bn |= 56
			} else {
				if bn == 0 {
					bb = 0
				} else {
					bb &^= 1<<(64-bn) - 1
				}
				for bn <= 56 && p < len(src) {
					bb |= uint64(src[p]) << (56 - bn)
					bn += 8
					p++
				}
				if bn < width {
					return w, ErrShort
				}
			}
		}
		c := int(bb >> (64 - width))
		bb <<= width
		bn -= width
		var from, n int
		switch {
		case c < 256:
			if prevLen > 0 && next < tableLen {
				t.pos[next], t.len[next] = uint32(prev), uint32(prevLen+1)
				next++
			}
			dst[w] = byte(c)
			prev, prevLen = w, 1
			w++
		case c == clear:
			width, next, prevLen = 9, 258, 0
			continue
		case c == eoi:
			return w, nil
		default:
			if prevLen == 0 {
				return w, ErrCorrupt
			}
			if next < tableLen {
				t.pos[next], t.len[next] = uint32(prev), uint32(prevLen+1)
				next++
			}
			if c >= next {
				return w, ErrCorrupt
			}
			from, n = int(t.pos[c]), int(t.len[c])
			prev, prevLen = w, n
			n = min(n, len(dst)-w)
			copyWithin(dst, w, from, n)
			w += n
		}
		if next+1 >= 1<<width && width < maxWidth {
			width++
		}
	}
	return w, nil
}

// DecodeGIF expands src, whose literals have litWidth bits.
func DecodeGIF(dst, src []byte, litWidth int) (int, error) {
	if litWidth < 1 || litWidth > 8 {
		return 0, ErrCorrupt
	}
	return decodeLSB(dst, src, litWidth, true)
}

func decodeLSB(dst, src []byte, litWidth int, gif bool) (int, error) {
	t := tables.Get().(*table)
	defer tables.Put(t)
	clear := 1 << litWidth
	eoi := clear + 1
	var bb uint64
	bn, p, w := 0, 0, 0
	width := litWidth + 1
	next := clear + 2
	prev, prevLen := 0, 0
	for w < len(dst) {
		if bn < width {
			if p+8 <= len(src) {
				bb |= binary.LittleEndian.Uint64(src[p:]) << bn
				p += (63 - bn) >> 3
				bn |= 56
			} else {
				bb &= 1<<bn - 1
				for bn <= 56 && p < len(src) {
					bb |= uint64(src[p]) << bn
					bn += 8
					p++
				}
				if bn < width {
					return w, ErrShort
				}
			}
		}
		c := int(bb & (1<<width - 1))
		bb >>= width
		bn -= width
		switch {
		case c < clear:
			if prevLen > 0 && next < tableLen {
				t.pos[next], t.len[next] = uint32(prev), uint32(prevLen+1)
				next++
			}
			dst[w] = byte(c)
			prev, prevLen = w, 1
			w++
		case c == clear:
			width, next, prevLen = litWidth+1, clear+2, 0
			continue
		case c == eoi:
			return w, nil
		default:
			if prevLen == 0 {
				return w, ErrCorrupt
			}
			if next < tableLen {
				t.pos[next], t.len[next] = uint32(prev), uint32(prevLen+1)
				next++
			}
			if c >= next {
				return w, ErrCorrupt
			}
			from, n := int(t.pos[c]), int(t.len[c])
			prev, prevLen = w, n
			n = min(n, len(dst)-w)
			copyWithin(dst, w, from, n)
			w += n
		}
		if next >= 1<<width && width < maxWidth {
			width++
		}
	}
	return w, nil
}

const (
	hashLog  = 14
	hashSize = 1 << hashLog
)

// The encoder's dictionary maps prefix code and next byte to a code. Entries
// carry the generation they were written in, so a clear code costs nothing.
type encoder struct {
	key [hashSize]uint32 // generation<<20 | prefix<<8 | byte
	val [hashSize]uint16
	gen uint32
}

var encoders = sync.Pool{New: func() any { return new(encoder) }}

func (e *encoder) reset() {
	if e.gen++; e.gen == 1<<12 {
		clear(e.key[:])
		e.gen = 1
	}
}

// EncodeTIFF appends the compressed form of src to dst.
func EncodeTIFF(dst, src []byte) []byte {
	e := encoders.Get().(*encoder)
	defer encoders.Put(e)
	e.reset()
	var bb uint64
	bn := uint(0)
	put := func(c uint32, width uint) {
		bb = bb<<width | uint64(c)
		bn += width
		for bn >= 8 {
			bn -= 8
			dst = append(dst, byte(bb>>bn))
		}
	}
	width := uint(9)
	put(256, width)
	if len(src) > 0 {
		next := uint32(258)
		prefix := uint32(src[0])
		for _, b := range src[1:] {
			k := e.gen<<20 | prefix<<8 | uint32(b)
			h := (prefix<<8 | uint32(b)) * 0x9E3779B1 >> (32 - hashLog)
			for e.key[h] != k && e.key[h]>>20 == e.gen {
				h = (h + 1) & (hashSize - 1)
			}
			if e.key[h] == k {
				prefix = uint32(e.val[h])
				continue
			}
			put(prefix, width)
			e.key[h], e.val[h] = k, uint16(next)
			next++
			prefix = uint32(b)
			if next == 4094 {
				put(256, width)
				e.reset()
				next, width = 258, 9
			} else if next+1 > 1<<width {
				width++
			}
		}
		put(prefix, width)
		// The decoder adds an entry for this code too.
		if next+2 > 1<<width && width < maxWidth {
			width++
		}
	}
	put(257, width)
	if bn > 0 {
		dst = append(dst, byte(bb<<(8-bn)))
	}
	return dst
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

// Bits is a string of bits, least significant first.
type Bits struct {
	B []byte
	N int
}

// EncodeGIF appends codes for src to b. The string starts with a clear code
// and, if last is set, ends with the end code, so that strings produced for
// consecutive pieces of an image can be joined.
func EncodeGIF(b []byte, src []byte, litWidth int, last bool) Bits {
	e := encoders.Get().(*encoder)
	defer encoders.Put(e)
	e.reset()
	var bb uint64
	bn, total := uint(0), 0
	put := func(c uint32, width uint) {
		bb |= uint64(c) << bn
		bn += width
		total += int(width)
		for bn >= 8 {
			b = append(b, byte(bb))
			bb >>= 8
			bn -= 8
		}
	}
	clearCode := uint32(1) << litWidth
	width := uint(litWidth + 1)
	put(clearCode, width)
	if len(src) > 0 {
		next := clearCode + 2
		prefix := uint32(src[0])
		// Once the table is full it stays in use for as long as it codes the
		// data no worse than it did while it was being filled.
		mark, markBits, best := 0, 0, 0
		for i, c := range src[1:] {
			k := e.gen<<20 | prefix<<8 | uint32(c)
			h := (prefix<<8 | uint32(c)) * 0x9E3779B1 >> (32 - hashLog)
			for e.key[h] != k && e.key[h]>>20 == e.gen {
				h = (h + 1) & (hashSize - 1)
			}
			if e.key[h] == k {
				prefix = uint32(e.val[h])
				continue
			}
			put(prefix, width)
			prefix = uint32(c)
			if next == tableLen {
				if n := i - mark; n >= 2048 || total-markBits >= 4096 {
					rate := n << 10 / (total - markBits)
					if rate < best {
						put(clearCode, width)
						e.reset()
						next, width = clearCode+2, uint(litWidth+1)
						best = 0
					} else {
						best = max(best, rate-rate>>4)
					}
					mark, markBits = i, total
				}
				continue
			}
			e.key[h], e.val[h] = k, uint16(next)
			if next == 1<<width && width < maxWidth {
				width++
			}
			next++
			if next == tableLen {
				best = max(1, (i-mark)<<10/(total-markBits))
				mark, markBits = i, total
			}
		}
		put(prefix, width)
		if next == 1<<width && width < maxWidth {
			width++
		}
	}
	// A string that does not end the image hands over at the current width:
	// the next one's clear code must be written with it.
	if last {
		put(clearCode+1, width)
	} else {
		put(clearCode, width)
	}
	if bn > 0 {
		b = append(b, byte(bb))
	}
	return Bits{b, total}
}
