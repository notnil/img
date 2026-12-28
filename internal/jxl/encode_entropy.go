package jxl

import (
	"encoding/binary"
	"math"
	"math/bits"

	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
)

type bitWriter struct {
	buf []byte
	acc uint64
	n   uint
}

// bits appends the low n bits of v, which has no others. n is at most 56.
func (w *bitWriter) bits(v uint64, n uint) {
	w.acc |= v << (w.n & 63)
	w.n += n
	if w.n >= 8 {
		k := w.n >> 3
		w.buf = binary.LittleEndian.AppendUint64(w.buf, w.acc)
		w.buf = w.buf[:len(w.buf)-8+int(k)]
		w.acc >>= k * 8 & 63
		w.n &= 7
	}
}

// reserve makes room for n more bytes.
func (w *bitWriter) reserve(n int) {
	if cap(w.buf)-len(w.buf) < n {
		b := mem.Bytes.Get(len(w.buf) + n)[:len(w.buf)]
		copy(b, w.buf)
		mem.Bytes.Put(w.buf)
		w.buf = b
	}
}

func (w *bitWriter) flag(v bool) {
	b := uint64(0)
	if v {
		b = 1
	}
	w.bits(b, 1)
}

func (w *bitWriter) align() {
	if w.n > 0 {
		w.bits(0, 8-w.n)
	}
}

func (w *bitWriter) len() int { return len(w.buf)*8 + int(w.n) }

// u32 writes v in the shortest of four ways.
func (w *bitWriter) u32(v uint32, a, b, c, d choice) {
	best := -1
	list := [4]choice{a, b, c, d}
	for i, k := range list {
		if v >= k.offset && uint64(v-k.offset)>>k.bits == 0 && (best < 0 || k.bits < list[best].bits) {
			best = i
		}
	}
	w.bits(uint64(best), 2)
	w.bits(uint64(v-list[best].offset), list[best].bits)
}

func (w *bitWriter) enum(v uint32) { w.u32(v, val(0), val(1), from(4, 2), from(6, 18)) }

// half writes a float whose value has to fit in 16 bits.
func (w *bitWriter) half(v float32) {
	b := math.Float32bits(v)
	exp := int(b>>23&255) - 112
	switch {
	case v == 0 || exp < -10:
		w.bits(0, 16)
	case exp <= 0:
		w.bits(uint64(b>>16&0x8000|(b&0x7fffff|0x800000)>>(14-exp)), 16)
	default:
		w.bits(uint64(b>>16&0x8000|uint32(exp)<<10|b>>13&0x3ff), 16)
	}
}

func unsigned(v int32) uint32 { return uint32(v<<1 ^ v>>31) }

// A token is a number to write along with its context in the high half.
type token uint64

// tokenPool recycles the streams.
var tokenPool mem.Pool[token]

func newToken(context int, v uint32) token { return token(uint64(context)<<32 | uint64(v)) }

// maxSymbols bounds the alphabets. The two standard configurations need half of
// it for numbers of 32 bits.
const maxSymbols = 256

// split is the inverse of extend: the symbol and raw bits for v.
func (c *uintConfig) splitValue(v uint32) (symbol, raw uint32, n uint) {
	if v < c.split {
		return v, 0, 0
	}
	msb, lsb := uint(c.msb), uint(c.lsb)
	top := uint(bits.Len32(v)-1) & 31
	m := v - 1<<top
	n = (top - msb - lsb) & 31
	symbol = c.split + uint32(top-uint(c.exp))<<((msb+lsb)&31) + m>>((top-msb)&31)<<(lsb&31) + m&(1<<(lsb&31)-1)
	return symbol, v >> (lsb & 31) & (1<<n - 1), n
}

type histogram struct {
	n     [maxSymbols]uint32
	total uint32
	size  int // symbols up to the last in use
	cost  float32
}

func (h *histogram) add(o *histogram) {
	for i, v := range o.n[:o.size] {
		h.n[i] += v
	}
	h.total += o.total
	h.size = max(h.size, o.size)
}

var logTable = func() (t [4096]float32) {
	for i := range t {
		t[i] = float32(math.Log2(float64(max(i, 1))))
	}
	return
}()

func log2(v uint32) float32 {
	if v < 4096 {
		return logTable[v]
	}
	s := uint(bits.Len32(v) - 12)
	return logTable[v>>(s&31)&4095] + float32(s)
}

// entropy is the number of bits that the symbols take.
func (h *histogram) entropy() float32 {
	s := float32(0)
	for _, v := range h.n[:h.size] {
		s += float32(float32(v) * log2(v))
	}
	return float32(float32(h.total)*log2(h.total)) - s
}

// coded is entropy with the limited precision of the probabilities: the rare
// symbols take more than their part from the others.
func (h *histogram) coded() float32 {
	s, taken, others := float32(0), float32(0), uint32(0)
	for _, v := range h.n[:h.size] {
		switch {
		case v == 0:
		case uint64(v)<<probBits < uint64(h.total):
			s += probBits * float32(v)
			taken += 1.0/probOne - float32(v)/float32(h.total)
		default:
			s += float32(v) * (log2(h.total) - log2(v))
			others += v
		}
	}
	// This is close to the logarithm of 1-taken for the few per cent it can be.
	return s + float32(others)*taken*(1+taken/2)*math.Log2E
}

// apart is how many bits it takes to code two histograms as one.
func (h *histogram) apart(o *histogram) float32 {
	if h.total == 0 || o.total == 0 {
		return 0
	}
	if h.size < o.size {
		h, o = o, h
	}
	s := float32(0)
	for i, v := range o.n[:o.size] {
		v += h.n[i]
		s += float32(float32(v) * log2(v))
	}
	for _, v := range h.n[o.size:h.size] {
		s += float32(float32(v) * log2(v))
	}
	t := h.total + o.total
	return float32(float32(t)*log2(t)) - s - h.cost - o.cost
}

// headerCost guesses the size of the description of a histogram.
func (h *histogram) headerCost() float32 {
	c := float32(12)
	for _, v := range h.n[:h.size] {
		if v > 0 {
			c += 4 + 0.25*log2(v)
		} else {
			c++
		}
	}
	return c
}

// cluster groups histograms that are alike. It returns the group of each and
// replaces the list by the sums.
func cluster(hs []histogram, limit int) ([]uint8, []histogram) {
	m := make([]uint8, len(hs))
	var used []int
	for i := range hs {
		if h := &hs[i]; h.total > 0 {
			h.cost = h.entropy()
			used = append(used, i)
		}
	}
	if len(used) == 0 {
		return m, []histogram{{size: 1}}
	}
	// Seeds are far from each other.
	first := 0
	for k, i := range used {
		if hs[i].total > hs[used[first]].total {
			first = k
		}
	}
	near := make([]float32, len(used))
	group := make([]uint8, len(used))
	for i := range near {
		near[i] = math.MaxFloat32
	}
	const enough = 48
	var seeds []histogram
	for next := first; len(seeds) < limit; {
		seeds = append(seeds, hs[used[next]])
		s := &seeds[len(seeds)-1]
		near[next], group[next] = 0, uint8(len(seeds)-1)
		far := -1
		for k, i := range used {
			if near[k] == 0 {
				continue
			}
			if d := hs[i].apart(s); d < near[k] {
				near[k], group[k] = max(d, 0), uint8(len(seeds)-1)
			}
			if near[k] > enough && (far < 0 || near[k] > near[far]) {
				far = k
			}
		}
		if far < 0 {
			break
		}
		next = far
	}
	out := make([]histogram, len(seeds))
	for k, i := range used {
		out[group[k]].add(&hs[i])
	}
	// Merge groups as long as this saves more in headers than it costs.
	parent := make([]int, len(out))
	alive := make([]int, len(out))
	for i := range out {
		out[i].cost = out[i].entropy()
		parent[i], alive[i] = i, i
	}
	gain := func(a, b int) float32 {
		h := out[a]
		h.add(&out[b])
		return out[a].headerCost() + out[b].headerCost() - h.headerCost() - out[a].apart(&out[b])
	}
	type pair struct {
		to   int
		gain float32
	}
	best := make([]pair, len(out))
	search := func(a int) {
		best[a] = pair{-1, 0}
		for _, b := range alive {
			if b > a {
				if g := gain(a, b); g > best[a].gain {
					best[a] = pair{b, g}
				}
			}
		}
	}
	for _, a := range alive {
		search(a)
	}
	for {
		a := -1
		for _, i := range alive {
			if best[i].to >= 0 && (a < 0 || best[i].gain > best[a].gain) {
				a = i
			}
		}
		if a < 0 {
			break
		}
		b := best[a].to
		out[a].add(&out[b])
		out[a].cost = out[a].entropy()
		parent[b] = a
		for k, i := range alive {
			if i == b {
				alive = append(alive[:k], alive[k+1:]...)
				break
			}
		}
		for _, i := range alive {
			if i == a || best[i].to == a || best[i].to == b {
				search(i)
			} else if i < a {
				if g := gain(i, a); g > best[i].gain {
					best[i] = pair{a, g}
				}
			}
		}
	}
	number := make([]int, len(out))
	for i := range number {
		number[i] = -1
	}
	var sums []histogram
	last := uint8(0)
	k := 0
	for i := range m {
		if k < len(used) && used[k] == i {
			g := int(group[k])
			for parent[g] != g {
				g = parent[g]
			}
			if number[g] < 0 {
				number[g] = len(sums)
				sums = append(sums, out[g])
			}
			last = uint8(number[g])
			k++
		}
		m[i] = last
	}
	return m, sums
}

// A symbolCode writes the symbols of one cluster.
type symbolCode struct {
	config  uintConfig
	freq    [maxSymbols]uint16
	start   [maxSymbols]uint16
	inverse [maxSymbols]uint64
	places  [probOne]uint16
}

// An encoderCode is the counterpart of an entropyCode.
type encoderCode struct {
	clusters []uint8
	logAlpha uint
	sums     []histogram // of the clusters
	probs    []quantized
	codes    []symbolCode
	// copies tells that some tokens have copyFlag, and that the last context
	// is that of the distances. The shortest copy has the symbol first.
	copies bool
	first  uint32
}

var defaultConfig = uintConfig{16, 4, 2, 0}

var histogramPool mem.Pool[histogram]

// lengthSymbols is where the lengths of copies are counted.
const lengthSymbols = maxSymbols - 48

// newCode makes a code that suits the given streams. The configuration serves
// to find contexts that are alike; each group of them gets its own then.
func newCode(streams [][]token, contexts int, config uintConfig, copies bool, workers int) *encoderCode {
	c := &encoderCode{logAlpha: 5, copies: copies}
	if copies {
		contexts++
	}
	hs := countTokens(&histogramPool, streams, contexts, workers, func(hs []histogram, s []token) {
		for _, t := range s {
			y, _, _ := config.splitValue(uint32(t))
			if t&copyFlag != 0 {
				y, _, _ = copyLengths.splitValue(uint32(t))
				y += lengthSymbols
			}
			hs[t&^copyFlag>>32].n[y&(maxSymbols-1)]++
		}
	}, sumHistogram)
	c.clusters, c.sums = cluster(hs, 128)
	histogramPool.Put(hs)

	limit := uint32(maxSymbols)
	if copies {
		limit = lengthSymbols
	}
	vs := countTokens(&valuePool, streams, len(c.sums), workers, func(vs []valueCounts, s []token) {
		for _, t := range s {
			if t&copyFlag == 0 {
				vs[c.clusters[t>>32]][valueSlot(uint32(t))]++
			}
		}
	}, sumValues)
	c.codes = make([]symbolCode, len(c.sums))
	par.Each(len(c.codes), workers, func(i int) { c.codes[i].config = vs[i].choose(limit, config) })
	valuePool.Put(vs)

	hs = countTokens(&histogramPool, streams, len(c.sums), workers, func(hs []histogram, s []token) {
		for _, t := range s {
			k := c.clusters[t&^copyFlag>>32]
			y, _, _ := c.codes[k].config.splitValue(uint32(t))
			if t&copyFlag != 0 {
				y, _, _ = copyLengths.splitValue(uint32(t))
				y += lengthSymbols
			}
			hs[k].n[y&(maxSymbols-1)]++
		}
	}, sumHistogram)
	copy(c.sums, hs)
	histogramPool.Put(hs)
	if copies {
		// The lengths follow the other symbols.
		c.first = 8
		for i := range c.sums {
			for s, v := range c.sums[i].n[:lengthSymbols] {
				if v > 0 {
					c.first = max(c.first, uint32(s)+1)
				}
			}
		}
		for i := range c.sums {
			h := &c.sums[i]
			var lengths [maxSymbols - lengthSymbols]uint32
			copy(lengths[:], h.n[lengthSymbols:])
			clear(h.n[lengthSymbols:])
			copy(h.n[c.first:], lengths[:])
			h.size = 0
			sumHistogram(h, &histogram{})
		}
	}
	for i := range c.sums {
		c.logAlpha = max(c.logAlpha, log2ceil(c.sums[i].size))
	}
	c.probs = make([]quantized, len(c.sums))
	par.Each(len(c.sums), workers, func(i int) {
		k := &c.codes[i]
		if uint(k.config.exp) > c.logAlpha {
			// No number needs more than a symbol.
			k.config = uintConfig{1 << c.logAlpha, uint8(c.logAlpha), 0, 0}
		}
		c.probs[i] = c.sums[i].normalize()
		k.fill(c.probs[i].p, c.logAlpha)
	})
	return c
}

// countTokens lets fn count the tokens of the streams in n counters, several
// at a time, and adds up the results.
func countTokens[T any](pool *mem.Pool[T], streams [][]token, n, workers int, fn func([]T, []token), sum func(a, b *T)) []T {
	total := 0
	for _, s := range streams {
		total += len(s)
	}
	parts := make([][]T, 1)
	if w := min(par.Workers(workers), len(streams)); w > 1 && total > 32*n {
		parts = make([][]T, w)
	}
	par.Each(len(parts), workers, func(i int) {
		parts[i] = pool.Zeroed(n)
		for _, s := range streams[i*len(streams)/len(parts) : (i+1)*len(streams)/len(parts)] {
			fn(parts[i], s)
		}
	})
	all := parts[0]
	var none T
	for i := range all {
		if len(parts) == 1 {
			sum(&all[i], &none)
		}
		for _, p := range parts[1:] {
			sum(&all[i], &p[i])
		}
	}
	for _, p := range parts[1:] {
		pool.Put(p)
	}
	return all
}

// sumHistogram adds b to a, neither of which has its total yet.
func sumHistogram(a, b *histogram) {
	a.total = 0
	for i, v := range b.n {
		a.n[i] += v
		if a.n[i] > 0 {
			a.total += a.n[i]
			a.size = i + 1
		}
	}
}

// valueCounts has how often each small number occurs, and ranges of bigger
// ones.
type valueCounts [smallValues + 2*(32-smallBits)]uint32

const (
	smallBits   = 10
	smallValues = 1 << smallBits
)

var valuePool mem.Pool[valueCounts]

func valueSlot(v uint32) int {
	if v < smallValues {
		return int(v)
	}
	n := bits.Len32(v) - 1
	return smallValues + 2*(n-smallBits) + int(v>>(uint(n-1)&31)&1)
}

func sumValues(a, b *valueCounts) {
	for i, v := range b {
		a[i] += v
	}
}

// choose returns the configuration that takes the fewest bits while all symbols
// are below the limit.
func (c *valueCounts) choose(limit uint32, base uintConfig) uintConfig {
	type entry struct{ value, count uint32 }
	list := make([]entry, 0, 64)
	for i, n := range c {
		if n == 0 {
			continue
		}
		v := uint32(i)
		if i >= smallValues {
			i -= smallValues
			v = uint32(2+i&1) << (i>>1 + smallBits - 1)
		}
		list = append(list, entry{v, n})
	}
	if len(list) == 0 {
		return base
	}
	largest := list[len(list)-1].value
	price := func(g *uintConfig) float32 {
		// The largest number of its range, not to go over the limit.
		if y, _, _ := g.splitValue(largest | largest>>1 | uint32(1)<<g.lsb - 1); y >= limit {
			return math.MaxFloat32
		}
		var h histogram
		raw := float32(0)
		for _, e := range list {
			y, _, n := g.splitValue(e.value)
			h.n[y&(maxSymbols-1)] += e.count
			raw += float32(e.count) * float32(n)
		}
		sumHistogram(&h, &histogram{})
		return raw + h.coded() + h.headerCost()
	}
	best, bestCost := base, price(&base)
	for exp := range uint8(9) {
		for msb := range min(exp, 3) + 1 {
			for lsb := range min(exp-msb, 2) + 1 {
				g := uintConfig{1 << exp, exp, msb, lsb}
				if cost := price(&g); cost < bestCost {
					best, bestCost = g, cost
				}
				if largest < g.split {
					break
				}
			}
			if largest < 1<<exp {
				break
			}
		}
		if largest < 1<<exp {
			break
		}
	}
	return best
}

// keepBits is how many bits below the top one of a probability are written.
func keepBits(shift, z int) int { return clampInt(shift-(probBits-z)>>1, 0, z) }

// quantized are probabilities that sum to probOne. The shift is the precision
// to write them with, all but the one of top.
type quantized struct {
	p          []uint16
	shift, top int
}

func (h *histogram) normalize() (best quantized) {
	only, used := 0, 0
	for i, v := range h.n[:h.size] {
		if v > 0 {
			only = i
			used++
		}
	}
	if used <= 1 {
		p := make([]uint16, only+1)
		p[only] = probOne
		return quantized{p: p}
	}
	bestCost := float32(math.MaxFloat32)
	for _, s := range [...]int{13, 11, 9, 7, 5, 3, 1} {
		q := h.quantize(s)
		var w bitWriter
		w.buf = make([]byte, 0, 256)
		q.write(&w)
		cost := float32(w.len())
		for i, v := range h.n[:h.size] {
			if v > 0 {
				cost += float32(float32(v) * (probBits - logTable[q.p[i]]))
			}
		}
		if cost < bestCost {
			best, bestCost = q, cost
		}
	}
	return best
}

func (h *histogram) quantize(shift int) quantized {
	p := make([]uint16, h.size)
	top := 0
	for i, v := range h.n[:h.size] {
		if v > h.n[top] {
			top = i
		}
	}
	step := func(v int) int {
		z := bits.Len(uint(v)) - 1
		return 1 << (z - keepBits(shift, z))
	}
	for {
		sum, before := 0, -1
		for i, v := range h.n[:h.size] {
			if v == 0 || i == top {
				continue
			}
			q := max(int((uint64(v)*probOne*2/uint64(h.total)+1)/2), 1)
			s := step(q)
			q = min((q+s/2)/s*s, probOne-1)
			// Rounding up may reach a coarser range.
			s = step(q)
			q = q / s * s
			p[i] = uint16(q)
			sum += q
			if q >= probOne/2 && i < top {
				before = i
			}
		}
		for sum >= probOne {
			k := -1
			for i, v := range p {
				if i != top && v > 1 && (k < 0 || v > p[k]) {
					k = i
				}
			}
			q := int(p[k]) - 1
			q = q / step(q) * step(q)
			sum -= int(p[k]) - q
			p[k] = uint16(q)
		}
		if before < 0 || p[before] < probOne/2 {
			p[top] = uint16(probOne - sum)
			return quantized{p, shift, top}
		}
		// No symbol before the omitted one may reach the top range.
		top = before
	}
}

func writeSmall(w *bitWriter, v int) {
	w.flag(v > 0)
	if v > 0 {
		n := uint(bits.Len(uint(v)) - 1)
		w.bits(uint64(n), 3)
		w.bits(uint64(v)-1<<n, n)
	}
}

// The codes of the logarithms, as logCode reads them.
var logCodes = [14]struct{ code, bits uint8 }{
	{0b10001, 5}, {0b1011, 4}, {0b1111, 4}, {0b0011, 4}, {0b1001, 4}, {0b0111, 4}, {0b100, 3},
	{0b010, 3}, {0b101, 3}, {0b110, 3}, {0b000, 3}, {0b100001, 6}, {0b0000001, 7}, {0b1000001, 7},
}

func (q *quantized) write(w *bitWriter) {
	p, shift, top := q.p, q.shift, q.top
	var used [2]int
	n := 0
	for i, v := range p {
		if v > 0 {
			if n < 2 {
				used[n] = i
			}
			n++
		}
	}
	if n <= 2 {
		w.flag(true)
		w.flag(n == 2)
		writeSmall(w, used[0])
		if n == 2 {
			writeSmall(w, used[1])
			w.bits(uint64(p[used[0]]), probBits)
		}
		return
	}
	w.flag(false)
	w.flag(false)
	k := bits.Len(uint(shift+1)) - 1
	w.bits(1<<k-1, uint(k))
	if k < 3 {
		w.flag(false)
	}
	w.bits(uint64(shift+1-1<<k), uint(k))
	writeSmall(w, len(p)-3)

	// The largest logarithm, the first if there are several, marks the symbol
	// that is left out. Any value will do for that one.
	logOf := func(v uint16) int { return bits.Len16(v) }
	before, after := 0, 0
	for i, v := range p {
		if i < top {
			before = max(before, logOf(v))
		} else {
			after = max(after, logOf(v))
		}
	}
	var logs, runs [maxSymbols]int
	for i := 0; i < len(p); i++ {
		if i == top {
			logs[i] = max(before+1, after)
			continue
		}
		run := 0
		if i > 0 && i-1 != top {
			for i+run < len(p) && i+run != top && p[i+run] == p[i-1] {
				run++
			}
		}
		if run >= 4 {
			logs[i], runs[i] = 13, run
			i += run - 1
			continue
		}
		logs[i] = logOf(p[i])
	}
	for i := 0; i < len(p); i++ {
		c := logCodes[logs[i]]
		w.bits(uint64(c.code), uint(c.bits))
		if runs[i] > 0 {
			writeSmall(w, runs[i]-4)
			i += runs[i] - 1
		}
	}
	for i := 0; i < len(p); i++ {
		if runs[i] > 0 {
			i += runs[i] - 1
			continue
		}
		if z := logs[i] - 1; z > 0 && i != top {
			k := keepBits(shift, z)
			w.bits((uint64(p[i])-1<<z)>>(z-k), uint(k))
		}
	}
}

func (c *symbolCode) fill(probs []uint16, logAlpha uint) {
	var p [1 << 8]uint16
	copy(p[:], probs)
	size := 1 << logAlpha
	var table [1 << 8]ansEntry
	fillAlias(table[:size], p[:size])
	at := 0
	for i, v := range probs {
		c.freq[i], c.start[i] = v, uint16(at)
		if v > 0 {
			c.inverse[i] = (1<<44 + uint64(v) - 1) / uint64(v)
		}
		at += int(v)
	}
	shift := probBits - logAlpha
	for x := range probOne {
		i := x >> shift
		pos := x & (1<<shift - 1)
		e := table[i]
		symbol, offset := i, pos
		if pos >= int(uint8(e)) {
			symbol = int(e >> 8 & 255)
			offset = int(uint16(pos + int(e>>32&0xffff)))
		}
		c.places[int(c.start[symbol])+offset] = uint16(x)
	}
}

func (w *bitWriter) config(c *uintConfig, logAlpha uint) {
	w.bits(uint64(c.exp), log2ceil(int(logAlpha)+1))
	if uint(c.exp) != logAlpha {
		w.bits(uint64(c.msb), log2ceil(int(c.exp)+1))
		w.bits(uint64(c.lsb), log2ceil(int(c.exp-c.msb)+1))
	}
}

// write describes the code.
func (c *encoderCode) write(w *bitWriter) {
	w.flag(c.copies)
	if c.copies {
		w.u32(c.first, val(224), val(512), val(4096), from(15, 8))
		w.u32(minCopy, val(3), val(4), from(2, 5), from(8, 9))
		w.config(&copyLengths, 8)
	}
	if len(c.clusters) > 1 {
		c.writeClusters(w)
	}
	w.flag(false) // no prefix codes
	w.bits(uint64(c.logAlpha-5), 2)
	for i := range c.codes {
		w.config(&c.codes[i].config, c.logAlpha)
	}
	for i := range c.probs {
		c.probs[i].write(w)
	}
}

func (c *encoderCode) writeClusters(w *bitWriter) {
	var direct *bitWriter
	if n := log2ceil(len(c.probs)); n <= 3 {
		direct = new(bitWriter)
		direct.flag(true)
		direct.bits(uint64(n), 2)
		for _, v := range c.clusters {
			direct.bits(uint64(v), n)
		}
	}
	var order [256]uint8
	for i := range order {
		order[i] = uint8(i)
	}
	ts := make([]token, len(c.clusters))
	for i, v := range c.clusters {
		at := 0
		for order[at] != v {
			at++
		}
		copy(order[1:at+1], order[:at])
		order[0] = v
		ts[i] = newToken(0, uint32(at))
	}
	var coded bitWriter
	coded.flag(false)
	coded.flag(true)
	writeTokens(&coded, ts, 1)
	if direct != nil && direct.len() <= coded.len() {
		coded = *direct
	}
	w.append(&coded)
}

func (w *bitWriter) append(o *bitWriter) {
	for _, b := range o.buf {
		w.bits(uint64(b), 8)
	}
	w.bits(o.acc, o.n)
}

// writeTokens writes a stream along with a code of its own.
func writeTokens(w *bitWriter, ts []token, contexts int) {
	c := newCode([][]token{ts}, contexts, defaultConfig, false, 1)
	c.write(w)
	c.stream(w, ts)
}

// stream writes numbers with the code. The coder runs backward, and what it
// makes takes the place of the tokens.
func (c *encoderCode) stream(w *bitWriter, ts []token) {
	state := uint32(ansEnd)
	total := uint(64)
	for i := len(ts) - 1; i >= 0; i-- {
		t := ts[i]
		k := &c.codes[c.clusters[t&^copyFlag>>32]]
		s, raw, n := k.config.splitValue(uint32(t))
		if t&copyFlag != 0 {
			s, raw, n = copyLengths.splitValue(uint32(t))
			s += c.first
		}
		s &= maxSymbols - 1
		f := uint32(k.freq[s])
		chunk := uint64(raw)
		if state>>(32-probBits) >= f {
			chunk = chunk<<16 | uint64(state&0xffff)
			state >>= 16
			n += 16
		}
		// Up to 47 bits, with their number at the top.
		ts[i] = token(chunk | uint64(n)<<56)
		total += uint(n)
		hi, lo := bits.Mul64(uint64(state), k.inverse[s])
		q := uint32(hi<<20 | lo>>44)
		state = q<<probBits + uint32(k.places[(uint32(k.start[s])+state-q*f)&(probOne-1)])
	}
	w.reserve(int(total)/8 + 16)
	w.bits(uint64(state), 32)
	for _, v := range ts {
		w.bits(uint64(v)&(1<<56-1), uint(v>>56))
	}
}
