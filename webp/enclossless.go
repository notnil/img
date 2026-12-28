package webp

import (
	"math"
	"slices"

	"github.com/notnil/img/internal/bitio"
	"github.com/notnil/img/internal/huff"
	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
)

// A token is a literal pixel, a colour cache index or a copy. The kind is in
// the top two bits; copies have their length above bit 32 and the distance
// code below.
type token uint64

const (
	tokLiteral token = iota << 62
	tokCache
	tokCopy
	kindMask token = 3 << 62
)

const (
	maxCopy    = 4096
	cacheBase  = numLiteral + numLength
	hashBits   = 16
	maxWindow  = 1<<20 - 120
	chunkMin   = 1 << 15 // pixels handled by one goroutine step
	symRed     = 0       // offsets of the smaller alphabets, see histogram
	symBlue    = 256
	symAlpha   = 512
	symDist    = 768
	symSmall   = 808
	symGreenAt = symSmall
)

type llEncoder struct {
	w       bitio.Writer
	effort  int // 1 to 3
	workers int
}

// planeLUT finds the short code of a distance from its offset in rows and
// columns.
var planeLUT = func() (t [8][17]uint8) {
	for i, p := range planeCodes {
		t[p.y][p.x+8] = uint8(i + 1)
	}
	return
}()

func distanceCode(d, w int) int {
	y, x := d/w, d%w
	if x <= 8 && y < 8 {
		if c := planeLUT[y][x+8]; c != 0 {
			return int(c)
		}
	} else if x > w-8 && y < 7 {
		if c := planeLUT[y+1][x-w+8]; c != 0 {
			return int(c)
		}
	}
	return d + len(planeCodes)
}

// prefix splits a length or distance code into its symbol and extra bits.
func prefix(v int) (sym, n, extra int) {
	v--
	if v < 4 {
		return v, 0, 0
	}
	h := 31
	for v>>h == 0 {
		h--
	}
	n = h - 1
	return 2*h + v>>n&1, n, v & (1<<n - 1)
}

// Tokens and the state of the optimal parser are recycled.
var (
	tokenPool mem.Pool[token]
	matchPool mem.Pool[match]
	countPool mem.Pool[symCount]
)

// keep returns a copy of toks that takes no more room than it needs, and takes
// back toks.
func keep(toks []token) []token {
	out := tokenPool.Get(len(toks))
	copy(out, toks)
	tokenPool.Put(toks)
	return out
}

// links chains every position to the previous one that starts with the same
// two pixels. The result belongs to mem.Int32.
func links(p []uint32) []int32 {
	table := mem.Int32.Get(1 << hashBits)
	defer mem.Int32.Put(table)
	for i := range table {
		table[i] = -1
	}
	prev := mem.Int32.Get(len(p))
	for i := 0; i+1 < len(p); i++ {
		h := (p[i]*0x9E3779B1 ^ p[i+1]*0x85EBCA6B) * 0xC2B2AE35 >> (32 - hashBits)
		prev[i] = table[h]
		table[h] = int32(i)
	}
	if len(p) > 0 {
		prev[len(p)-1] = -1
	}
	return prev
}

func matchLen(p []uint32, a, b, limit int) int {
	x, y := p[a:a+limit], p[b:b+limit]
	for i, v := range y {
		if x[i] != v {
			return i
		}
	}
	return limit
}

type match struct{ n, dist int }

// find returns the best copy for position i that ends before end.
func find(p []uint32, prev []int32, i, w, end, depth int) (m match) {
	limit := min(end-i, maxCopy)
	if limit < 2 {
		return
	}
	// Distances with short codes come first and win ties.
	for _, d := range [2]int{1, w} {
		if d <= i {
			if n := matchLen(p, i-d, i, limit); n > m.n {
				m = match{n, d}
			}
		}
	}
	for c := int(prev[i]); c >= 0 && depth > 0 && m.n < limit && i-c < maxWindow; c = int(prev[c]) {
		depth--
		if p[c+m.n] != p[i+m.n] || p[c] != p[i] {
			continue
		}
		// A far copy costs more bits, so it must be longer.
		if n := matchLen(p, c, i, limit); n > m.n+1 || n > m.n && (i-c < 1<<12 || n > 16) {
			m = match{n, i - c}
		}
		if m.n >= 256 {
			break
		}
	}
	return m
}

// parse turns p[lo:hi] into tokens without the colour cache.
func parseGreedy(p []uint32, prev []int32, w, lo, hi, depth int) []token {
	toks := tokenPool.Get(hi - lo)[:0]
	for i := lo; i < hi; {
		m := find(p, prev, i, w, hi, depth)
		if m.n < 4 && !(m.n == 3 && m.dist == 1) {
			toks = append(toks, tokLiteral|token(p[i]))
			i++
			continue
		}
		// Look ahead for a start that reaches further.
		if m.n < 64 {
			best, at := i+m.n, i
			var bm match
			for j := i + 1; j < min(i+m.n, i+4); j++ {
				if n := find(p, prev, j, w, hi, depth/2); n.n >= 4 && j+n.n > best+1 {
					best, at, bm = j+n.n, j, n
				}
			}
			for ; i < at; i++ {
				toks = append(toks, tokLiteral|token(p[i]))
			}
			if bm.n > 0 {
				m = bm
			}
		}
		toks = append(toks, copyToken(m, w))
		i += m.n
	}
	return keep(toks)
}

// parseOptimal finds the cheapest sequence of tokens for p[lo:hi], given the
// price of each symbol.
func parseOptimal(p []uint32, prev []int32, w, lo, hi, depth, cacheBits int, price []float32) []token {
	n := hi - lo
	cost := mem.Float32.Get(n + 1)
	defer mem.Float32.Put(cost)
	cost[0] = 0
	from := matchPool.Get(n + 1) // the step that leads here; literals have n == 1
	defer matchPool.Put(from)
	for i := range cost[1:] {
		cost[1+i] = math.MaxFloat32
	}
	var cache []uint32
	shift := uint(32 - cacheBits)
	if cacheBits > 0 {
		cache = mem.Uint32.Zeroed(1 << cacheBits)
		defer mem.Uint32.Put(cache)
	}
	copyPrice := func(m match) float32 {
		s, a, _ := prefix(m.n)
		d, b, _ := prefix(distanceCode(m.dist, w))
		return price[symGreenAt+numLiteral+s] + price[symDist+d] + float32(a+b)
	}
	for i := 0; i < n; i++ {
		v := p[lo+i]
		lit := price[symGreenAt+v>>8&0xFF] + price[symRed+v>>16&0xFF] + price[symBlue+v&0xFF] + price[symAlpha+v>>24]
		if cache != nil {
			slot := v * cacheMul >> shift
			if cache[slot] == v {
				lit = price[symGreenAt+cacheBase+slot]
			}
			cache[slot] = v
		}
		if c := cost[i] + lit; c < cost[i+1] {
			cost[i+1], from[i+1] = c, match{1, 0}
		}
		m := find(p, prev, lo+i, w, hi, depth)
		if m.n < 2 {
			continue
		}
		relax := func(m match) {
			if c := cost[i] + copyPrice(m); c < cost[i+m.n] {
				cost[i+m.n], from[i+m.n] = c, m
			}
		}
		relax(m)
		if m.n >= 128 {
			// Too long to improve on. Nothing before its end needs a look.
			for k := i + 1; k < i+m.n; k++ {
				if cache != nil {
					u := p[lo+k]
					cache[u*cacheMul>>shift] = u
				}
			}
			i += m.n - 1
			continue
		}
		for k := 2; k < min(m.n, 20); k++ {
			relax(match{k, m.dist})
		}
		if m.n > 24 {
			relax(match{m.n - 1, m.dist})
			relax(match{m.n - 2, m.dist})
		}
	}
	toks := tokenPool.Get(n)
	at := n
	for i := n; i > 0; {
		m := from[i]
		i -= m.n
		at--
		if m.dist == 0 {
			toks[at] = tokLiteral | token(p[lo+i])
		} else {
			toks[at] = copyToken(m, w)
		}
	}
	out := tokenPool.Get(n - at)
	copy(out, toks[at:])
	tokenPool.Put(toks)
	return out
}

func copyToken(m match, w int) token {
	return tokCopy | token(m.n)<<32 | token(distanceCode(m.dist, w))
}

// histogram counts the symbols of the five alphabets: red, blue, alpha and
// distance at fixed offsets, then green, lengths and cache indices.
type histogram []uint32

func newHistogram(cacheBits int) histogram {
	n := symSmall + cacheBase
	if cacheBits > 0 {
		n += 1 << cacheBits
	}
	return make(histogram, n)
}

func (h histogram) parts() [5]histogram {
	return [5]histogram{h[symGreenAt:], h[symRed : symRed+256], h[symBlue : symBlue+256], h[symAlpha : symAlpha+256], h[symDist:symSmall]}
}

func (h histogram) add(t token) {
	switch t & kindMask {
	case tokLiteral:
		h[symGreenAt+t>>8&0xFF]++
		h[symRed+t>>16&0xFF]++
		h[symBlue+t&0xFF]++
		h[symAlpha+t>>24&0xFF]++
	case tokCache:
		h[symGreenAt+cacheBase+t&0xFFFF]++
	default:
		s, _, _ := prefix(int(t >> 32 & 0x1FFF))
		h[symGreenAt+numLiteral+s]++
		s, _, _ = prefix(int(uint32(t)))
		h[symDist+s]++
	}
}

func (t token) pixels() int {
	if t&kindMask == tokCopy {
		return int(t >> 32 & 0x1FFF)
	}
	return 1
}

var log2Table = func() (t [4096]float32) {
	for i := 1; i < len(t); i++ {
		t[i] = float32(math.Log2(float64(i)))
	}
	return
}()

func log2(v uint32) float32 {
	if v < uint32(len(log2Table)) {
		return log2Table[v]
	}
	s := 0
	for ; v >= uint32(len(log2Table)); v >>= 1 {
		s++
	}
	return log2Table[v] + float32(s)
}

// cost estimates the size in bits of the symbols counted in h and of the
// codes needed to send them.
func (h histogram) cost() float32 {
	c := float32(0)
	for _, p := range h.parts() {
		c += entropy(p)
	}
	return c
}

func entropy(p histogram) float32 {
	n, used, runs := uint32(0), 0, 0
	sum := float32(0)
	last := false
	for _, v := range p {
		if v != 0 {
			n += v
			used++
			sum -= float32(v) * log2(v)
		}
		if (v != 0) != last {
			runs++
			last = v != 0
		}
	}
	if used <= 1 {
		return 12
	}
	return max(sum+float32(n)*log2(n), float32(n)) + 40 + 3*float32(used) + 2.5*float32(runs)
}

// withCache goes through the tokens of p in order with a colour cache of 1<<bits
// entries and adds them to hist, if it is not nil. With change set, literals
// that the cache holds are replaced.
func withCache(p []uint32, chunks [][]token, bits int, hist histogram, change bool) {
	cache := mem.Uint32.Zeroed(1 << bits) // as in the decoder
	defer mem.Uint32.Put(cache)
	shift := uint(32 - bits)
	i := 0
	for _, toks := range chunks {
		for k, t := range toks {
			if t&kindMask == tokCopy {
				n := t.pixels()
				for _, v := range p[i : i+n] {
					cache[v*cacheMul>>shift] = v
				}
				i += n
			} else {
				v := uint32(t)
				slot := v * cacheMul >> shift
				if cache[slot] == v {
					t = tokCache | token(slot)
					if change {
						toks[k] = t
					}
				}
				cache[slot] = v
				i++
			}
			if hist != nil {
				hist.add(t)
			}
		}
	}
}

// image writes p, w pixels wide, as an entropy coded image. Only the main
// image may use the colour cache and several sets of codes.
func (e *llEncoder) image(p []uint32, w int, top bool) {
	h := len(p) / w
	prev := links(p)
	defer mem.Int32.Put(prev)
	depth := [4]int{0, 8, 32, 128}[e.effort]
	rows := h
	if top {
		rows = max(1, chunkMin/w)
	}
	n := (h + rows - 1) / rows
	chunks := make([][]token, n)
	defer func() {
		for _, c := range chunks {
			tokenPool.Put(c)
		}
	}()
	workers := e.workers
	if len(p) < 1<<15 {
		workers = 1
	}
	par.Each(n, workers, func(i int) {
		lo, hi := i*rows*w, min(h, (i+1)*rows)*w
		chunks[i] = parseGreedy(p, prev, w, lo, hi, depth)
	})
	if !top {
		e.w.Put(0, 1) // no colour cache
		e.tokens(chunks, make([]int, n), w, h, 0, nil, 0, workers)
		return
	}

	cacheBits, hist := e.pickCache(p, chunks, workers)
	copied := 0
	for _, toks := range chunks {
		for _, t := range toks {
			if t&kindMask == tokCopy {
				copied += t.pixels()
			}
		}
	}
	if e.effort > 1 && copied > len(p)/8 {
		for range e.effort - 1 {
			price := hist.prices()
			par.Each(n, workers, func(i int) {
				lo, hi := i*rows*w, min(h, (i+1)*rows)*w
				tokenPool.Put(chunks[i])
				chunks[i] = parseOptimal(p, prev, w, lo, hi, depth, cacheBits, price)
			})
			cacheBits, hist = e.pickCache(p, chunks, workers)
		}
	}
	starts := make([]int, n)
	for i := range starts {
		starts[i] = i * rows * w
	}
	if cacheBits > 0 {
		e.w.Put(1, 1)
		e.w.Put(uint32(cacheBits), 4)
	} else {
		e.w.Put(0, 1)
	}

	// Give every tile of the image one of several sets of codes.
	bits := 4
	limit := 1500 * e.effort
	for subSize(w, bits)*subSize(h, bits) > limit && bits < 9 {
		bits++
	}
	tw := subSize(w, bits)
	groups, hists := cluster(chunks, starts, w, h, bits, cacheBits, 16*e.effort, workers)
	if len(hists) == 1 {
		e.w.Put(0, 1)
		e.tokens(chunks, starts, w, h, cacheBits, nil, 0, workers)
		return
	}
	e.w.Put(1, 1)
	e.w.Put(uint32(bits-2), 3)
	img := make([]uint32, len(groups))
	for i, g := range groups {
		img[i] = 0xFF000000 | uint32(g)<<8
	}
	e.image(img, tw, false)
	e.tokens(chunks, starts, w, h, cacheBits, groups, bits, workers)
}

// pickCache decides on a size for the colour cache and applies it. It also
// returns the counts of the final tokens.
func (e *llEncoder) pickCache(p []uint32, chunks [][]token, workers int) (bits int, hist histogram) {
	sizes := []int{0, 10, 8, 6, 4}
	if e.effort == 1 {
		sizes = []int{0, 9}
	}
	hists := make([]histogram, len(sizes))
	costs := make([]float32, len(sizes))
	try := func(i int) {
		hists[i] = newHistogram(sizes[i])
		if sizes[i] > 0 {
			withCache(p, chunks, sizes[i], hists[i], false)
		} else {
			for _, toks := range chunks {
				for _, t := range toks {
					hists[i].add(t)
				}
			}
		}
		costs[i] = hists[i].cost()
	}
	par.Each(2, workers, try)
	best := 0
	if costs[1] < costs[0]*1.02 {
		par.Each(len(sizes)-2, workers, func(i int) { try(i + 2) })
		for i, c := range costs {
			if c < costs[best] && c != 0 {
				best = i
			}
		}
	}
	if sizes[best] > 0 {
		withCache(p, chunks, sizes[best], nil, true)
	}
	return sizes[best], hists[best]
}

type symCount struct {
	sym uint16
	n   uint16
}

// cluster divides the tiles of the image into groups with similar statistics.
func cluster(chunks [][]token, starts []int, w, h, bits, cacheBits, k, workers int) (groups []uint16, hists []histogram) {
	tw, th := subSize(w, bits), subSize(h, bits)
	size := len(newHistogram(cacheBits))
	groups = make([]uint16, tw*th)
	tiles := tw * th
	if tiles == 1 {
		return groups, make([]histogram, 1)
	}
	// Count the symbols of each tile and rank the tiles by their own entropy.
	// Tokens belong to the tile where they start.
	counts := make([][]symCount, tiles)
	rank := make([]float32, tiles)
	stores := make([][]symCount, th)
	par.Each(th, workers, func(ty int) {
		// Find the first token of this row of tiles.
		from, to := ty<<bits*w, min(h, (ty+1)<<bits)*w
		c := 0
		for c+1 < len(starts) && starts[c+1] <= from {
			c++
		}
		pos, k := starts[c], 0
		for pos < from {
			if k == len(chunks[c]) {
				c, k = c+1, 0
				continue
			}
			pos += chunks[c][k].pixels()
			k++
		}
		syms := make([][]uint16, tw)
		for t := range syms {
			syms[t] = mem.Uint16.Get(5 << (2 * bits))[:0]
		}
		for x := pos % w; pos < to; {
			if k == len(chunks[c]) {
				if c++; c == len(chunks) {
					break
				}
				k = 0
				continue
			}
			t := chunks[c][k]
			k++
			l := &syms[x>>bits]
			switch t & kindMask {
			case tokLiteral:
				*l = append(*l, uint16(symGreenAt+t>>8&0xFF), uint16(symRed+t>>16&0xFF), uint16(symBlue+t&0xFF), uint16(symAlpha+t>>24&0xFF))
			case tokCache:
				*l = append(*l, uint16(symGreenAt+cacheBase+int(t&0xFFFF)))
			default:
				s, _, _ := prefix(int(t >> 32 & 0x1FFF))
				d, _, _ := prefix(int(uint32(t)))
				*l = append(*l, uint16(symGreenAt+numLiteral+s), uint16(symDist+d))
			}
			n := t.pixels()
			pos += n
			for x += n; x >= w; x -= w {
			}
		}
		hist := histogram(mem.Uint32.Zeroed(size))
		total := 0
		for _, l := range syms {
			total += len(l)
		}
		store := countPool.Get(total)[:0]
		var ends []int
		for i, l := range syms {
			for _, s := range l {
				hist[s]++
			}
			rank[ty*tw+i] = hist.cost()
			at := len(store)
			for _, s := range l {
				if n := hist[s]; n != 0 {
					store = append(store, symCount{s, uint16(min(n, 65535))})
					hist[s] = 0
				}
			}
			ends = append(ends, at)
			mem.Uint16.Put(l)
		}
		mem.Uint32.Put(hist)
		exact := countPool.Get(len(store))
		copy(exact, store)
		countPool.Put(store)
		for i, at := range ends {
			end := len(exact)
			if i+1 < len(ends) {
				end = ends[i+1]
			}
			counts[ty*tw+i] = exact[at:end]
		}
		stores[ty] = exact
	})
	defer func() {
		for _, s := range stores {
			countPool.Put(s)
		}
	}()
	order := make([]int, tiles)
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		switch {
		case rank[a] < rank[b]:
			return -1
		case rank[a] > rank[b]:
			return 1
		}
		return 0
	})
	k = min(k, tiles)
	for i, t := range order {
		groups[t] = uint16(i * k / len(order))
	}
	hists = make([]histogram, k)
	for g := range hists {
		hists[g] = make(histogram, size)
	}
	sum := func() {
		par.Each(k, workers, func(g int) {
			clear(hists[g])
			for i, list := range counts {
				if int(groups[i]) == g {
					for _, c := range list {
						hists[g][c.sym] += uint32(c.n)
					}
				}
			}
		})
	}
	sum()
	prices := make([][]float32, k)
	for range 5 {
		par.Each(k, workers, func(g int) {
			prices[g] = hists[g].prices()
		})
		par.Rows(tiles, 16, workers, func(lo, hi int) {
			for i := lo; i < hi; i++ {
				best, at := float32(math.MaxFloat32), 0
				for g, p := range prices {
					c := float32(0)
					for _, s := range counts[i] {
						c += float32(s.n) * p[s.sym]
					}
					if c < best {
						best, at = c, g
					}
				}
				groups[i] = uint16(at)
			}
		})
		sum()
	}
	return merge(groups, hists, workers)
}

// prices returns the bits each symbol takes in a code made for h.
func (h histogram) prices() []float32 {
	out := make([]float32, len(h))
	o := 0
	for _, p := range [5][2]int{{symRed, 256}, {symBlue, 512}, {symAlpha, 768}, {symDist, symSmall}, {symGreenAt, len(h)}} {
		n := uint32(0)
		for _, v := range h[p[0]:p[1]] {
			n += v
		}
		l := log2(n + 1)
		for ; o < p[1]; o++ {
			if h[o] != 0 {
				out[o] = l - log2(h[o])
			} else {
				out[o] = l + 4
			}
		}
	}
	return out
}

// merge joins groups as long as the codes saved are worth more than the
// precision lost.
func merge(groups []uint16, hists []histogram, workers int) ([]uint16, []histogram) {
	k := len(hists)
	cost := make([]float32, k)
	alive := make([]bool, k)
	to := make([]int, k)
	for i, h := range hists {
		to[i] = i
		cost[i] = h.cost()
		for _, v := range h {
			if v != 0 {
				alive[i] = true
				break
			}
		}
	}
	joint := func(a, b histogram) float32 {
		sum := histogram(mem.Uint32.Get(len(a)))
		defer mem.Uint32.Put(sum)
		for i, v := range a {
			sum[i] = v + b[i]
		}
		return sum.cost()
	}
	gain := make([][]float32, k) // gain[i][j] for j < i
	row := func(i int) {
		for j := range i {
			gain[i][j] = 0
			if alive[i] && alive[j] {
				gain[i][j] = cost[i] + cost[j] - joint(hists[i], hists[j])
			}
		}
	}
	for i := range gain {
		gain[i] = make([]float32, i)
	}
	par.Each(k, workers, row)
	for {
		best, bi, bj := float32(0), -1, -1
		for i := range gain {
			for j, g := range gain[i] {
				if g > best {
					best, bi, bj = g, i, j
				}
			}
		}
		if bi < 0 {
			break
		}
		for i, v := range hists[bi] {
			hists[bj][i] += v
		}
		alive[bi] = false
		cost[bj] = hists[bj].cost()
		to[bi] = bj
		for j := range gain[bi] {
			gain[bi][j] = 0
		}
		for i := bi + 1; i < k; i++ {
			gain[i][bi] = 0
		}
		row(bj)
		par.Each(k-bj-1, workers, func(i int) {
			i += bj + 1
			gain[i][bj] = 0
			if alive[i] {
				gain[i][bj] = cost[i] + cost[bj] - joint(hists[i], hists[bj])
			}
		})
	}
	// Renumber the groups in the order in which they are used.
	number := map[int]int{}
	var out []histogram
	for i, g := range groups {
		r := int(g)
		for to[r] != r {
			r = to[r]
		}
		n, ok := number[r]
		if !ok {
			n = len(out)
			number[r] = n
			out = append(out, hists[r])
		}
		groups[i] = uint16(n)
	}
	return groups, out
}

// tokens writes the codes and then the tokens themselves. groups is nil if
// there is a single set of codes.
func (e *llEncoder) tokens(chunks [][]token, starts []int, w, h, cacheBits int, groups []uint16, bits, workers int) {
	tw := subSize(w, bits)
	groupAt := func(x, y int) int {
		if groups == nil {
			return 0
		}
		return int(groups[y>>bits*tw+x>>bits])
	}
	n := 1
	for _, g := range groups {
		n = max(n, int(g)+1)
	}
	hists := make([]histogram, n)
	for i := range hists {
		hists[i] = newHistogram(cacheBits)
	}
	for c, toks := range chunks {
		x, y := starts[c]%w, starts[c]/w
		for _, t := range toks {
			hists[groupAt(x, y)].add(t)
			for x += t.pixels(); x >= w; x -= w {
				y++
			}
		}
	}
	codes := make([][]uint32, n) // code<<8 | length, laid out as a histogram
	for i, hist := range hists {
		codes[i] = make([]uint32, len(hist))
		out := histogram(codes[i]).parts()
		for k, p := range hist.parts() {
			e.code(p, out[k])
		}
	}
	parts := make([]bitio.Bits, len(chunks))
	all := e.w.Bits()
	par.Ordered(len(chunks), workers, func(c int) {
		b := bitio.NewWriter(mem.Bytes.Get(5*len(chunks[c]) + 64))
		x, y := starts[c]%w, starts[c]/w
		put := func(v uint32) { b.Put(v>>8, uint(v&0xFF)) }
		for _, t := range chunks[c] {
			code := codes[groupAt(x, y)]
			switch t & kindMask {
			case tokLiteral:
				put(code[symGreenAt+t>>8&0xFF])
				put(code[symRed+t>>16&0xFF])
				put(code[symBlue+t&0xFF])
				put(code[symAlpha+t>>24&0xFF])
			case tokCache:
				put(code[symGreenAt+cacheBase+t&0xFFFF])
			default:
				s, n, v := prefix(int(t >> 32 & 0x1FFF))
				put(code[symGreenAt+numLiteral+s])
				b.Put(uint32(v), uint(n))
				s, n, v = prefix(int(uint32(t)))
				put(code[symDist+s])
				b.Put(uint32(v), uint(n))
			}
			for x += t.pixels(); x >= w; x -= w {
				y++
			}
		}
		parts[c] = b.Bits()
	}, func(c int) error {
		if need := len(all.B) + len(parts[c].B) + 8; need > cap(all.B) {
			// Guess the final size from what is done.
			b := mem.Bytes.Get(max(need+need/4, need*len(chunks)/(c+1)))
			b = b[:copy(b, all.B)]
			mem.Bytes.Put(all.B)
			all.B = b
		}
		all.Append(parts[c])
		mem.Bytes.Put(parts[c].B)
		return nil
	})
	e.w = bitio.From(all)
}

// code writes a prefix code for the given frequencies and stores its words in
// out.
func (e *llEncoder) code(freq, out []uint32) {
	var used []int
	for s, f := range freq {
		if f != 0 {
			used = append(used, s)
			if len(used) > 2 {
				break
			}
		}
	}
	clear(out)
	if len(used) <= 2 && (len(used) == 0 || used[len(used)-1] < 256) {
		if len(used) == 0 {
			used = append(used, 0)
		}
		e.w.Put(1, 1)
		e.w.Put(uint32(len(used)-1), 1)
		if used[0] < 2 {
			e.w.Put(0, 1)
			e.w.Put(uint32(used[0]), 1)
		} else {
			e.w.Put(1, 1)
			e.w.Put(uint32(used[0]), 8)
		}
		if len(used) == 2 {
			e.w.Put(uint32(used[1]), 8)
			out[used[0]] = 0<<8 | 1
			out[used[1]] = 1<<8 | 1
		}
		return
	}
	lens := make([]uint8, len(freq))
	huff.Lengths(freq, lens, maxCodeLen)
	if len(used) > 1 {
		huff.Codes(lens, out)
	}

	// Run-length code the lengths.
	type item struct{ sym, extra uint8 }
	end := len(lens)
	for lens[end-1] == 0 {
		end--
	}
	var items []item
	var counts [19]uint32
	emit := func(s, x int) {
		items = append(items, item{uint8(s), uint8(x)})
		counts[s]++
	}
	prev := uint8(8)
	for i := 0; i < end; {
		v := lens[i]
		n := 1
		for i+n < end && lens[i+n] == v {
			n++
		}
		i += n
		if v == 0 {
			for n >= 3 {
				if n <= 10 {
					emit(17, n-3)
					n = 0
				} else {
					k := min(n, 138)
					emit(18, k-11)
					n -= k
				}
			}
		} else {
			if v != prev {
				emit(int(v), 0)
				n--
				prev = v
			}
			for n >= 3 {
				k := min(n, 6)
				emit(16, k-3)
				n -= k
			}
		}
		for ; n > 0; n-- {
			emit(int(v), 0)
		}
	}
	var cl [19]uint8
	var cw [19]uint32
	huff.Lengths(counts[:], cl[:], 7)
	single := 0
	for _, c := range counts {
		if c != 0 {
			single++
		}
	}
	if single > 1 {
		huff.Codes(cl[:], cw[:])
	}
	n := 19
	for n > 4 && cl[codeOrder[n-1]] == 0 {
		n--
	}
	e.w.Put(0, 1)
	e.w.Put(uint32(n-4), 4)
	for _, s := range codeOrder[:n] {
		e.w.Put(uint32(cl[s]), 3)
	}
	if len(items) == len(lens) || len(items) < 2 {
		e.w.Put(0, 1)
		// Without a limit the lengths must cover the whole alphabet.
		if end < len(lens) {
			panic("webp: incomplete code lengths")
		}
	} else {
		e.w.Put(1, 1)
		nb := 2
		for (len(items)-2)>>nb != 0 {
			nb += 2
		}
		e.w.Put(uint32(nb/2-1), 3)
		e.w.Put(uint32(len(items)-2), uint(nb))
	}
	for _, it := range items {
		e.w.Put(cw[it.sym]>>8, uint(cw[it.sym]&0xFF))
		switch it.sym {
		case 16:
			e.w.Put(uint32(it.extra), 2)
		case 17:
			e.w.Put(uint32(it.extra), 3)
		case 18:
			e.w.Put(uint32(it.extra), 7)
		}
	}
}
