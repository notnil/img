package flate

import (
	"math"
	"unsafe"
)

// costUnit is the fixed point scale of symbol costs: 16 units per bit.
const costUnit = 16

// costs estimates how many bits each symbol takes, from the statistics of
// recently emitted data.
type costs struct {
	lit [256]int32
	len [maxMatch + 1]int32
	off [30]int32
}

func bitCost(total float64, f uint32) int32 {
	if f == 0 {
		return 13 * costUnit
	}
	return int32(min(15, max(1, math.Log2(total/float64(f)))) * costUnit)
}

// estimate primes the costs from raw data that is about to be compressed.
func (c *costs) estimate(data []byte) {
	var h [256]uint32
	for _, b := range data {
		h[b]++
	}
	for i := range c.lit {
		c.lit[i] = bitCost(float64(len(data))*1.1+1, h[i])
	}
	for l := 3; l <= maxMatch; l++ {
		s := lenSym[l-3]
		c.len[l] = (6 + int32(lenBits[s])) * costUnit
	}
	for i := range c.off {
		c.off[i] = (5 + int32(offBits[i])) * costUnit
	}
}

func (c *costs) update(lit *[288]uint32, off *[32]uint32) {
	total, matches := 0.0, 0.0
	for _, f := range lit[:286] {
		total += float64(f)
	}
	for _, f := range off[:30] {
		matches += float64(f)
	}
	if total < 2000 {
		return
	}
	for i := range c.lit {
		c.lit[i] = bitCost(total, lit[i])
	}
	for l := 3; l <= maxMatch; l++ {
		s := lenSym[l-3]
		c.len[l] = bitCost(total, lit[257+int(s)]) + int32(lenBits[s])*costUnit
	}
	for i := range c.off {
		c.off[i] = bitCost(matches+1, off[i]) + int32(offBits[i])*costUnit
	}
}

func (c *costs) match(l, dist int) int {
	return int(c.len[l] + c.off[offSym(uint32(dist-1))%30])
}

// gain returns how much a match saves over coding its bytes as literals.
func (c *costs) gain(data []byte, i, l, dist int) int {
	g := -c.match(l, dist)
	k := min(l, 16)
	for _, b := range data[i : i+k] {
		g += int(c.lit[b])
	}
	return g + (l-k)*costUnit/2
}

const optBlock = 48 << 10 // positions parsed together

type optMatch struct{ len, dist uint16 }

type optimalState struct {
	matches []optMatch
	start   [optBlock + 1]int32 // index of each position's first match
	cost    [optBlock + maxMatch + 1]int32
	from    [optBlock + maxMatch + 1]optMatch // step that reaches each position
	path    []optMatch
}

// optimal parses blocks with a shortest path search over symbol costs,
// refining the costs over a few passes.
func (c *compressor) optimal(data []byte, i int, final bool) {
	n := len(data)
	if n-i < 16 {
		c.lazy(data, i, final, 64, maxMatch, 64)
		return
	}
	if c.opt == nil {
		c.opt = new(optimalState)
	}
	p := unsafe.Pointer(unsafe.SliceData(data))
	for k := range c.head3 {
		c.head3[k] = -windowSize - 1
	}
	for j := max(0, i-windowSize); j < i && j+4 <= n; j++ {
		c.insert(p, j)
	}
	c.cost.estimate(data[i:min(n, i+optBlock)])
	for i < n {
		end := min(n, i+optBlock)
		if n-end < optBlock/4 {
			end = min(n, i+optBlock+0)
		}
		c.optimalBlock(data, i, end, final && end == n)
		i = end
	}
}

func (c *compressor) optimalBlock(data []byte, i, end int, final bool) {
	const depth, nice = 96, 128
	o := c.opt
	p := unsafe.Pointer(unsafe.SliceData(data))
	n := end - i
	o.matches = o.matches[:0]
	skip := 0
	for j := range n {
		o.start[j] = int32(len(o.matches))
		at := i + j
		if at+8 > len(data) {
			continue
		}
		cand := c.insert(p, at)
		v := load32p(p, at)
		h := hash3(v)
		q := int(c.head3[h])
		c.head3[h] = int32(at)
		if skip > 0 {
			skip--
			continue
		}
		limit := min(maxMatch, end-at)
		if limit < 4 {
			continue
		}
		best := 2
		if at-q <= windowSize && (load32p(p, q)^v)&0xffffff == 0 {
			o.matches = append(o.matches, optMatch{3, uint16(at - q - 1)})
			best = 3
		}
		low := max(0, at-windowSize)
		longest := max(best, 3)
		tail := load32p(p, at+longest-3)
		for d := depth; d > 0 && cand >= low; d-- {
			if load32p(p, cand+longest-3) == tail && load32p(p, cand) == v {
				l := 4 + matchLen(data, cand+4, at+4, limit-4)
				if l > longest {
					longest = l
					o.matches = append(o.matches, optMatch{uint16(l), uint16(at - cand - 1)})
					if l >= nice || l == limit {
						break
					}
					tail = load32p(p, at+longest-3)
				}
			}
			next := int(c.prev[cand&windowMask])
			if next >= cand {
				break
			}
			cand = next
		}
		if longest >= nice {
			skip = longest - 1
		}
	}
	o.start[n] = int32(len(o.matches))

	const passes = 3
	for pass := range passes {
		cost, from := o.cost[:n+1], o.from[:n+1]
		for k := range cost {
			cost[k] = math.MaxInt32
		}
		cost[0] = 0
		for j := range n {
			base := cost[j]
			if t := base + c.cost.lit[data[i+j]]; t < cost[j+1] {
				cost[j+1] = t
				from[j+1] = optMatch{1, 0}
			}
			l := 3
			for _, m := range o.matches[o.start[j]:o.start[j+1]] {
				oc := base + c.cost.off[offSym(uint32(m.dist))%30]
				if int(m.len) >= nice {
					l = int(m.len)
				}
				for ; l <= int(m.len); l++ {
					if t := oc + c.cost.len[l]; t < cost[j+l] {
						cost[j+l] = t
						from[j+l] = optMatch{uint16(l), m.dist}
					}
				}
			}
		}
		o.path = o.path[:0]
		for j := n; j > 0; j -= int(from[j].len) {
			o.path = append(o.path, from[j])
		}
		clear(c.litFreq[:])
		clear(c.offFreq[:])
		c.tokens = c.tokens[:0]
		at := i
		for k := len(o.path) - 1; k >= 0; k-- {
			m := o.path[k]
			if m.len == 1 {
				c.lit(data[at])
			} else {
				c.emitMatch(int(m.len), int(m.dist)+1)
			}
			at += int(m.len)
		}
		if pass < passes-1 {
			c.litFreq[256] = 1
			c.cost.update(&c.litFreq, &c.offFreq)
		}
	}
	// Tokens may exceed the usual block size here; the slice grows as needed.
	c.flush(data[i:end], final)
}
