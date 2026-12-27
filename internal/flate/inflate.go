// Package flate implements the DEFLATE and zlib formats tuned for image data:
// inputs are fully buffered and the decompressed size is known in advance or
// bounded by the caller.
package flate

import (
	"encoding/binary"
	"errors"
	"math/bits"
	"unsafe"
)

var (
	ErrCorrupt  = errors.New("flate: corrupt input")
	ErrShort    = errors.New("flate: unexpected end of input")
	ErrChecksum = errors.New("flate: checksum mismatch")
	ErrTooLong  = errors.New("flate: output exceeds limit")
)

const (
	windowSize   = 32 << 10
	maxMatch     = 258
	litTableBits = 11
	offTableBits = 9
	litTableSize = 1<<litTableBits + 1<<litTableBits // main table plus subtables, see build
	offTableSize = 1<<offTableBits + 1<<offTableBits

	// Decode table entry layout.
	//
	//	literal:   eLiteral | byte<<16 | len
	//	length or distance:
	//	           base<<16 | codeLen<<8 | (codeLen+extraBits)
	//	subtable:  eExcept | eSub | offset<<16 | subBits<<8 | mainBits
	//	end:       eExcept | codeLen
	//	invalid:   eExcept | eBad
	eLiteral = 1 << 31
	eExcept  = 1 << 15
	eSub     = 1 << 14
	eBad     = 1 << 13

	// The fast loop needs this much room on both sides of the copy.
	fastOut = maxMatch + 32 + 8
	fastIn  = 32
)

var codeOrder = [19]uint8{16, 17, 18, 0, 8, 7, 9, 6, 10, 5, 11, 4, 12, 3, 13, 2, 14, 1, 15}

var (
	litEntry [288]uint32 // entries without code lengths, for each symbol
	offEntry [32]uint32
	extraLen [288]uint8
	extraOff [32]uint8
	fixedLit [litTableSize]uint32
	fixedOff [offTableSize]uint32
)

func init() {
	for i := range 256 {
		litEntry[i] = eLiteral | uint32(i)<<16
	}
	litEntry[256] = eExcept
	base := 3
	for i := range 28 {
		e := 0
		if i >= 8 {
			e = i/4 - 1
		}
		litEntry[257+i] = uint32(base) << 16
		extraLen[257+i] = uint8(e)
		base += 1 << e
	}
	litEntry[285] = 258 << 16
	extraLen[285] = 0
	litEntry[286] = eExcept | eBad
	litEntry[287] = eExcept | eBad
	base = 1
	for i := range 30 {
		e := 0
		if i >= 4 {
			e = i/2 - 1
		}
		offEntry[i] = uint32(base) << 16
		extraOff[i] = uint8(e)
		base += 1 << e
	}
	offEntry[30] = eExcept | eBad
	offEntry[31] = eExcept | eBad

	var l [288]uint8
	for i := range l {
		switch {
		case i < 144:
			l[i] = 8
		case i < 256:
			l[i] = 9
		case i < 280:
			l[i] = 7
		default:
			l[i] = 8
		}
	}
	var o [32]uint8
	for i := range o {
		o[i] = 5
	}
	buildTable(fixedLit[:], l[:], litEntry[:], extraLen[:], litTableBits)
	buildTable(fixedOff[:], o[:], offEntry[:], extraOff[:], offTableBits)
}

// buildTable fills table for the canonical code given by lens. It reports
// false when the code is over-subscribed, or incomplete in a way DEFLATE does
// not permit.
func buildTable(table []uint32, lens []uint8, sym []uint32, extra []uint8, tbits uint) bool {
	var count [16]int
	for _, l := range lens {
		count[l&15]++
	}
	count[0] = 0
	maxLen := 0
	left := 1
	used := 0
	for l := 1; l <= 15; l++ {
		left = left<<1 - count[l]
		if left < 0 {
			return false
		}
		if count[l] > 0 {
			maxLen = l
		}
		used += count[l]
	}
	if left > 0 {
		// Only the empty code and a single one-bit code may be incomplete.
		if used > 1 || (used == 1 && count[1] != 1) {
			return false
		}
		for i := range table[:1<<tbits] {
			table[i] = eExcept | eBad
		}
		if used == 0 {
			return true
		}
	}
	var next [17]int
	for l := 1; l <= 15; l++ {
		next[l+1] = next[l] + count[l]
	}
	var sorted [320]uint16
	for s, l := range lens {
		if l != 0 {
			sorted[next[l]] = uint16(s)
			next[l]++
		}
	}
	make1 := func(s uint16, consumed uint32) uint32 {
		e := sym[s]
		if e&(eLiteral|eExcept) != 0 {
			return e | consumed
		}
		return e | consumed<<8 | (consumed + uint32(extra[s]))
	}

	code := uint32(0) // bit reversed
	i := 0
	advance := func(l int) {
		// Increment a bit reversed code of length l.
		bit := uint32(1) << (l - 1)
		for code&bit != 0 {
			bit >>= 1
		}
		if bit == 0 {
			code = 0
			return
		}
		code = code&(bit-1) | bit
	}
	size := 1 << tbits
	for l := 1; l <= min(maxLen, int(tbits)); l++ {
		for n := count[l]; n > 0; n-- {
			e := make1(sorted[i], uint32(l))
			for j := int(code); j < size; j += 1 << l {
				table[j] = e
			}
			i++
			advance(l)
		}
	}
	if maxLen <= int(tbits) {
		return true
	}
	subStart := size
	prefix := uint32(1<<32 - 1)
	subBits := 0
	remaining := count
	for l := int(tbits) + 1; l <= maxLen; l++ {
		for remaining[l] > 0 {
			if p := code & uint32(size-1); p != prefix {
				if prefix != 1<<32-1 {
					subStart += 1 << subBits
				}
				prefix = p
				subBits = l - int(tbits)
				space := 1 << subBits
				for n := remaining[l]; n < space; {
					subBits++
					if subBits+int(tbits) > maxLen {
						subBits--
						break
					}
					space = (space-n)*2 + 0
					n = remaining[int(tbits)+subBits]
				}
				if subStart+1<<subBits > len(table) {
					return false
				}
				table[p] = eExcept | eSub | uint32(subStart)<<16 | uint32(subBits)<<8 | uint32(tbits)
			}
			e := make1(sorted[i], uint32(l)-uint32(tbits))
			for j := int(code >> tbits); j < 1<<subBits; j += 1 << (l - int(tbits)) {
				table[subStart+j] = e
			}
			i++
			remaining[l]--
			advance(l)
		}
	}
	return true
}

// Inflater decompresses a DEFLATE stream held in memory.
type Inflater struct {
	in   []byte
	pos  int
	bb   uint64
	bn   uint // valid bits in bb
	over uint // bits synthesized past the end of input

	state   int
	final   bool
	stored  int
	pendLen int // match interrupted by a full output buffer
	pendOff int
	lit     *[litTableSize]uint32
	off     *[offTableSize]uint32
	litBuf  [litTableSize]uint32
	offBuf  [offTableSize]uint32
}

const (
	stHeader = iota
	stStored
	stHuffman
	stDone
)

// Reset prepares z to decompress the raw DEFLATE stream in.
func (z *Inflater) Reset(in []byte) {
	z.in, z.pos, z.bb, z.bn, z.over = in, 0, 0, 0, 0
	z.state, z.final, z.stored, z.pendLen = stHeader, false, 0, 0
}

// Done reports whether the final block has been fully decoded.
func (z *Inflater) Done() bool { return z.state == stDone }

// Tail returns the input following the DEFLATE stream. Only valid when Done.
func (z *Inflater) Tail() []byte {
	p := z.pos - int(z.bn/8)
	if p < 0 || p > len(z.in) {
		return nil
	}
	return z.in[p:]
}

func (z *Inflater) refill() {
	for z.bn <= 56 {
		if z.pos < len(z.in) {
			z.bb |= uint64(z.in[z.pos]) << z.bn
			z.pos++
		} else {
			z.over += 8
			z.pos++
		}
		z.bn += 8
	}
}

func (z *Inflater) short() bool { return z.over > 0 && z.bn < z.over }

func (z *Inflater) take(n uint) uint32 {
	v := uint32(z.bb & (1<<n - 1))
	z.bb >>= n
	z.bn -= n
	return v
}

// Inflate decompresses into buf[w:] and returns the new write position. The
// bytes buf[:w] are the history available to matches. It returns when the
// stream ends or when buf is full; call it again with fresh space, keeping at
// least the last 32 KiB of history in front of w, to continue.
func (z *Inflater) Inflate(buf []byte, w int) (int, error) {
	for {
		switch z.state {
		case stDone:
			return w, nil
		case stHeader:
			if z.final {
				if z.short() {
					return w, ErrShort
				}
				z.state = stDone
				continue
			}
			if err := z.header(); err != nil {
				return w, err
			}
		case stStored:
			n := min(z.stored, len(buf)-w)
			if n > len(z.in)-z.pos {
				n = len(z.in) - z.pos
				copy(buf[w:], z.in[z.pos:z.pos+n])
				return w + n, ErrShort
			}
			copy(buf[w:w+n], z.in[z.pos:])
			z.pos += n
			w += n
			z.stored -= n
			if z.stored > 0 {
				return w, nil
			}
			z.state = stHeader
		case stHuffman:
			var err error
			w, err = z.huffman(buf, w)
			if err != nil {
				return w, err
			}
			if z.state == stHuffman {
				return w, nil // buffer full
			}
		}
	}
}

func (z *Inflater) header() error {
	z.refill()
	z.final = z.take(1) == 1
	switch z.take(2) {
	case 0:
		z.take(z.bn & 7)
		// Return whole bytes to the input.
		z.pos -= int(z.bn / 8)
		z.bb, z.bn, z.over = 0, 0, 0
		if z.pos < 0 || z.pos+4 > len(z.in) {
			return ErrShort
		}
		n := binary.LittleEndian.Uint16(z.in[z.pos:])
		if n != ^binary.LittleEndian.Uint16(z.in[z.pos+2:]) {
			return ErrCorrupt
		}
		z.pos += 4
		z.stored = int(n)
		z.state = stStored
	case 1:
		z.lit, z.off = &fixedLit, &fixedOff
		z.state = stHuffman
	case 2:
		nlit := int(z.take(5)) + 257
		ndist := int(z.take(5)) + 1
		nclen := int(z.take(4)) + 4
		if nlit > 286 || ndist > 30 {
			return ErrCorrupt
		}
		var cl [19]uint8
		z.refill()
		for i := range nclen {
			if i == 16 {
				z.refill()
			}
			cl[codeOrder[i]] = uint8(z.take(3))
		}
		var ct [128]uint16
		if !buildLenTable(&ct, &cl) {
			return ErrCorrupt
		}
		var lens [320]uint8
		for i := 0; i < nlit+ndist; {
			z.refill()
			if z.short() {
				return ErrShort
			}
			e := ct[z.bb&127]
			if e == 0 {
				return ErrCorrupt
			}
			z.take(uint(e & 15))
			s := e >> 4
			if s < 16 {
				lens[i] = uint8(s)
				i++
				continue
			}
			var v uint8
			var n int
			switch s {
			case 16:
				if i == 0 {
					return ErrCorrupt
				}
				v = lens[i-1]
				n = 3 + int(z.take(2))
			case 17:
				n = 3 + int(z.take(3))
			default:
				n = 11 + int(z.take(7))
			}
			if i+n > nlit+ndist {
				return ErrCorrupt
			}
			for ; n > 0; n-- {
				lens[i] = v
				i++
			}
		}
		if lens[256] == 0 {
			return ErrCorrupt
		}
		if !buildTable(z.litBuf[:], lens[:nlit], litEntry[:], extraLen[:], litTableBits) ||
			!buildTable(z.offBuf[:], lens[nlit:nlit+ndist], offEntry[:], extraOff[:], offTableBits) {
			return ErrCorrupt
		}
		z.lit, z.off = &z.litBuf, &z.offBuf
		z.state = stHuffman
	default:
		return ErrCorrupt
	}
	if z.short() {
		return ErrShort
	}
	return nil
}

func buildLenTable(t *[128]uint16, lens *[19]uint8) bool {
	code, space := 0, 0
	n := 0
	for l := 1; l <= 7; l++ {
		for s, sl := range lens {
			if int(sl) != l {
				continue
			}
			n++
			space += 128 >> l
			if space > 128 {
				return false
			}
			r := int(bits.Reverse8(uint8(code << (8 - l))))
			for j := r; j < 128; j += 1 << l {
				t[j] = uint16(s)<<4 | uint16(l)
			}
			code++
		}
		code <<= 1
	}
	return space == 128 || n == 1
}

func (z *Inflater) huffman(buf []byte, w int) (int, error) {
	if z.pendLen > 0 {
		w = z.match(buf, w, z.pendLen, z.pendOff)
		if z.pendLen > 0 {
			return w, nil
		}
	}
	lit, off := z.lit, z.off
	for {
		if len(buf)-w >= fastOut && len(z.in)-z.pos >= fastIn {
			var err error
			w, err = z.fast(buf, w)
			if err != nil || z.state != stHuffman {
				return w, err
			}
		}
		z.refill()
		e := lit[z.bb&(1<<litTableBits-1)]
		if e&(eExcept|eSub) == eExcept|eSub {
			z.take(litTableBits)
			e = lit[uint64(e>>16)+z.bb&(1<<(e>>8&15)-1)]
		}
		if e&eLiteral != 0 {
			if w == len(buf) {
				// Undo nothing: the symbol has not been consumed unless it
				// came from a subtable, so park it as a pending literal.
				return w, z.parkLiteral(e)
			}
			z.take(uint(e & 15))
			if z.short() {
				return w, ErrShort
			}
			buf[w] = byte(e >> 16)
			w++
			continue
		}
		if e&eExcept != 0 {
			if e&eBad != 0 {
				if z.over > 0 {
					return w, ErrShort
				}
				return w, ErrCorrupt
			}
			z.take(uint(e & 15))
			if z.short() {
				return w, ErrShort
			}
			z.state = stHeader
			return w, nil
		}
		z.take(uint(e >> 8 & 15))
		length := int(e>>16) + int(z.take(uint(e&31)-uint(e>>8&15)))
		z.refill()
		e = off[z.bb&(1<<offTableBits-1)]
		if e&(eExcept|eSub) == eExcept|eSub {
			z.take(offTableBits)
			e = off[uint64(e>>16)+z.bb&(1<<(e>>8&15)-1)]
		}
		if e&eExcept != 0 {
			return w, ErrCorrupt
		}
		z.take(uint(e >> 8 & 15))
		dist := int(e>>16) + int(z.take(uint(e&31)-uint(e>>8&15)))
		if z.short() {
			return w, ErrShort
		}
		if dist > w {
			return w, ErrCorrupt
		}
		w = z.match(buf, w, length, dist)
		if z.pendLen > 0 {
			return w, nil
		}
	}
}

// parkLiteral handles a literal decoded when the buffer is full. The main
// table path has consumed nothing yet; the subtable path has consumed the
// main bits, which are pushed back.
func (z *Inflater) parkLiteral(e uint32) error {
	z.pendLen, z.pendOff = 0, 0
	z.take(uint(e & 15))
	if z.short() {
		return ErrShort
	}
	z.pendLen = 1
	z.pendOff = -int(e>>16&0xff) - 1
	return nil
}

// match copies a match byte by byte, parking the rest if buf fills up.
func (z *Inflater) match(buf []byte, w, length, dist int) int {
	if dist < 0 { // parked literal
		if w < len(buf) {
			buf[w] = byte(-dist - 1)
			w++
			z.pendLen = 0
		}
		return w
	}
	n := min(length, len(buf)-w)
	if dist > w {
		dist = w
	}
	for i := range n {
		buf[w+i] = buf[w+i-dist]
	}
	z.pendLen, z.pendOff = length-n, dist
	return w + n
}

func load64(p unsafe.Pointer, i int) uint64 {
	return binary.LittleEndian.Uint64((*[8]byte)(unsafe.Add(p, i))[:])
}

func copy8(p unsafe.Pointer, d, s int) {
	*(*[8]byte)(unsafe.Add(p, d)) = *(*[8]byte)(unsafe.Add(p, s))
}

func copy16(p unsafe.Pointer, d, s int) {
	*(*[16]byte)(unsafe.Add(p, d)) = *(*[16]byte)(unsafe.Add(p, s))
}

// fast decodes while at least fastIn input bytes and fastOut output bytes
// remain, which lets it read and write whole words without further checks.
func (z *Inflater) fast(buf []byte, w int) (int, error) {
	in := unsafe.Pointer(unsafe.SliceData(z.in))
	out := unsafe.Pointer(unsafe.SliceData(buf))
	pos, bb, bn := z.pos, z.bb, z.bn
	lit, off := z.lit, z.off
	inEnd := len(z.in) - fastIn
	outEnd := len(buf) - fastOut
	var err error

	for pos <= inEnd && w <= outEnd {
		// Refill to at least 56 bits.
		bb |= load64(in, pos) << (bn & 63)
		pos += int(63-bn) >> 3
		bn |= 56

		e := lit[bb&(1<<litTableBits-1)]
		if e&eLiteral != 0 {
			// Up to four literals fit: 4*11 = 44 bits.
			bb >>= e & 15
			bn -= uint(e & 15)
			*(*byte)(unsafe.Add(out, w)) = byte(e >> 16)
			w++
			e = lit[bb&(1<<litTableBits-1)]
			if e&eLiteral != 0 {
				bb >>= e & 15
				bn -= uint(e & 15)
				*(*byte)(unsafe.Add(out, w)) = byte(e >> 16)
				w++
				e = lit[bb&(1<<litTableBits-1)]
				if e&eLiteral != 0 {
					bb >>= e & 15
					bn -= uint(e & 15)
					*(*byte)(unsafe.Add(out, w)) = byte(e >> 16)
					w++
					e = lit[bb&(1<<litTableBits-1)]
					if e&eLiteral != 0 {
						bb >>= e & 15
						bn -= uint(e & 15)
						*(*byte)(unsafe.Add(out, w)) = byte(e >> 16)
						w++
						continue
					}
				}
			}
			// 33 bits may be gone; a length needs up to 20 and is fine, but
			// the distance needs a refill below.
		}
		if e&eExcept != 0 {
			if e&eSub == 0 {
				if e&eBad != 0 {
					err = ErrCorrupt
					break
				}
				bb >>= e & 15
				bn -= uint(e & 15)
				z.state = stHeader
				break
			}
			bb >>= litTableBits
			bn -= litTableBits
			e = lit[(uint64(e>>16)+bb&(1<<(e>>8&15)-1))&(litTableSize-1)]
			if e&eLiteral != 0 {
				bb >>= e & 15
				bn -= uint(e & 15)
				*(*byte)(unsafe.Add(out, w)) = byte(e >> 16)
				w++
				continue
			}
			if e&eExcept != 0 {
				if e&eBad != 0 {
					err = ErrCorrupt
					break
				}
				bb >>= e & 15
				bn -= uint(e & 15)
				z.state = stHeader
				break
			}
		}
		length := int(e>>16) + int(bb&(1<<(e&31)-1)>>(e>>8&15))
		bb >>= e & 31
		bn -= uint(e & 31)
		if bn < 32 {
			bb |= load64(in, pos) << (bn & 63)
			pos += int(63-bn) >> 3
			bn |= 56
		}
		e = off[bb&(1<<offTableBits-1)]
		if e&eExcept != 0 {
			if e&eSub == 0 {
				err = ErrCorrupt
				break
			}
			bb >>= offTableBits
			bn -= offTableBits
			e = off[(uint64(e>>16)+bb&(1<<(e>>8&15)-1))&(offTableSize-1)]
			if e&eExcept != 0 {
				err = ErrCorrupt
				break
			}
		}
		dist := int(e>>16) + int(bb&(1<<(e&31)-1)>>(e>>8&15))
		bb >>= e & 31
		bn -= uint(e & 31)
		if dist > w {
			err = ErrCorrupt
			break
		}
		s, d, end := w-dist, w, w+length
		w = end
		switch {
		case dist >= 16:
			copy16(out, d, s)
			for d += 16; d < end; d += 16 {
				s += 16
				copy16(out, d, s)
			}
		case dist == 1:
			v := uint64(*(*byte)(unsafe.Add(out, s))) * 0x0101010101010101
			for ; d < end; d += 8 {
				*(*uint64)(unsafe.Add(out, d)) = v
			}
		case dist >= 8:
			for ; d < end; d += 8 {
				copy8(out, d, s)
				s += 8
			}
		default:
			// Expand the period until it is at least eight bytes.
			for d < end && d-s < 8 {
				copy8(out, d, s)
				d += d - s
			}
			for ; d < end; d += 8 {
				copy8(out, d, s)
				s += 8
			}
		}
	}
	// Hand whole unread bytes back so that the careful path can take over.
	bn &= 63
	pos -= int(bn >> 3)
	bn &= 7
	bb &= 1<<bn - 1
	z.pos, z.bb, z.bn = pos, bb, bn
	return w, err
}

// ZlibHeader validates a zlib header and returns the DEFLATE payload.
func ZlibHeader(in []byte) ([]byte, error) {
	if len(in) < 2 {
		return nil, ErrShort
	}
	if in[0]&15 != 8 || in[0]>>4 > 7 || (uint(in[0])<<8|uint(in[1]))%31 != 0 || in[1]&0x20 != 0 {
		return nil, ErrCorrupt
	}
	return in[2:], nil
}
