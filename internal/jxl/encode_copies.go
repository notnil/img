package jxl

import (
	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
)

// Screenshots and drawings repeat text and shapes, so their residuals repeat
// too. The entropy coder can copy a run of earlier numbers instead of coding
// each one: a symbol from minSymbol on gives the length, and a number in a
// context of its own the distance.

const (
	minCopy    = 4
	copyFlag   = token(1) << 63 // the token is the length of a copy
	copyHash   = 15             // bits
	copyChain  = 12             // places to try
	copyRange  = 256            // tokens that must be worth copyWorth bits
	copyWorth  = 10
	copyGain   = 0.99 // of the size, or copies are not used
	copySample = 48   // streams that tell whether copies are of use
)

var copyLengths = uintConfig{8, 3, 1, 0}

// rawBits is how many bits follow a symbol.
func (c *uintConfig) rawBits(symbol uint32) uint {
	if symbol < c.split {
		return 0
	}
	k := uint(c.msb + c.lsb)
	return uint(c.exp) - k + uint(symbol-c.split)>>(k&31)
}

// copyCosts has the bits that numbers take with a code, in 1/64 bits and with
// the raw ones.
type copyCosts struct {
	*encoderCode
	symbols [][maxSymbols]uint16 // for each cluster
}

func newCopyCosts(code *encoderCode) *copyCosts {
	c := &copyCosts{code, make([][maxSymbols]uint16, len(code.probs))}
	for i := range c.symbols {
		p := code.probs[i].p
		for s := range c.symbols[i] {
			f := uint32(0)
			if s < len(p) {
				f = uint32(p[s])
			}
			// What the code cannot write would have to join it.
			b := float32(probBits + 2)
			if f > 0 {
				b = probBits - log2(f)
			}
			c.symbols[i][s] = uint16(b * 64)
		}
	}
	return c
}

func (c *copyCosts) literal(t token) uint32 {
	k := c.clusters[t>>32]
	y, _, n := c.codes[k].config.splitValue(uint32(t))
	return uint32(c.symbols[k][y&(maxSymbols-1)]) + uint32(n)*64
}

// length is what a copy costs without its distance.
func (c *copyCosts) length(context int, n int) uint32 {
	y, _, k := copyLengths.splitValue(uint32(n - minCopy))
	if !c.copies {
		return 8*64 + uint32(k)*64
	}
	return uint32(c.symbols[c.clusters[context]][(y+c.first)&(maxSymbols-1)]) + uint32(k)*64
}

func (c *copyCosts) distance(code uint32) uint32 {
	if !c.copies {
		_, _, k := modularConfig.splitValue(code)
		return 5*64 + uint32(k)*64
	}
	i := c.clusters[len(c.clusters)-1]
	y, _, k := c.codes[i].config.splitValue(code)
	return uint32(c.symbols[i][y&(maxSymbols-1)]) + uint32(k)*64
}

// size is what the numbers of the code take, in bits. The description of the
// code counts in full, and the numbers scale times.
func (c *encoderCode) size(scale float32) float32 {
	var w bitWriter
	c.write(&w)
	data := float32(0)
	for i := range c.sums {
		p, h := c.probs[i].p, &c.sums[i]
		for s, v := range h.n[:h.size] {
			if v == 0 {
				continue
			}
			raw := c.codes[i].config.rawBits(uint32(s))
			if c.copies && uint32(s) >= c.first {
				raw = copyLengths.rawBits(uint32(s) - c.first)
			}
			data += float32(v) * (probBits - log2(uint32(p[s])) + float32(raw))
		}
	}
	return float32(w.len()) + data*scale
}

type copyFinder struct {
	head  [1 << copyHash]int32
	codes [120]struct{ dist, code int32 }
	near  int
	reach int32 // the largest distance in codes
}

func (f *copyFinder) start(width int) {
	for i := range f.head {
		f.head[i] = -1
	}
	f.near, f.reach = 0, 0
	for i, k := range nearCopies {
		d := int32(max(int(k[1])*width+int(k[0]), 1))
		known := false
		for _, c := range f.codes[:f.near] {
			known = known || c.dist == d
		}
		if !known {
			f.codes[f.near] = struct{ dist, code int32 }{d, int32(i)}
			f.near++
			f.reach = max(f.reach, d)
		}
	}
}

// code returns the number that stands for a distance.
func (f *copyFinder) code(d int32) uint32 {
	for i := 0; i < f.near && d <= f.reach; i++ {
		if c := &f.codes[i]; c.dist == d {
			return uint32(c.code)
		}
	}
	return uint32(d) + uint32(len(nearCopies)) - 1
}

// same counts the values from a and from b on that are equal.
func same(v []uint32, a, b, limit int) int {
	v = v[:min(b+limit, len(v))]
	k := 0
	for ; b+k+4 <= len(v); k += 4 {
		p, q := (*[4]uint32)(v[a+k:]), (*[4]uint32)(v[b+k:])
		if *p != *q {
			break
		}
	}
	for b+k < len(v) && v[a+k] == v[b+k] {
		k++
	}
	return k
}

var copyFinders mem.Pool[copyFinder]

// replace puts copies in a stream whose widest channel has the given width.
// It returns the new stream, in the place of the old one. The distances get the
// given context.
func (costs *copyCosts) replace(ts []token, width, context int) []token {
	n := len(ts)
	if n < 2*minCopy {
		return ts
	}
	values := mem.Uint32.Get(n)
	// sum has the cost of all tokens up to each one, in 1/64 bits.
	sum := mem.Uint32.Get(n + 1)
	prev := mem.Int32.Get(n)
	fs := copyFinders.Get(1)
	f := &fs[0]
	defer func() {
		mem.Uint32.Put(values)
		mem.Uint32.Put(sum)
		mem.Int32.Put(prev)
		copyFinders.Put(fs)
	}()
	f.start(width)
	sum[0] = 0
	for i, t := range ts {
		values[i] = uint32(t)
		sum[i+1] = sum[i] + costs.literal(t)
	}
	price := func(from, to int) int { return int(sum[to] - sum[from]) }
	hash := func(i int) uint32 {
		v := values[i:][:minCopy]
		return (((v[0]*0x9e3779b1+v[1])*0x9e3779b1+v[2])*0x9e3779b1 + v[3]) * 0x9e3779b1 >> (32 - copyHash)
	}
	insert := func(i int) {
		if i+minCopy <= n {
			h := hash(i)
			prev[i] = f.head[h]
			f.head[h] = int32(i)
		}
	}
	match := func(i int) (length, dist, gain int) {
		if i+minCopy > n || price(i, min(i+copyRange, n)) < copyWorth*64 {
			return 0, 0, 0
		}
		try := func(at int) {
			if at < 0 || at >= i || i-at > copyWindow-1 || length > 0 && (i+length >= n || values[at+length] != values[i+length]) {
				return
			}
			k := same(values, at, i, copyRange)
			if k < minCopy {
				return
			}
			d := i - at
			from := int(ts[i] >> 32)
			if k < copyRange && price(i, i+k)-int(costs.length(from, k)) <= gain {
				return
			}
			bill := int(costs.distance(f.code(int32(d))))
			g := price(i, i+k) - bill - int(costs.length(from, k))
			if g > 0 && k == copyRange {
				k += same(values, at+k, i+k, n)
				g = price(i, i+k) - bill - int(costs.length(from, k))
			}
			if g > gain {
				length, dist, gain = k, d, g
			}
		}
		try(i - 1)
		try(i - width)
		at := f.head[hash(i)]
		for range copyChain {
			if at < 0 {
				break
			}
			try(int(at))
			at = prev[at]
		}
		return length, dist, gain
	}
	out := ts[:0]
	for i := 0; i < n; {
		length, dist, gain := match(i)
		insert(i)
		if length == 0 {
			out = append(out, ts[i])
			i++
			continue
		}
		// The next token may start a better one.
		if length < 256 {
			if l, _, g := match(i + 1); l > 0 && g > gain+64 {
				out = append(out, ts[i])
				i++
				continue
			}
		}
		out = append(out, copyFlag|ts[i]>>32<<32|token(length-minCopy), newToken(context, f.code(int32(dist))))
		// The inside of a long run of one value is of no use.
		for k := i + 1; k < i+length; k++ {
			if dist > 1 || k > i+length-8 {
				insert(k)
			}
		}
		i += length
	}
	return out
}

// addCopies replaces repeated tokens in all streams if that makes the file
// smaller, and returns a code for the streams.
func addCopies(streams [][]token, widths []int, contexts int, config uintConfig, workers int) *encoderCode {
	plain := newCode(streams, contexts, config, false, workers)
	// Photographs have nothing to copy. A few streams tell.
	step := max(1, len(streams)/copySample)
	var few [][]token
	n, total := 0, 0
	for i, s := range streams {
		if i%step == 0 {
			few = append(few, s)
			n += len(s)
		}
		total += len(s)
	}
	if n == 0 {
		return plain
	}
	scale := float32(total) / float32(n)
	best := newCode(few, contexts, config, false, workers).size(scale) * copyGain
	costs := newCopyCosts(plain)
	var found *copyCosts
	try := make([][]token, len(few))
	for range 2 {
		par.Each(len(few), workers, func(i int) {
			try[i] = tokenPool.Get(len(few[i]))
			copy(try[i], few[i])
			try[i] = costs.replace(try[i], widths[i*step], contexts)
		})
		code := newCode(try, contexts, config, true, workers)
		for i := range try {
			tokenPool.Put(try[i])
		}
		size := code.size(scale)
		if size >= best {
			break
		}
		best, found = size, costs
		// Costs from an actual code lead to a better choice.
		costs = newCopyCosts(code)
	}
	if found == nil {
		return plain
	}
	par.Each(len(streams), workers, func(i int) {
		streams[i] = found.replace(streams[i], widths[i], contexts)
	})
	return newCode(streams, contexts, config, true, workers)
}
