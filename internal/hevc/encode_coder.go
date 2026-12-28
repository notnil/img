package hevc

import (
	"math"
	"math/bits"
)

// coder is the arithmetic encoder. low holds pend settled bits, which a carry
// can still change, on top of ten that are in use.
type coder struct {
	low  uint64
	rng  uint32
	pend int
	out  []byte
	ctx  contexts

	dry  bool // only adapt the contexts and count the bits
	bits float32
}

// binCost is the price in bits of a bin by context state and by whether it is
// the unlikely symbol.
var binCost = func() (t [128][2]float32) {
	for s := range t {
		p := 0.5 * math.Pow(0.01875/0.5, float64(s>>1)/63)
		t[s] = [2]float32{float32(-math.Log2(1 - p)), float32(-math.Log2(p))}
	}
	return
}()

func (c *coder) start() {
	c.low, c.rng, c.pend = 0, 510, -1 // the first bit is always zero and left out
}

func (c *coder) bin(ctx int, v uint32) {
	s := c.ctx[ctx]
	miss := (uint32(s) ^ v) & 1
	c.ctx[ctx] = nextState[s&127][miss]
	if c.dry {
		c.bits += binCost[s&127][miss]
		return
	}
	lps := uint32(rangeLPS[s>>1&63][c.rng>>6&3])
	rng := c.rng - lps
	if miss != 0 {
		c.low += uint64(rng)
		rng = lps
	}
	c.shift(rng, bits.LeadingZeros32(rng)-23)
}

func (c *coder) shift(rng uint32, n int) {
	c.rng = rng << (uint(n) & 31)
	c.low <<= uint(n) & 31
	if c.pend += n; c.pend >= 32 {
		c.pend -= 32
		c.put(c.low>>(uint(10+c.pend)&63), 4)
		c.low &= 1<<(uint(10+c.pend)&63) - 1
	}
}

// put appends the low n bytes of v. The bit above them is a carry.
func (c *coder) put(v uint64, n int) {
	if v>>(8*n) != 0 {
		for i := len(c.out) - 1; ; i-- {
			c.out[i]++
			if c.out[i] != 0 {
				break
			}
		}
	}
	for n--; n >= 0; n-- {
		c.out = append(c.out, byte(v>>(8*n)))
	}
}

// raw codes n bits, at most 32, that are as likely set as not.
func (c *coder) raw(v uint32, n int) {
	if c.dry {
		c.bits += float32(n)
		return
	}
	if n > 16 {
		c.raw(v>>16, n-16)
		v, n = v&0xffff, 16
	}
	c.low <<= uint(n)
	c.low += uint64(c.rng) * uint64(v)
	if c.pend += n; c.pend >= 32 {
		c.pend -= 32
		c.put(c.low>>(uint(10+c.pend)&63), 4)
		c.low &= 1<<(uint(10+c.pend)&63) - 1
	}
}

// terminate codes the bin that ends a run of coded data when set.
func (c *coder) terminate(end bool) {
	if c.dry {
		return
	}
	c.rng -= 2
	if !end {
		c.shift(c.rng, bits.LeadingZeros32(c.rng)-23)
		return
	}
	c.low += uint64(c.rng)
	c.shift(2, 7)
	// Two more bits and the one that marks the end.
	n := c.pend + 3
	v := c.low>>7 | 1
	pad := -n & 7
	c.put(v<<pad, (n+pad)>>3)
}
