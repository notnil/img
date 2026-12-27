// Package ccitt decodes and encodes the bilevel fax compression of ITU-T T.4
// (Group 3) and T.6 (Group 4) as used inside TIFF files.
package ccitt

import (
	"encoding/binary"
	"errors"
	"math/bits"
	"strings"
	"sync"
)

var (
	ErrCorrupt = errors.New("ccitt: corrupt input")
	ErrShort   = errors.New("ccitt: unexpected end of input")
)

// Mode selects the coding.
type Mode int

const (
	RLE  Mode = iota // one-dimensional rows on byte boundaries, no EOL codes
	G31D             // Group 3, one-dimensional
	G32D             // Group 3, two-dimensional
	Group4
)

const runBits = 13

type runCode struct {
	run int16 // -1 when invalid
	len uint8
}

type bitCode struct {
	bits uint16
	len  uint8
}

type codeTables struct {
	dec [2][1 << runBits]runCode
	enc [2][104]bitCode
}

var loadTables = sync.OnceValue(func() *codeTables {
	t := new(codeTables)
	for c, s := range []string{whiteCodes, blackCodes} {
		for i := range t.dec[c] {
			t.dec[c][i].run = -1
		}
		for i, code := range strings.Fields(s) {
			v := 0
			for _, b := range code {
				v = v<<1 | int(b-'0')
			}
			run := i
			if i >= 64 {
				run = (i - 63) * 64
			}
			t.enc[c][i] = bitCode{uint16(v), uint8(len(code))}
			lo := v << (runBits - len(code))
			for k := range 1 << (runBits - len(code)) {
				t.dec[c][lo+k] = runCode{int16(run), uint8(len(code))}
			}
		}
	}
	return t
})

type reader struct {
	src []byte
	p   int
	bb  uint64 // left aligned; bits past bn are zero
	bn  int
	eof bool
}

// fill makes at least 32 bits available, zero padded past the end of input.
func (r *reader) fill() {
	if r.bn >= 32 {
		return
	}
	if r.p+4 <= len(r.src) {
		r.bb |= uint64(binary.BigEndian.Uint32(r.src[r.p:])) << (32 - r.bn)
		r.p += 4
		r.bn += 32
		return
	}
	for r.bn <= 56 && r.p < len(r.src) {
		r.bb |= uint64(r.src[r.p]) << (56 - r.bn)
		r.p++
		r.bn += 8
	}
}

func (r *reader) skip(n int) {
	if n > r.bn {
		r.eof = true
		r.bb, r.bn = 0, 0
		return
	}
	r.bb <<= n
	r.bn -= n
}

func (r *reader) align() {
	r.skip(r.bn & 7)
}

// run reads one complete run length.
func (r *reader) run(tab *[1 << runBits]runCode) (int, error) {
	total := 0
	for {
		r.fill()
		c := tab[r.bb>>(64-runBits)]
		if c.run < 0 {
			if r.bn < runBits {
				return 0, ErrShort
			}
			return 0, ErrCorrupt
		}
		r.skip(int(c.len))
		if r.eof {
			return 0, ErrShort
		}
		total += int(c.run)
		if c.run < 64 {
			return total, nil
		}
		if total > 1<<30 {
			return 0, ErrCorrupt
		}
	}
}

// eol consumes fill bits and an end-of-line code if one is next.
func (r *reader) eol() bool {
	r.fill()
	if r.bb>>(64-11) != 0 {
		return false
	}
	for r.bb == 0 {
		if r.bn == 0 && r.p >= len(r.src) {
			r.eof = true
			return false
		}
		r.bb, r.bn = 0, 0
		r.fill()
	}
	r.skip(bits.LeadingZeros64(r.bb) + 1)
	return true
}

// Decode expands src into rows of width bits, packed from the most
// significant bit and padded to stride bytes, with black pixels set. dst must
// be zeroed. It returns the number of complete rows.
func Decode(dst []byte, stride, width int, src []byte, mode Mode) (int, error) {
	t := loadTables()
	r := &reader{src: src}
	height := len(dst) / stride
	// Rows are lists of the positions where the colour changes, starting from
	// white, followed by sentinels at the right edge.
	ref := make([]int, 0, 64)
	cur := make([]int, 0, 64)
	ref = append(ref, width, width, width, width)
	for y := range height {
		var err error
		oneD := mode != Group4
		switch mode {
		case RLE:
			r.align()
		case G31D, G32D:
			got := r.eol()
			if r.eof {
				return y, ErrShort
			}
			if mode == G32D {
				if got || y > 0 {
					r.fill()
					oneD = r.bb>>63 == 1
					r.skip(1)
				}
			}
			if got && r.bb>>(64-12) == 1 {
				return y, nil // return to control
			}
		}
		if oneD {
			cur, err = r.row1D(cur[:0], width, t)
		} else {
			cur, err = r.row2D(cur[:0], ref, width, t)
		}
		if err != nil {
			return y, err
		}
		row := dst[y*stride : (y+1)*stride]
		for i := 0; i+1 < len(cur); i += 2 {
			setBits(row, cur[i], cur[i+1])
		}
		if len(cur)&1 == 1 {
			setBits(row, cur[len(cur)-1], width)
		}
		cur = append(cur, width, width, width, width)
		ref, cur = cur, ref
	}
	return height, nil
}

func (r *reader) row1D(cur []int, width int, t *codeTables) ([]int, error) {
	for x, c := 0, 0; ; c ^= 1 {
		n, err := r.run(&t.dec[c])
		if err != nil {
			return cur, err
		}
		x += n
		if x >= width {
			// Some writers let the last run spill over; clip it.
			return cur, nil
		}
		cur = append(cur, x)
	}
}

func (r *reader) row2D(cur, ref []int, width int, t *codeTables) ([]int, error) {
	a0, c, b := 0, 0, 0
	first := true
	for a0 < width {
		// b1 is the first change right of a0 with the colour opposite to c.
		for b > 1 && ref[b-1] > a0 {
			b -= 2
		}
		b = b&^1 | c
		if b >= len(ref) {
			b -= 2
		}
		for ref[b] < width && (ref[b] < a0 || ref[b] == a0 && !first) {
			b += 2
		}
		b1 := ref[b]
		r.fill()
		var a1 int
		switch v := r.bb; {
		case v>>63 == 1:
			r.skip(1)
			a1 = b1
		case v>>61 == 0b011:
			r.skip(3)
			a1 = b1 + 1
		case v>>61 == 0b010:
			r.skip(3)
			a1 = b1 - 1
		case v>>61 == 0b001:
			r.skip(3)
			n0, err := r.run(&t.dec[c])
			if err != nil {
				return cur, err
			}
			n1, err := r.run(&t.dec[c^1])
			if err != nil {
				return cur, err
			}
			a0 += n0
			if a0 >= width && n1 > 0 || a0 > width {
				return cur, ErrCorrupt
			}
			cur = append(cur, a0)
			a0 += n1
			if a0 > width {
				return cur, ErrCorrupt
			}
			cur = append(cur, a0)
			first = false
			continue
		case v>>60 == 0b0001:
			r.skip(4)
			a0 = ref[min(b+1, len(ref)-1)]
			first = false
			continue
		case v>>58 == 0b000011:
			r.skip(6)
			a1 = b1 + 2
		case v>>58 == 0b000010:
			r.skip(6)
			a1 = b1 - 2
		case v>>57 == 0b0000011:
			r.skip(7)
			a1 = b1 + 3
		case v>>57 == 0b0000010:
			r.skip(7)
			a1 = b1 - 3
		default:
			if r.bn < 12 {
				return cur, ErrShort
			}
			return cur, ErrCorrupt
		}
		if r.eof {
			return cur, ErrShort
		}
		if a1 < a0 || a1 > width {
			return cur, ErrCorrupt
		}
		cur = append(cur, a1)
		a0 = a1
		c ^= 1
		first = false
	}
	return cur, nil
}

// setBits sets bits lo to hi-1.
func setBits(row []byte, lo, hi int) {
	if lo >= hi {
		return
	}
	i, j := lo>>3, hi>>3
	m0, m1 := byte(0xFF>>(lo&7)), ^byte(0xFF>>(hi&7))
	if i == j {
		row[i] |= m0 & m1
		return
	}
	row[i] |= m0
	for k := i + 1; k < j; k++ {
		row[k] = 0xFF
	}
	if m1 != 0 {
		row[j] |= m1
	}
}

type writer struct {
	dst []byte
	bb  uint64
	bn  uint
}

func (w *writer) put(v uint32, n uint8) {
	w.bb = w.bb<<n | uint64(v)
	w.bn += uint(n)
	for w.bn >= 8 {
		w.bn -= 8
		w.dst = append(w.dst, byte(w.bb>>w.bn))
	}
}

func (w *writer) run(n int, tab *[104]bitCode) {
	for n >= 2560+64 {
		c := tab[103]
		w.put(uint32(c.bits), c.len)
		n -= 2560
	}
	if n >= 64 {
		c := tab[63+n>>6]
		w.put(uint32(c.bits), c.len)
		n &= 63
	}
	c := tab[n]
	w.put(uint32(c.bits), c.len)
}

// next returns the first position from x at which row's bit differs from c.
func next(row []byte, x, width int, c byte) int {
	if x >= width {
		return width
	}
	flip := -c // 0x00 or 0xFF
	if v := (row[x>>3] ^ flip) << (x & 7); v != 0 {
		return min(x+bits.LeadingZeros8(v), width)
	}
	i := x>>3 + 1
	end := (width + 7) >> 3
	for i+8 <= end {
		v := binary.BigEndian.Uint64(row[i:])
		if c != 0 {
			v = ^v
		}
		if v != 0 {
			return min(i<<3+bits.LeadingZeros64(v), width)
		}
		i += 8
	}
	for ; i < end; i++ {
		if v := row[i] ^ flip; v != 0 {
			return min(i<<3+bits.LeadingZeros8(v), width)
		}
	}
	return width
}

// EncodeGroup4 appends the Group 4 coding of src, laid out as for Decode.
func EncodeGroup4(dst, src []byte, stride, width int) []byte {
	t := loadTables()
	w := &writer{dst: dst}
	ref := make([]byte, stride)
	bit := func(row []byte, x int) byte { return row[x>>3] >> (7 - x&7) & 1 }
	for y := range len(src) / stride {
		row := src[y*stride : (y+1)*stride]
		a0, c := 0, byte(0)
		first := true
		for a0 < width {
			a1 := next(row, a0, width, c)
			// b1: skip pixels in ref of a colour that is not c, then those of c.
			b1 := a0
			if !first && bit(ref, a0) != c {
				b1 = next(ref, a0, width, c^1)
			} else if first && bit(ref, 0) == 1 {
				b1 = 0
				goto found
			}
			b1 = next(ref, b1, width, c)
		found:
			b2 := next(ref, b1, width, c^1)
			switch d := a1 - b1; {
			case b2 < a1:
				w.put(0b0001, 4)
				a0 = b2
				first = false
				continue
			case d == 0:
				w.put(1, 1)
			case d == 1:
				w.put(0b011, 3)
			case d == -1:
				w.put(0b010, 3)
			case d == 2:
				w.put(0b000011, 6)
			case d == -2:
				w.put(0b000010, 6)
			case d == 3:
				w.put(0b0000011, 7)
			case d == -3:
				w.put(0b0000010, 7)
			default:
				a2 := next(row, a1, width, c^1)
				w.put(0b001, 3)
				w.run(a1-a0, &t.enc[c])
				w.run(a2-a1, &t.enc[c^1])
				a0 = a2
				first = false
				continue
			}
			a0 = a1
			c ^= 1
			first = false
		}
		ref = row
	}
	w.put(1, 12)
	w.put(1, 12)
	if w.bn > 0 {
		w.put(0, uint8(8-w.bn))
	}
	return w.dst
}
