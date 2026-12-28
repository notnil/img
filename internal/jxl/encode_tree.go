package jxl

import (
	"math/bits"
	"slices"

	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
)

func trailing(v uint32) int { return bits.TrailingZeros32(v) }

var modularConfig = uintConfig{16, 4, 1, 0}

// fixedTree has contexts by one property, for each of the channels.
func fixedTree(channels int, prop int32, pred uint8, limits []int32) *tree {
	t := &tree{nodes: []treeNode{{}}}
	addLeaf := func(at uint32) {
		t.nodes[at] = treeNode{-1, 0, uint32(len(t.leaves))}
		t.leaves = append(t.leaves, leaf{mul: 1, pred: pred})
	}
	fork := func(at uint32, prop, val int32) uint32 {
		n := uint32(len(t.nodes))
		t.nodes[at] = treeNode{prop, val, n}
		t.nodes = append(t.nodes, treeNode{}, treeNode{})
		return n
	}
	var ladder func(at uint32, l []int32)
	ladder = func(at uint32, l []int32) {
		if len(l) == 0 {
			addLeaf(at)
			return
		}
		k := len(l) / 2
		n := fork(at, prop, l[k])
		ladder(n, l[k+1:])
		ladder(n+1, l[:k])
	}
	at := uint32(0)
	for c := channels - 1; c > 0; c-- {
		n := fork(at, 0, int32(c-1))
		ladder(n, limits)
		at = n + 1
	}
	ladder(at, limits)
	return t
}

var gradientLimits = []int32{-500, -392, -255, -191, -127, -95, -63, -47, -31, -23, -15, -11, -7, -4, -3, -1, 0, 1, 3, 5, 7, 11, 15, 23, 31, 47, 63, 95, 127, 191, 255, 392, 500}
var weightedLimits = []int32{-500, -392, -255, -191, -127, -95, -63, -47, -31, -23, -15, -11, -7, -4, -3, -1, 0, 1, 3, 5, 7, 11, 15, 23, 31, 47, 63, 95, 127, 191, 255, 392, 500}

// sampleSet has some pixels to learn from: buckets of their properties and
// the cost of each predictor.
type sampleSet struct {
	props  []int32
	limits [][]int32 // of the buckets of each property
	preds  []uint8
	n      int
	bucket [][]uint8
	symbol [][]uint8
	raw    [][]uint8
	// symbols is how many of them the samples use.
	symbols int
	scale   float32 // pixels for each sample
}

const (
	maxBuckets   = 64
	learnSymbols = 128 // more than the configuration above can give
)

type learnConfig struct {
	samples   int
	props     []int32
	preds     []uint8
	threshold float32
	buckets   int
}

var learnConfigs = [...]learnConfig{
	{samples: 3 << 18, buckets: 32, threshold: 90, preds: []uint8{predWeighted, predGradient},
		props: []int32{0, propWeighted, propGradient, 10, 11, 12, 13, 14, 4, 5, 6, 7}},
	{samples: 1 << 20, buckets: 64, threshold: 110, preds: []uint8{predWeighted, predGradient, predW, predN, predSelect, predAvgWN, predAvgAll, predZero},
		props: []int32{0, propWeighted, propGradient, 10, 11, 12, 13, 14, 2, 3, 4, 5, 6, 7, 8, 16, 17, 18, 19}},
}

func learnTree(all []stream, o *EncodeOptions) *tree {
	if o.Effort <= 1 {
		n := 0
		for i := range all {
			n = max(n, len(all[i].channels))
		}
		return fixedTree(n, propGradient, predGradient, gradientLimits)
	}
	cfg := learnConfigs[min(o.Effort, 3)-2]
	if !o.Lossless {
		// These streams are a small part of the file.
		cfg.samples = 1 << 15
	}
	return gather(all, &cfg, o.Workers).learn(cfg.threshold, o.Workers)
}

// gather takes samples from runs of pixels all over the image.
func gather(all []stream, cfg *learnConfig, workers int) *sampleSet {
	total := 0
	for i := range all {
		for _, c := range all[i].channels {
			total += c.w * c.h
		}
	}
	// Rows are used in full, as finding their properties is the bulk of the
	// work.
	every := max(1, (total+cfg.samples/2)/cfg.samples)
	s := &sampleSet{props: cfg.props, preds: cfg.preds, scale: float32(every)}
	var props, preds uint32
	for _, p := range cfg.props {
		props |= 1 << p
	}
	for _, p := range cfg.preds {
		preds |= 1 << p
	}
	type part struct {
		props  [][]int32
		symbol [][]uint8
		raw    [][]uint8
	}
	parts := make([]part, len(all))
	par.Each(len(all), workers, func(i int) {
		p := &parts[i]
		p.props, p.symbol, p.raw = make([][]int32, len(cfg.props)), make([][]uint8, len(cfg.preds)), make([][]uint8, len(cfg.preds))
		n := neighbourPool.Get().(*neighbours)
		defer neighbourPool.Put(n)
		// Room for the expected number of samples, and some more.
		room := 1024
		for _, c := range all[i].channels {
			room += c.w*c.h/every*5/4 + c.w
		}
		for k := range p.props {
			p.props[k] = mem.Int32.Get(room)[:0]
		}
		for k := range p.symbol {
			p.symbol[k], p.raw[k] = mem.Bytes.Get(room)[:0], mem.Bytes.Get(room)[:0]
		}
		m := modular{channels: all[i].channels}
		seed := uint32(i)*2654435761 + 12345
		for ci, c := range all[i].channels {
			if c.w == 0 || c.h == 0 {
				continue
			}
			n.start(c.w)
			n.refs = slices.Grow(n.refs[:0], c.w*propsPerRef)
			// Large channels are read in bands, the first rows of which only
			// let the weighted predictor settle.
			const band, lead = 12, 2
			skip, rows, step := every, c.h, c.h
			if every > 2 {
				skip, rows, step = 2, band, band*every/2
			}
			for y0 := 0; y0 < c.h; y0 += step {
				seed = seed*1664525 + 1013904223
				if step > rows {
					// The next band starts at a random place again.
					y0 += int(seed>>16) % (step - rows)
					if y0 >= c.h {
						break
					}
				}
				sub := channel{w: c.w, h: min(rows, c.h-y0), stride: c.stride, pix: c.pix[y0*c.stride:]}
				for y := range sub.h {
					n.row(&sub, y, props, preds)
					if y0 > 0 && y < lead {
						continue
					}
					for x := range n.props[2] {
						n.props[2][x] = int32(y0 + y)
					}
					if props>>firstRefProp != 0 {
						n.references(&m, ci, y0+y)
					}
					first := (int(seed>>8) + y) % skip
					row := c.row(y0 + y)
					for k, id := range cfg.props {
						if id == 0 {
							for x := first; x < c.w; x += skip {
								p.props[k] = append(p.props[k], int32(ci))
							}
							continue
						}
						v := n.props[id][:c.w]
						for x := first; x < c.w; x += skip {
							p.props[k] = append(p.props[k], v[x])
						}
					}
					for k, id := range cfg.preds {
						v := n.preds[id][:c.w]
						for x := first; x < c.w; x += skip {
							y, _, r := modularConfig.splitValue(unsigned(row[x] - v[x]))
							p.symbol[k] = append(p.symbol[k], uint8(y))
							p.raw[k] = append(p.raw[k], uint8(r))
						}
					}
				}
			}
		}
	})
	s.limits, s.bucket = make([][]int32, len(cfg.props)), make([][]uint8, len(cfg.props))
	for k := range cfg.preds {
		n := 0
		for i := range parts {
			n += len(parts[i].symbol[k])
		}
		a, b := mem.Bytes.Get(n)[:0], mem.Bytes.Get(n)[:0]
		for i := range parts {
			a, b = append(a, parts[i].symbol[k]...), append(b, parts[i].raw[k]...)
			mem.Bytes.Put(parts[i].symbol[k])
			mem.Bytes.Put(parts[i].raw[k])
		}
		s.symbol, s.raw = append(s.symbol, a), append(s.raw, b)
		if len(a) > 0 {
			s.symbols = max(s.symbols, int(slices.Max(a))+1)
		}
	}
	s.n = len(s.symbol[0])
	if s.n > 0 {
		s.scale = float32(total) / float32(s.n)
	}
	par.Each(len(cfg.props), workers, func(k int) {
		v := mem.Int32.Get(s.n)[:0]
		for i := range parts {
			v = append(v, parts[i].props[k]...)
			mem.Int32.Put(parts[i].props[k])
		}
		s.limits[k] = quantiles(v, cfg.buckets)
		s.bucket[k] = mem.Bytes.Get(len(v))
		for i, x := range v {
			at, _ := slices.BinarySearch(s.limits[k], x)
			s.bucket[k][i] = uint8(at)
		}
		mem.Int32.Put(v)
	})
	return s
}

// quantiles picks up to n-1 limits that cut the values in even parts. A value
// falls in the bucket of the first limit that is not less than it.
func quantiles(v []int32, n int) (out []int32) {
	if len(v) == 0 {
		return nil
	}
	step := max(1, len(v)/(1<<14))
	var s []int32
	for i := 0; i < len(v); i += step {
		s = append(s, v[i])
	}
	slices.Sort(s)
	for i := 1; i < n; i++ {
		x := s[i*len(s)/n]
		if x == s[len(s)-1] {
			break
		}
		if len(out) == 0 || out[len(out)-1] != x {
			out = append(out, x)
		}
	}
	return out
}

type learnNode struct {
	lo, hi int
	pred   int
	cost   float32
	prop   int // to split by, or -1
	limit  int
	gain   float32
	at     uint32 // in the tree
}

func xlog(v uint32) float32 { return float32(float32(v) * log2(v)) }

// learn splits the samples as long as that saves bits, and releases them.
func (s *sampleSet) learn(threshold float32, workers int) *tree {
	t := &tree{nodes: []treeNode{{}}}
	order := mem.Int32.Get(s.n)
	for i := range order {
		order[i] = int32(i)
	}
	threshold /= s.scale
	level := []learnNode{{hi: s.n}}
	s.measure(&level[0], order)
	const maxLeaves = 1024
	for leaves := 1; len(level) > 0; {
		type task struct{ node, prop int }
		var tasks []task
		for i := range level {
			for p := range s.props {
				tasks = append(tasks, task{i, p})
			}
		}
		results := make([]learnNode, len(tasks))
		par.Each(len(tasks), workers, func(i int) {
			results[i] = s.split(&level[tasks[i].node], tasks[i].prop, order)
		})
		var next []learnNode
		for i := range level {
			n := &level[i]
			n.prop, n.gain = -1, threshold
			for _, r := range results[i*len(s.props):][:len(s.props)] {
				if r.prop >= 0 && r.gain > n.gain {
					n.prop, n.limit, n.gain = r.prop, r.limit, r.gain
				}
			}
			if n.prop < 0 || leaves >= maxLeaves {
				t.nodes[n.at] = treeNode{-1, 0, uint32(len(t.leaves))}
				t.leaves = append(t.leaves, leaf{mul: 1, pred: s.preds[n.pred]})
				continue
			}
			leaves++
			// Values above the limit come first.
			part, b := order[n.lo:n.hi], s.bucket[n.prop]
			sorted := mem.Int32.Get(len(part))[:0]
			for _, k := range part {
				if int(b[k]) > n.limit {
					sorted = append(sorted, k)
				}
			}
			mid := n.lo + len(sorted)
			for _, k := range part {
				if int(b[k]) <= n.limit {
					sorted = append(sorted, k)
				}
			}
			copy(part, sorted)
			mem.Int32.Put(sorted)
			child := uint32(len(t.nodes))
			t.nodes[n.at] = treeNode{s.props[n.prop], s.limits[n.prop][n.limit], child}
			t.nodes = append(t.nodes, treeNode{}, treeNode{})
			next = append(next, learnNode{lo: n.lo, hi: mid, at: child}, learnNode{lo: mid, hi: n.hi, at: child + 1})
		}
		level = next
		par.Each(len(level), workers, func(i int) { s.measure(&level[i], order) })
	}
	mem.Int32.Put(order)
	for k := range s.bucket {
		mem.Bytes.Put(s.bucket[k])
	}
	for k := range s.symbol {
		mem.Bytes.Put(s.symbol[k])
		mem.Bytes.Put(s.raw[k])
	}
	return t
}

// measure finds the best predictor for a node.
func (s *sampleSet) measure(n *learnNode, order []int32) {
	for k := range s.preds {
		var h [learnSymbols]uint32
		raw := 0
		sym, r := s.symbol[k], s.raw[k]
		for _, i := range order[n.lo:n.hi] {
			h[sym[i]&(learnSymbols-1)]++
			raw += int(r[i])
		}
		c := float32(raw) + xlog(uint32(n.hi-n.lo))
		for _, v := range h {
			if v > 0 {
				c -= xlog(v)
			}
		}
		if k == 0 || c < n.cost {
			n.pred, n.cost = k, c
		}
	}
}

// split finds the best limit for one property.
func (s *sampleSet) split(n *learnNode, prop int, order []int32) learnNode {
	best := learnNode{prop: -1}
	size := len(s.limits[prop]) + 1
	if size == 1 || n.hi-n.lo < 16 {
		return best
	}
	b := s.bucket[prop]
	var low, high [maxBuckets]float32
	for i := range size {
		low[i], high[i] = 1e30, 1e30
	}
	part := order[n.lo:n.hi]
	var raw, count [maxBuckets]uint32
	for _, i := range part {
		count[b[i]&(maxBuckets-1)]++
	}
	symbols := s.symbols
	h := mem.Uint32.Zeroed(size * symbols)
	defer mem.Uint32.Put(h)
	for k := range s.preds {
		if k > 0 {
			clear(h)
			clear(raw[:])
		}
		sym, r := s.symbol[k], s.raw[k]
		for _, i := range part {
			g := int(b[i])
			h[g*symbols+int(sym[i])]++
			raw[g&(maxBuckets-1)] += uint32(r[i])
		}
		// One sweep from each side.
		var sum [learnSymbols]uint32
		total, bits, logs := uint32(0), uint32(0), float32(0)
		sweep := func(g int) float32 {
			if count[g] > 0 {
				for y, v := range h[g*symbols:][:symbols] {
					if v > 0 {
						logs -= xlog(sum[y&(learnSymbols-1)])
						sum[y&(learnSymbols-1)] += v
						logs += xlog(sum[y&(learnSymbols-1)])
					}
				}
				total += count[g]
				bits += raw[g]
			}
			return float32(bits) + xlog(total) - logs
		}
		for g := range size - 1 {
			low[g] = min(low[g], sweep(g))
		}
		clear(sum[:])
		total, bits, logs = 0, 0, 0
		for g := size - 1; g > 0; g-- {
			high[g-1] = min(high[g-1], sweep(g))
		}
	}
	for g := range size - 1 {
		if gain := n.cost - low[g] - high[g]; best.prop < 0 || gain > best.gain {
			best.prop, best.limit, best.gain = prop, g, gain
		}
	}
	return best
}
