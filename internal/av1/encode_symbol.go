package av1

import (
	"math/bits"

	"github.com/notnil/img/internal/mem"
)

// symEncoder is the AV1 arithmetic encoder. Output words may hold a carry
// until finish resolves them.
type symEncoder struct {
	low uint64
	rng uint32
	cnt int32
	dry bool // only adapt the distributions
	out []uint16
}

// grow makes room for more output words.
func (e *symEncoder) grow() {
	g := mem.Uint16.Get(2*len(e.out) + 4096)[:len(e.out)]
	copy(g, e.out)
	mem.Uint16.Put(e.out)
	e.out = g
}

func (e *symEncoder) init() { *e = symEncoder{rng: 0x8000, cnt: -9, out: e.out[:0]} }

func (e *symEncoder) norm(low uint64, rng uint32) {
	d := int32(bits.LeadingZeros16(uint16(rng)))
	e.low = low << (d & 63)
	e.rng = rng << (d & 31)
	e.cnt += d
	if e.cnt >= 0 {
		e.flush()
	}
}

// flush moves whole bytes out of the window, which holds 25+cnt bits.
func (e *symEncoder) flush() {
	if cap(e.out)-len(e.out) < 8 {
		e.grow()
	}
	for e.cnt >= 0 {
		c := uint(e.cnt+16) & 63
		e.out = append(e.out, uint16(e.low>>c))
		e.low &= 1<<c - 1
		e.cnt -= 8
	}
}

func (e *symEncoder) finish() []byte {
	const m = 0x3fff
	v := (e.low+m)&^m | (m + 1)
	for s := e.cnt + 10; s > 0; s -= 8 {
		c := uint(s+6) & 63
		e.out = append(e.out, uint16(v>>c))
		v &= 1<<c - 1
	}
	b := mem.Bytes.Get(len(e.out)) // the caller recycles it
	carry := uint32(0)
	for i := len(b) - 1; i >= 0; i-- {
		carry += uint32(e.out[i])
		b[i] = byte(carry)
		carry >>= 8
	}
	mem.Uint16.Put(e.out)
	e.out = nil
	return b
}

func (e *symEncoder) boolP(f uint32, v bool) {
	if e.dry {
		return
	}
	s := (e.rng>>8)*(f>>6)>>1 + 4
	if v {
		e.norm(e.low+uint64(e.rng-s), s)
	} else {
		e.norm(e.low, e.rng-s)
	}
}

func (e *symEncoder) bit(v bool) { e.boolP(1<<14, v) }

func (e *symEncoder) bits(v, n int) {
	if e.dry {
		return
	}
	for n--; n >= 0; n-- {
		e.bit(v>>n&1 != 0)
	}
}

func (e *symEncoder) bool(cdf *[2]uint16, v bool) {
	p, n := uint32(cdf[0]), uint32(cdf[1])
	e.boolP(p, v)
	rate := 4 + n>>4
	if v {
		cdf[0] = uint16(p + (32768-p)>>rate)
	} else {
		cdf[0] = uint16(p - p>>rate)
	}
	if n < 32 {
		cdf[1]++
	}
}

// symbol encodes one of n+1 symbols.
func (e *symEncoder) symbol(cdf []uint16, n, val int) {
	cdf = cdf[:n+1]
	if !e.dry {
		r := e.rng >> 8
		u, v := e.rng, uint32(0)
		if val > 0 {
			u = r*uint32(cdf[val-1]>>6)>>1 + 4*uint32(n-val+1)
		}
		if val < n {
			v = r*uint32(cdf[val]>>6)>>1 + 4*uint32(n-val)
		}
		e.norm(e.low+uint64(e.rng-u), u-v)
	}
	count := cdf[n]
	rate := 4 + count>>4
	if n > 2 {
		rate++
	}
	for i := range cdf[:n] {
		if i < val {
			cdf[i] += (32768 - cdf[i]) >> (rate & 15)
		} else {
			cdf[i] -= cdf[i] >> (rate & 15)
		}
	}
	if count < 32 {
		count++
	}
	cdf[n] = count
}

// symbol4 encodes one of four symbols.
func (e *symEncoder) symbol4(cdf *[4]uint16, val int) {
	q := uint64(cdf[0]) | uint64(cdf[1])<<16 | uint64(cdf[2])<<32 | uint64(cdf[3])<<48
	if !e.dry {
		r := e.rng >> 8
		at := 16 * uint(val) & 63
		// The bound above each symbol, then the one below it.
		u := e.rng
		if val > 0 {
			u = r*(uint32(q>>(at-16&63)&0xffff)>>6)>>1 + uint32(16-4*val)
		}
		v := uint32(0)
		if val < 3 {
			v = r*(uint32(q>>at&0xffff)>>6)>>1 + uint32(12-4*val)
		}
		e.norm(e.low+uint64(e.rng-u), u-v)
	}
	q = adapt4(q, val)
	cdf[0], cdf[1], cdf[2], cdf[3] = uint16(q), uint16(q>>16), uint16(q>>32), uint16(q>>48)
}

// high encodes the part of a coefficient level from 3 up to 15.
func (e *symEncoder) high(cdf *[4]uint16, tok int) {
	tok -= 3
	for range 4 {
		e.symbol4(cdf, min(tok, 3))
		if tok < 3 {
			break
		}
		tok -= 3
	}
}

func (e *symEncoder) uniform(v, n int) {
	l := bits.Len(uint(n))
	m := 1<<l - n
	if v < m {
		e.bits(v, l-1)
	} else {
		e.bits((v+m)>>1, l-1)
		e.bits((v+m)&1, 1)
	}
}

func (e *symEncoder) golomb(v int) {
	v++
	n := bits.Len(uint(v)) - 1
	e.bits(0, n)
	e.bits(v, n+1)
}
