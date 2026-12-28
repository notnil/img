package jxl

import (
	"math/bits"
	"slices"
)

// uintConfig splits a number into an entropy coded token and raw bits.
type uintConfig struct {
	split         uint32
	exp, msb, lsb uint8
}

func (c *uintConfig) read(r *bitReader, logAlpha uint) {
	exp := r.bits(log2ceil(int(logAlpha) + 1))
	var msb, lsb uint32
	if exp != uint32(logAlpha) {
		msb = r.bits(log2ceil(int(exp) + 1))
		if msb > exp {
			fail("bad integer configuration")
		}
		lsb = r.bits(log2ceil(int(exp-msb) + 1))
	}
	if msb+lsb > exp {
		fail("bad integer configuration")
	}
	*c = uintConfig{1 << exp, uint8(exp), uint8(msb), uint8(lsb)}
}

// extend completes a token of at least split. The reader needs 31 bits.
func (c *uintConfig) extend(token uint32, r *bitReader) uint32 {
	msb, lsb := uint(c.msb), uint(c.lsb)
	n := (uint(c.exp) - msb - lsb + uint((token-c.split)>>((msb+lsb)&31))) & 31
	low := token & (1<<(lsb&31) - 1)
	high := token>>(lsb&31)&(1<<(msb&31)-1) | 1<<(msb&31)
	return (high<<n|r.take(n))<<(lsb&31) | low
}

const (
	probBits = 12
	probOne  = 1 << probBits
	ansEnd   = 0x130000
)

// An ansEntry is a bucket of the alias table, packed from the low end: 8 bits
// of cutoff, 8 of alias symbol, 16 each of probability, alias offset and the
// difference to the alias probability.
type ansEntry uint64

type prefixEntry struct {
	value uint16
	bits  uint8
}

const prefixRoot = 8

// An entropyCode decodes the symbols of a set of contexts.
type entropyCode struct {
	clusters  []uint8
	configs   []uintConfig
	usePrefix bool
	logAlpha  uint
	ans       []ansEntry
	prefix    [][]prefixEntry

	lz77      bool
	minSymbol uint32
	minLength uint32
	lengths   uintConfig
	distances int
}

func readCode(r *bitReader, contexts int, allowCopies bool) *entropyCode {
	c := &entropyCode{}
	if c.lz77 = r.flag(); c.lz77 {
		if !allowCopies {
			fail("nested copies")
		}
		c.minSymbol = r.u32(val(224), val(512), val(4096), from(15, 8))
		c.minLength = r.u32(val(3), val(4), from(2, 5), from(8, 9))
		c.lengths.read(r, 8)
		contexts++
	}
	c.clusters = []uint8{0}
	n := 1
	if contexts > 1 {
		c.clusters, n = readClusters(r, contexts)
	}
	c.distances = int(c.clusters[contexts-1])
	c.usePrefix = r.flag()
	c.logAlpha = 15
	if !c.usePrefix {
		c.logAlpha = uint(r.bits(2)) + 5
	}
	c.configs = make([]uintConfig, n)
	for i := range c.configs {
		c.configs[i].read(r, c.logAlpha)
	}
	if c.usePrefix {
		sizes := make([]int, n)
		for i := range sizes {
			sizes[i] = 1
			if r.flag() {
				k := uint(r.bits(4))
				sizes[i] = 1 + 1<<k + int(r.bits(k))
			}
			if sizes[i] > 1<<15 {
				fail("alphabet too large")
			}
		}
		c.prefix = make([][]prefixEntry, n)
		for i, size := range sizes {
			c.prefix[i] = readPrefix(r, size)
		}
	} else {
		size := 1 << c.logAlpha
		c.ans = make([]ansEntry, n*size)
		var probs [256]uint16
		for i := range n {
			clear(probs[:])
			readProbs(r, probs[:size])
			fillAlias(c.ans[i*size:][:size], probs[:size])
		}
	}
	r.check()
	return c
}

func readClusters(r *bitReader, contexts int) ([]uint8, int) {
	m := make([]uint8, contexts)
	if r.flag() {
		if n := uint(r.bits(2)); n > 0 {
			for i := range m {
				m[i] = uint8(r.bits(n))
			}
		}
	} else {
		front := r.flag()
		c := readCode(r, 1, contexts > 2)
		s := newSymbols(c, r, 0)
		for i := range m {
			v := s.read(r, 0)
			if v > 255 {
				fail("bad context map")
			}
			m[i] = uint8(v)
		}
		s.finish(r)
		if front {
			var order [256]uint8
			for i := range order {
				order[i] = uint8(i)
			}
			for i, at := range m {
				v := order[at]
				copy(order[1:int(at)+1], order[:at])
				order[0], m[i] = v, v
			}
		}
	}
	r.check()
	var seen [256]bool
	n := 0
	for _, v := range m {
		if !seen[v] {
			seen[v] = true
			n++
		}
	}
	if int(slices.Max(m))+1 != n {
		fail("bad context map")
	}
	return m, n
}

func readSmall(r *bitReader) int {
	if !r.flag() {
		return 0
	}
	n := uint(r.bits(3))
	return 1<<n + int(r.bits(n))
}

// The prefix code of the logarithms of the probabilities, by 7 bits.
var logCode = func() (t [128]struct{ value, bits uint8 }) {
	for _, c := range [14]struct{ code, bits, value uint8 }{
		{0b000, 3, 10}, {0b0000001, 7, 12}, {0b010, 3, 7}, {0b0011, 4, 3}, {0b100, 3, 6}, {0b101, 3, 8},
		{0b110, 3, 9}, {0b0111, 4, 5}, {0b1001, 4, 4}, {0b1011, 4, 1}, {0b1111, 4, 2}, {0b10001, 5, 0},
		{0b100001, 6, 11}, {0b1000001, 7, 13},
	} {
		for i := int(c.code); i < 128; i += 1 << c.bits {
			t[i].value, t[i].bits = c.value, c.bits
		}
	}
	return
}()

func readProbs(r *bitReader, p []uint16) {
	if r.flag() {
		if !r.flag() {
			v := readSmall(r)
			if v >= len(p) {
				fail("bad distribution")
			}
			p[v] = probOne
			return
		}
		a, b := readSmall(r), readSmall(r)
		if a == b || max(a, b) >= len(p) {
			fail("bad distribution")
		}
		v := uint16(r.bits(probBits))
		p[a], p[b] = v, probOne-v
		return
	}
	if r.flag() {
		n := readSmall(r) + 1
		if n > len(p) {
			fail("bad distribution")
		}
		for i := range n {
			p[i] = uint16(probOne / n)
			if i < probOne%n {
				p[i]++
			}
		}
		return
	}
	n := uint(0)
	for n < 3 && r.flag() {
		n++
	}
	shift := int(r.bits(n)) + 1<<n - 1
	if shift > 13 {
		fail("bad distribution")
	}
	size := readSmall(r) + 3
	if size > len(p) {
		fail("bad distribution")
	}
	var logs, runs [256]int
	top := -1
	for i := 0; i < size; i++ {
		if r.n < 7 {
			r.refill()
		}
		e := logCode[r.buf&127]
		r.take(uint(e.bits))
		logs[i] = int(e.value)
		if e.value == 13 {
			run := readSmall(r) + 4
			if i+run > size {
				fail("bad distribution")
			}
			runs[i] = run
			i += run - 1
			continue
		}
		if top < 0 || logs[i] > logs[top] {
			top = i
		}
	}
	if top < 0 || top+1 < size && logs[top+1] == 13 {
		fail("bad distribution")
	}
	sum, last := 0, 0
	for i := 0; i < size; i++ {
		if run := runs[i]; run > 0 {
			for k := range run {
				p[i+k] = uint16(last)
			}
			sum += run * last
			i += run - 1
			// A run after the omitted symbol repeats nothing.
			if sum >= probOne {
				fail("bad distribution")
			}
			continue
		}
		last = 0
		if logs[i] == 0 || i == top {
			continue
		}
		last = 1
		if z := logs[i] - 1; z > 0 {
			k := clampInt(shift-(probBits-z)>>1, 0, z)
			last = 1<<z + int(r.bits(uint(k)))<<(z-k)
		}
		p[i] = uint16(last)
		if sum += last; sum >= probOne {
			fail("bad distribution")
		}
	}
	p[top] = uint16(probOne - sum)
}

// fillAlias builds the alias table. The way buckets pair up is normative.
func fillAlias(out []ansEntry, p []uint16) {
	size := probOne / len(p)
	put := func(i, cutoff, symbol, offset int, other uint16) {
		out[i] = ansEntry(cutoff) | ansEntry(symbol)<<8 | ansEntry(p[i])<<16 |
			ansEntry(uint16(offset))<<32 | ansEntry(p[i]^other)<<48
	}
	for s, v := range p {
		if v == probOne {
			for i := range out {
				put(i, 0, s, i*size, probOne)
			}
			return
		}
	}
	var cut, symbol, offset, under, over [256]int
	nu, no := 0, 0
	for i, v := range p {
		cut[i] = int(v)
		if v != 0 {
			symbol[i] = i
		}
		if cut[i] < size {
			under[nu] = i
			nu++
		} else if cut[i] > size {
			over[no] = i
			no++
		}
	}
	for no > 0 {
		if nu == 0 {
			fail("bad distribution")
		}
		no--
		nu--
		o, u := over[no], under[nu]
		cut[o] -= size - cut[u]
		symbol[u], offset[u] = o, cut[o]
		if cut[o] < size {
			under[nu] = o
			nu++
		} else if cut[o] > size {
			over[no] = o
			no++
		}
	}
	for i := range p {
		if cut[i] == size {
			put(i, 0, i, 0, p[i])
			continue
		}
		put(i, cut[i], symbol[i], offset[i]-cut[i], p[symbol[i]])
	}
}

var lengthOrder = [18]uint8{1, 2, 3, 4, 0, 5, 17, 6, 16, 7, 8, 9, 10, 11, 12, 13, 14, 15}

func readPrefix(r *bitReader, size int) []prefixEntry {
	if size == 1 {
		return make([]prefixEntry, 1<<prefixRoot)
	}
	skip := r.bits(2)
	lengths := make([]uint8, size)
	if skip == 1 {
		n := int(r.bits(2)) + 1
		var s [4]int
		for i := range n {
			s[i] = int(r.bits(log2ceil(size)))
			if s[i] >= size || slices.Contains(s[:i], s[i]) {
				fail("bad prefix code")
			}
		}
		shape := [4][4]uint8{{}, {1, 1}, {1, 2, 2}, {2, 2, 2, 2}}[n-1]
		if n == 1 {
			t := make([]prefixEntry, 1<<prefixRoot)
			for i := range t {
				t[i].value = uint16(s[0])
			}
			return t
		}
		if n == 4 && r.flag() {
			shape = [4]uint8{1, 2, 3, 3}
		}
		for i := range n {
			lengths[s[i]] = shape[i]
		}
		return prefixTable(lengths, prefixRoot)
	}
	var code [18]uint8
	space, used := 32, 0
	for i := int(skip); i < 18 && space > 0; i++ {
		var v uint8
		switch r.bits(2) {
		case 0:
			v = 0
		case 1:
			v = 4
		case 2:
			v = 3
		case 3:
			if v = 2; r.flag() {
				if v = 1; r.flag() {
					v = 5
				}
			}
		}
		code[lengthOrder[i]] = v
		if v != 0 {
			space -= 32 >> v
			used++
		}
	}
	if used != 1 && space != 0 || used == 0 {
		fail("bad prefix code")
	}
	t := prefixTable(code[:], 5)
	prev, runOf, run := uint8(8), uint8(0), 0
	space = 1 << 15
	for i := 0; i < size && space > 0; {
		if r.n < 5 {
			r.refill()
		}
		e := t[r.buf&31]
		r.take(uint(e.bits))
		l := uint8(e.value)
		if l < 16 {
			run = 0
			lengths[i] = l
			i++
			if l != 0 {
				prev = l
				space -= 1 << 15 >> l
			}
			continue
		}
		extra := uint(l) - 14
		value := uint8(0)
		if l == 16 {
			value = prev
		}
		if runOf != value {
			run, runOf = 0, value
		}
		old := run
		if run > 0 {
			run = (run - 2) << extra
		}
		run += int(r.bits(extra)) + 3
		n := run - old
		if n > size-i {
			fail("bad prefix code")
		}
		for k := range n {
			lengths[i+k] = value
		}
		i += n
		if value != 0 {
			space -= n << (15 - value)
		}
		r.check()
	}
	if space != 0 {
		fail("bad prefix code")
	}
	return prefixTable(lengths, prefixRoot)
}

// prefixTable builds a lookup table by the next root bits. Entries of longer
// codes hold the position of a second table and the total length.
func prefixTable(lengths []uint8, root uint) []prefixEntry {
	var count, next [17]int
	n, only := 0, 0
	for s, l := range lengths {
		if l > 0 {
			count[l]++
			n++
			only = s
		}
	}
	t := make([]prefixEntry, 1<<root)
	if n <= 1 {
		for i := range t {
			t[i].value = uint16(only)
		}
		return t
	}
	code := 0
	for l := 1; l <= 15; l++ {
		code = (code + count[l-1]) << 1
		if l == 1 {
			code = 0
		}
		next[l] = code
	}
	if next[15]+count[15] != 1<<15 {
		fail("bad prefix code")
	}
	sub := make([]uint8, 1<<root)
	keys := make([]uint16, len(lengths))
	for s, l := range lengths {
		if l > 0 {
			k := bits.Reverse16(uint16(next[l])) >> (16 - l)
			next[l]++
			keys[s] = k
			if uint(l) > root {
				low := k & (1<<root - 1)
				sub[low] = max(sub[low], l-uint8(root))
			}
		}
	}
	for low, b := range sub {
		if b > 0 {
			t[low] = prefixEntry{uint16(len(t) - low), uint8(root) + b}
			t = append(t, make([]prefixEntry, 1<<b)...)
		}
	}
	for s, l := range lengths {
		switch k := int(keys[s]); {
		case l == 0:
		case uint(l) <= root:
			for i := k; i < 1<<root; i += 1 << l {
				t[i] = prefixEntry{uint16(s), l}
			}
		default:
			low := k & (1<<root - 1)
			base := low + int(t[low].value)
			b := sub[low]
			for i := k >> root; i < 1<<b; i += 1 << (l - uint8(root)) {
				t[base+i] = prefixEntry{uint16(s), l - uint8(root)}
			}
		}
	}
	return t
}

// copyWindow is how far back copies reach.
const copyWindow = 1 << 20

// symbols decodes a stream of numbers.
type symbols struct {
	code  *entropyCode
	state uint32

	width    int
	window   []uint32
	count    int
	copyFrom int
	copyLeft uint32
}

// newSymbols starts a stream. The width is the unit of two-dimensional copy
// distances, or zero.
func newSymbols(c *entropyCode, r *bitReader, width int) *symbols {
	s := &symbols{}
	s.start(c, r, width)
	return s
}

func (s *symbols) start(c *entropyCode, r *bitReader, width int) {
	*s = symbols{code: c, state: ansEnd, width: width, window: s.window[:0]}
	if !c.usePrefix {
		s.state = r.bits(32)
	}
}

func (s *symbols) finish(r *bitReader) {
	r.check()
	if s.state != ansEnd {
		fail("corrupt entropy coded data")
	}
}

// token decodes one symbol. The reader needs 16 bits.
func (s *symbols) token(r *bitReader, cluster uint8) uint32 {
	c := s.code
	if c.usePrefix {
		t := c.prefix[cluster]
		e := t[r.buf&(1<<prefixRoot-1)]
		if e.bits > prefixRoot {
			at := int(r.buf&(1<<prefixRoot-1)) + int(e.value)
			r.take(prefixRoot)
			e = t[at+int(r.buf&(1<<(e.bits-prefixRoot)-1))]
		}
		r.take(uint(e.bits))
		return uint32(e.value)
	}
	x := s.state & (probOne - 1)
	shift := (probBits - c.logAlpha) & 15
	i := x >> shift
	e := uint64(c.ans[int(cluster)<<(c.logAlpha&15)+int(i)])
	pos := x & (1<<shift - 1)
	alias := uint64(int64(uint64(uint8(e)))-1-int64(pos)) >> 63
	keep := -alias
	symbol := uint64(i) ^ (uint64(i)^e>>8&255)&keep
	e ^= e >> 32 & 0xffff0000 & keep
	pos += uint32(e>>32&keep) & 0xffff
	next := (s.state>>probBits)*uint32(e>>16&0xffff) + pos&0xffff
	if next < 1<<16 {
		next = next<<16 | r.take(16)
	}
	s.state = next
	return uint32(symbol)
}

// read decodes a number in the given context.
func (s *symbols) read(r *bitReader, context int) uint32 {
	return s.readCluster(r, s.code.clusters[context])
}

func (s *symbols) readSigned(r *bitReader, context int) int32 {
	return signed(s.readCluster(r, s.code.clusters[context]))
}

func (s *symbols) readCluster(r *bitReader, cluster uint8) uint32 {
	if s.code.lz77 {
		return s.readCopies(r, cluster)
	}
	r.refill()
	v := s.token(r, cluster)
	if g := &s.code.configs[cluster]; v >= g.split {
		v = g.extend(v, r)
	}
	return v
}

func (s *symbols) readCopies(r *bitReader, cluster uint8) uint32 {
	if s.copyLeft == 0 {
		r.refill()
		v := s.token(r, cluster)
		c := s.code
		if v < c.minSymbol {
			if g := &c.configs[cluster]; v >= g.split {
				v = g.extend(v, r)
			}
			s.push(v)
			return v
		}
		n := v - c.minSymbol
		if n >= c.lengths.split {
			n = c.lengths.extend(n, r)
		}
		if s.count == 0 || n > 1<<31 {
			fail("bad copy")
		}
		s.copyLeft = n + c.minLength
		r.refill()
		d := s.token(r, uint8(c.distances))
		if g := &c.configs[c.distances]; d >= g.split {
			d = g.extend(d, r)
		}
		dist := int(d) + 1
		if s.width > 0 {
			if d >= uint32(len(nearCopies)) {
				dist = int(d) - len(nearCopies) + 1
			} else {
				k := nearCopies[d]
				dist = max(int(k[1])*s.width+int(k[0]), 1)
			}
		}
		s.copyFrom = s.count - min(dist, s.count, copyWindow)
	}
	v := s.window[s.copyFrom&(copyWindow-1)]
	s.copyFrom++
	s.copyLeft--
	s.push(v)
	return v
}

func (s *symbols) push(v uint32) {
	if len(s.window) < copyWindow {
		s.window = append(s.window, v)
	} else {
		s.window[s.count&(copyWindow-1)] = v
	}
	s.count++
}

// nearCopies are the x and y offsets of the first copy distances.
var nearCopies = [120][2]int8{
	{0, 1}, {1, 0}, {1, 1}, {-1, 1}, {0, 2}, {2, 0}, {1, 2}, {-1, 2}, {2, 1}, {-2, 1},
	{2, 2}, {-2, 2}, {0, 3}, {3, 0}, {1, 3}, {-1, 3}, {3, 1}, {-3, 1}, {2, 3}, {-2, 3},
	{3, 2}, {-3, 2}, {0, 4}, {4, 0}, {1, 4}, {-1, 4}, {4, 1}, {-4, 1}, {3, 3}, {-3, 3},
	{2, 4}, {-2, 4}, {4, 2}, {-4, 2}, {0, 5}, {3, 4}, {-3, 4}, {4, 3}, {-4, 3}, {5, 0},
	{1, 5}, {-1, 5}, {5, 1}, {-5, 1}, {2, 5}, {-2, 5}, {5, 2}, {-5, 2}, {4, 4}, {-4, 4},
	{3, 5}, {-3, 5}, {5, 3}, {-5, 3}, {0, 6}, {6, 0}, {1, 6}, {-1, 6}, {6, 1}, {-6, 1},
	{2, 6}, {-2, 6}, {6, 2}, {-6, 2}, {4, 5}, {-4, 5}, {5, 4}, {-5, 4}, {3, 6}, {-3, 6},
	{6, 3}, {-6, 3}, {0, 7}, {7, 0}, {1, 7}, {-1, 7}, {5, 5}, {-5, 5}, {7, 1}, {-7, 1},
	{4, 6}, {-4, 6}, {6, 4}, {-6, 4}, {2, 7}, {-2, 7}, {7, 2}, {-7, 2}, {3, 7}, {-3, 7},
	{7, 3}, {-7, 3}, {5, 6}, {-5, 6}, {6, 5}, {-6, 5}, {8, 0}, {4, 7}, {-4, 7}, {7, 4},
	{-7, 4}, {8, 1}, {8, 2}, {6, 6}, {-6, 6}, {8, 3}, {5, 7}, {-5, 7}, {7, 5}, {-7, 5},
	{8, 4}, {6, 7}, {-6, 7}, {7, 6}, {-7, 6}, {8, 5}, {7, 7}, {-7, 7}, {8, 6}, {8, 7},
}

// readPermutation reads a permutation of n items that keeps the first skip.
func readPermutation(r *bitReader, s *symbols, n, skip int) []uint32 {
	context := func(v uint32) int { return min(bits.Len32(v), 7) }
	end := s.read(r, context(uint32(n)))
	if int(end) > n-skip {
		fail("bad permutation")
	}
	lehmer := make([]uint32, end)
	prev := uint32(0)
	for i := range lehmer {
		prev = s.read(r, context(prev))
		if int(prev) >= n-skip-i {
			fail("bad permutation")
		}
		lehmer[i] = prev
	}
	r.check()
	out := make([]uint32, n)
	for i := range skip {
		out[i] = uint32(i)
	}
	// A tree of counts finds the k-th item that is left.
	lg := log2ceil(n - skip)
	tree := make([]uint32, 2<<lg)
	for i := range n - skip {
		tree[1<<lg+i] = 1
	}
	for i := 1<<lg - 1; i > 0; i-- {
		tree[i] = tree[2*i] + tree[2*i+1]
	}
	for i := range n - skip {
		k := uint32(0)
		if i < len(lehmer) {
			k = lehmer[i]
		}
		at := 1
		tree[1]--
		for at < 1<<lg {
			at *= 2
			if k >= tree[at] {
				k -= tree[at]
				at++
			}
			tree[at]--
		}
		out[skip+i] = uint32(skip + at - 1<<lg)
	}
	return out
}
