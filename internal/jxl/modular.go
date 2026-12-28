package jxl

import (
	"math/bits"

	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
)

// A channel is a plane of integers. The shifts tell how much smaller it is
// than the image, and are -1 for a palette.
type channel struct {
	w, h   int
	hs, vs int
	stride int
	pix    []int32
}

func newChannel(w, h, hs, vs int) *channel {
	return &channel{w: w, h: h, hs: hs, vs: vs, stride: w, pix: mem.Int32.Zeroed(w * h)}
}

// release recycles the pixels of a channel that has them for itself.
func (c *channel) release() {
	mem.Int32.Put(c.pix)
	c.pix = nil
}

func (c *channel) row(y int) []int32 { return c.pix[y*c.stride:][:c.w:c.w] }

func (c *channel) like(o *channel) bool {
	return c.w == o.w && c.h == o.h && c.hs == o.hs && c.vs == o.vs
}

// The predictors of modular coding.
const (
	predZero = iota
	predW
	predN
	predAvgWN
	predSelect
	predGradient
	predWeighted
	predNE
	predNW
	predWW
	predAvgWNW
	predAvgNNW
	predAvgNNE
	predAvgAll
	numPredictors
)

// A treeNode compares a property and goes on to child when it is greater
// than val, or else to child+1. In a leaf the property is negative.
type treeNode struct {
	prop, val int32
	child     uint32
}

type leaf struct {
	offset  int32
	mul     uint32
	pred    uint8
	cluster uint8
}

const (
	propWeighted  = 15
	propGradient  = 9
	firstRefProp  = 16
	propsPerRef   = 4
	maxTreeDepth  = 2048
	maxPropertyID = 255
)

type tree struct {
	nodes  []treeNode
	leaves []leaf
	code   *entropyCode
}

func readTree(r *bitReader, limit int) *tree {
	c := readCode(r, 6, true)
	s := newSymbols(c, r, 0)
	t := &tree{}
	for left := 1; left > 0; left-- {
		if len(t.nodes) > limit {
			fail("tree too large")
		}
		r.check()
		if p := s.read(r, 1); p > 0 {
			if p-1 > maxPropertyID {
				fail("bad tree")
			}
			v := s.readSigned(r, 0)
			t.nodes = append(t.nodes, treeNode{int32(p - 1), v, uint32(len(t.nodes) + left)})
			left += 2
			continue
		}
		l := leaf{pred: uint8(min(s.read(r, 2), 255))}
		l.offset = s.readSigned(r, 3)
		shift := s.read(r, 4)
		if l.pred >= numPredictors || shift >= 31 {
			fail("bad tree")
		}
		mul := (uint64(s.read(r, 5)) + 1) << shift
		if mul>>32 != 0 {
			fail("bad tree")
		}
		l.mul = uint32(mul)
		t.nodes = append(t.nodes, treeNode{-1, 0, uint32(len(t.leaves))})
		t.leaves = append(t.leaves, l)
	}
	s.finish(r)
	var lo, hi [maxPropertyID + 1]int32
	for i := range lo {
		lo[i], hi[i] = -1<<31, 1<<31-1
	}
	t.verify(0, 0, &lo, &hi)
	t.code = readCode(r, len(t.leaves), true)
	for i := range t.leaves {
		t.leaves[i].cluster = t.code.clusters[i]
	}
	return t
}

// verify makes sure that both sides of each decision can be reached.
func (t *tree) verify(at uint32, depth int, lo, hi *[maxPropertyID + 1]int32) {
	n := t.nodes[at]
	if n.prop < 0 {
		return
	}
	l, h := lo[n.prop], hi[n.prop]
	if depth > maxTreeDepth || l > n.val || h <= n.val {
		fail("bad tree")
	}
	lo[n.prop] = n.val + 1
	t.verify(n.child, depth+1, lo, hi)
	lo[n.prop] = l
	hi[n.prop] = n.val
	t.verify(n.child+1, depth+1, lo, hi)
	hi[n.prop] = h
}

// prune copies the part of the tree that channel c of the stream can reach.
func (t *tree) prune(c, stream int, out []treeNode) []treeNode {
	known := func(at uint32) uint32 {
		for {
			n := &t.nodes[at]
			v := int32(c)
			switch n.prop {
			case 0:
			case 1:
				v = int32(stream)
			default:
				return at
			}
			if at = n.child; v <= n.val {
				at++
			}
		}
	}
	out = append(out[:0], t.nodes[known(0)])
	for i := 0; i < len(out); i++ {
		if n := out[i]; n.prop >= 0 {
			a, b := known(n.child), known(n.child+1)
			out[i].child = uint32(len(out))
			out = append(out, t.nodes[a], t.nodes[b])
		}
	}
	return out
}

type weightedHeader struct {
	p1, p2 int64
	p3     [5]int64
	w      [4]uint32
}

func (h *weightedHeader) read(r *bitReader) {
	*h = weightedHeader{16, 10, [5]int64{7, 7, 7, 0, 0}, [4]uint32{13, 12, 12, 12}}
	if r.flag() {
		return
	}
	h.p1, h.p2 = int64(r.bits(5)), int64(r.bits(5))
	for i := range h.p3 {
		h.p3[i] = int64(r.bits(5))
	}
	for i := range h.w {
		h.w[i] = r.bits(4)
	}
}

const (
	transformRCT = iota
	transformPalette
	transformSqueeze
)

type squeeze struct {
	horizontal, inPlace bool
	begin, n            int
}

type transform struct {
	id, begin, kind, n   int
	colors, deltas, pred int
	steps                []squeeze
}

func (t *transform) read(r *bitReader) {
	begin := func() int { return int(r.u32(wide(3), from(6, 8), from(10, 72), from(13, 1096))) }
	t.id = int(r.bits(2))
	switch t.id {
	case transformRCT:
		t.begin, t.n = begin(), 3
		if t.kind = int(r.u32(val(6), wide(2), from(4, 2), from(6, 10))); t.kind >= 42 {
			fail("bad color transform")
		}
	case transformPalette:
		t.begin = begin()
		t.n = int(r.u32(val(1), val(3), val(4), from(13, 1)))
		t.colors = int(r.u32(wide(8), from(10, 256), from(12, 1280), from(16, 5376)))
		t.deltas = int(r.u32(val(0), from(8, 1), from(10, 257), from(16, 1281)))
		if t.pred = int(r.bits(4)); t.pred >= numPredictors {
			fail("bad palette")
		}
	case transformSqueeze:
		n := int(r.u32(val(0), from(4, 1), from(6, 9), from(8, 41)))
		for range n {
			s := squeeze{horizontal: r.flag(), inPlace: r.flag()}
			s.begin = begin()
			s.n = int(r.u32(val(1), val(2), val(3), from(4, 4)))
			t.steps = append(t.steps, s)
		}
	default:
		fail("bad transform")
	}
}

type modularHeader struct {
	global     bool
	weighted   weightedHeader
	transforms []transform
}

func (h *modularHeader) read(r *bitReader) {
	h.global = r.flag()
	h.weighted.read(r)
	h.transforms = make([]transform, r.u32(val(0), val(1), from(4, 2), from(8, 18)))
	for i := range h.transforms {
		r.check()
		h.transforms[i].read(r)
	}
	r.check()
}

// A modular image is a list of channels, the first meta of which describe
// how to undo transforms.
type modular struct {
	channels []*channel
	meta     int
	depth    int
	workers  int
}

func (m *modular) same(begin, n int) {
	if begin+n > len(m.channels) || n == 0 {
		fail("transform of missing channels")
	}
	for _, c := range m.channels[begin:][:n] {
		if !c.like(m.channels[begin]) {
			fail("transform of unequal channels")
		}
	}
}

// prepare changes the channel list to what the transforms leave behind.
// Channels whose size changes lose their pixels until allocate.
func (m *modular) prepare(ts []transform) {
	for i := range ts {
		t := &ts[i]
		switch t.id {
		case transformRCT:
			m.same(t.begin, 3)
			if t.begin < m.meta && t.begin+3 > m.meta {
				fail("bad color transform")
			}
		case transformPalette:
			m.same(t.begin, t.n)
			if t.begin >= m.meta {
				m.meta++
			} else {
				if t.begin+t.n > m.meta {
					fail("bad palette")
				}
				m.meta += 2 - t.n
			}
			w := t.colors + t.deltas
			list := append([]*channel{{w: w, h: t.n, hs: -1, vs: -1, stride: w}}, m.channels[:t.begin+1]...)
			m.channels = append(list, m.channels[t.begin+t.n:]...)
		case transformSqueeze:
			if len(t.steps) == 0 {
				t.steps = m.defaultSqueeze()
			}
			for _, s := range t.steps {
				m.prepareSqueeze(s)
			}
		}
	}
}

func (m *modular) defaultSqueeze() (out []squeeze) {
	n := len(m.channels) - m.meta
	if n == 0 {
		return nil
	}
	const small = 8
	c := m.channels[m.meta]
	w, h := c.w, c.h
	if n > 2 && m.channels[m.meta+1].w == w && m.channels[m.meta+1].h == h {
		out = append(out, squeeze{true, false, m.meta + 1, 2}, squeeze{false, false, m.meta + 1, 2})
	}
	if w <= h && h > small {
		out = append(out, squeeze{false, true, m.meta, n})
		h = (h + 1) / 2
	}
	for w > small || h > small {
		if w > small {
			out = append(out, squeeze{true, true, m.meta, n})
			w = (w + 1) / 2
		}
		if h > small {
			out = append(out, squeeze{false, true, m.meta, n})
			h = (h + 1) / 2
		}
	}
	return out
}

const maxChannels = 1 << 16

func (m *modular) prepareSqueeze(s squeeze) {
	end := s.begin + s.n
	if end > len(m.channels) || len(m.channels)+s.n > maxChannels {
		fail("squeeze of missing channels")
	}
	if s.begin < m.meta {
		if end > m.meta || !s.inPlace {
			fail("bad squeeze")
		}
		m.meta += s.n
	}
	rest := make([]*channel, s.n)
	for i := range rest {
		c := *m.channels[s.begin+i]
		if c.hs > 30 || c.vs > 30 || c.w == 0 || c.h == 0 {
			fail("bad squeeze")
		}
		r := c
		if s.horizontal {
			c.w, r.w = (c.w+1)/2, c.w/2
			c.hs++
			r.hs++
		} else {
			c.h, r.h = (c.h+1)/2, c.h/2
			c.vs++
			r.vs++
		}
		c.pix, r.pix, c.stride, r.stride = nil, nil, c.w, r.w
		m.channels[s.begin+i], rest[i] = &c, &r
	}
	at := len(m.channels)
	if s.inPlace {
		at = end
	}
	list := append([]*channel{}, m.channels[:at]...)
	m.channels = append(append(list, rest...), m.channels[at:]...)
}

func (m *modular) allocate() {
	for _, c := range m.channels {
		if c.pix == nil {
			c.pix = mem.Int32.Zeroed(c.w * c.h)
		}
	}
}

// decode reads the channels of a stream of its own and undoes its transforms.
func (m *modular) decode(r *bitReader, global *tree, stream int, w *modularScratch) {
	var h modularHeader
	h.read(r)
	m.prepare(h.transforms)
	m.allocate()
	m.decodeChannels(r, &h, global, stream, len(m.channels), w)
	m.undo(&h)
}

type modularScratch struct {
	symbols symbols
	nodes   []treeNode
	rows    []int32
	refs    []int32
	wp      weighted
	lut     [2 * lutHalf]uint8
}

// decodeChannels reads the first n channels.
func (m *modular) decodeChannels(r *bitReader, h *modularHeader, global *tree, stream, n int, w *modularScratch) {
	total, width := 0, 0
	for _, c := range m.channels[:n] {
		total += c.w * c.h
		width = max(width, c.w)
	}
	if total == 0 {
		return
	}
	t := global
	if !h.global {
		t = readTree(r, min(1024+total, 1<<20))
	}
	if t == nil {
		fail("missing tree")
	}
	s := &w.symbols
	s.start(t.code, r, width)
	for i, c := range m.channels[:n] {
		if c.w > 0 && c.h > 0 {
			m.decodeChannel(r, s, t, &h.weighted, i, stream, w)
			r.check()
		}
	}
	s.finish(r)
}

// lutHalf bounds the properties that a table covers. Larger ones fall in the
// same leaf as the bound when no decision lies beyond it.
const lutHalf = 512

// clusterTable maps the values of the only property of a tree to clusters.
func clusterTable(nodes []treeNode, leaves []leaf, prop int32, pred uint8, lut *[2 * lutHalf]uint8) bool {
	for _, n := range nodes {
		if n.prop < 0 {
			if l := &leaves[n.child]; l.pred != pred || l.offset != 0 || l.mul != 1 {
				return false
			}
		} else if n.prop != prop || n.val < -lutHalf || n.val >= lutHalf-1 {
			return false
		}
	}
	for i := range lut {
		n := &nodes[0]
		for n.prop >= 0 {
			at := n.child
			if int32(i-lutHalf) <= n.val {
				at++
			}
			n = &nodes[at]
		}
		lut[i] = leaves[n.child].cluster
	}
	return true
}

func gradient(w, n, nw int32) int32 {
	lo, hi := min(w, n), max(w, n)
	if nw < lo {
		return hi
	}
	if nw > hi {
		return lo
	}
	return w + n - nw
}

func abs32(v int32) int32 {
	m := v >> 31
	return (v ^ m) - m
}

func (m *modular) decodeChannel(r *bitReader, s *symbols, t *tree, h *weightedHeader, ci, stream int, sc *modularScratch) {
	c := m.channels[ci]
	sc.nodes = t.prune(ci, stream, sc.nodes)
	nodes := sc.nodes
	if nodes[0].prop < 0 && !t.code.lz77 {
		if l := &t.leaves[nodes[0].child]; m.constant(c, t.code, l) {
			return
		}
	}
	if need := 2 * (c.w + 2); cap(sc.rows) < need {
		sc.rows = make([]int32, need)
	}
	if clusterTable(nodes, t.leaves, propGradient, predGradient, &sc.lut) {
		c.decodeGradient(r, s, sc)
		return
	}
	if clusterTable(nodes, t.leaves, propWeighted, predWeighted, &sc.lut) {
		c.decodeWeighted(r, s, h, sc)
		return
	}
	top, useWP := int32(0), false
	for _, n := range nodes {
		top = max(top, n.prop)
		if n.prop == propWeighted || n.prop < 0 && t.leaves[n.child].pred == predWeighted {
			useWP = true
		}
	}
	nrefs := 0
	if top >= firstRefProp {
		nrefs = int(top-firstRefProp)/propsPerRef + 1
		if need := nrefs * propsPerRef * c.w; cap(sc.refs) < need {
			sc.refs = make([]int32, need)
		}
	}
	if useWP {
		sc.wp.start(h, c.w)
	}
	wp := &sc.wp
	up := sc.rows[:c.w+2]
	var props [maxPropertyID + 1]int32
	uu := up[:c.w]
	for y := range c.h {
		row := c.row(y)
		first := y == 0
		if !first {
			p := c.row(y - 1)
			copy(up, p)
			up[c.w], up[c.w+1] = p[c.w-1], p[c.w-1]
			if uu = p; y > 1 {
				uu = c.row(y - 2)
			}
		} else {
			clear(up)
		}
		if nrefs > 0 {
			m.references(ci, y, nrefs, sc.refs)
		}
		props[2] = int32(y)
		n, ne := up[0], up[1]
		west, ww, nw := n, n, n
		grad := int32(0)
		for x := range row {
			nee, nn := up[x+2], uu[x]
			if first {
				n, ne, nw, nee, nn = west, west, west, west, west
			}
			props[3] = int32(x)
			props[4], props[5] = abs32(n), abs32(west)
			props[6], props[7] = n, west
			props[8] = west - grad
			grad = west + n - nw
			props[9] = grad
			props[10], props[11] = west-nw, nw-n
			props[12], props[13] = n-ne, n-nn
			props[14] = west - ww
			weightedPred := int64(0)
			if useWP {
				weightedPred, props[propWeighted] = wp.predict(x, n, west, ne, nw, nn)
			}
			if nrefs > 0 {
				copy(props[firstRefProp:], sc.refs[x*nrefs*propsPerRef:][:nrefs*propsPerRef])
			}
			d := &nodes[0]
			for d.prop >= 0 {
				at := d.child
				if props[uint8(d.prop)] <= d.val {
					at++
				}
				d = &nodes[at]
			}
			l := &t.leaves[d.child]
			var p int64
			switch l.pred {
			case predZero:
			case predGradient:
				p = int64(wideGradient(west, n, nw))
			case predWeighted:
				p = weightedPred
			default:
				p = predict(l.pred, west, n, nw, ne, nn, ww, nee)
			}
			v := int32(p + int64(l.offset) + int64(l.mul)*int64(signed(s.readCluster(r, l.cluster))))
			if useWP {
				wp.update(x, v)
			}
			row[x] = v
			nw, n, ne = n, ne, nee
			if ww = west; x == 0 {
				ww = v
			}
			west = v
		}
		if first {
			r.check()
		}
	}
}

// constant fills a channel whose residuals need no bits.
func (m *modular) constant(c *channel, code *entropyCode, l *leaf) bool {
	if l.pred != predZero || code.usePrefix && code.prefix[l.cluster][0].bits != 0 {
		return false
	}
	var v uint32
	if code.usePrefix {
		v = uint32(code.prefix[l.cluster][0].value)
	} else {
		e := code.ans[int(l.cluster)<<code.logAlpha:][:1<<code.logAlpha]
		if uint8(e[0]) != 0 || e[0]>>32&0xffff != 0 {
			return false
		}
		v = uint32(e[0] >> 8 & 255)
		if uint16(e[v]>>16) != probOne {
			return false
		}
	}
	if v >= code.configs[l.cluster].split {
		return false
	}
	x := int32(int64(l.offset) + int64(l.mul)*int64(signed(v)))
	for y := range c.h {
		row := c.row(y)
		for i := range row {
			row[i] = x
		}
	}
	return true
}

func wideGradient(w, n, nw int32) int64 {
	lo, hi := int64(min(w, n)), int64(max(w, n))
	return min(max(int64(w)+int64(n)-int64(nw), lo), hi)
}

func predict(p uint8, west, north, nwest, neast, nn, ww, nee int32) int64 {
	w, n, nw, ne := int64(west), int64(north), int64(nwest), int64(neast)
	switch p {
	case predW:
		return w
	case predN:
		return n
	case predAvgWN:
		return (w + n) / 2
	case predSelect:
		dw, dn := n-nw, w-nw
		if max(dw, -dw) < max(dn, -dn) {
			return w
		}
		return n
	case predGradient:
		return wideGradient(west, north, nwest)
	case predNE:
		return ne
	case predNW:
		return nw
	case predWW:
		return int64(ww)
	case predAvgWNW:
		return (w + nw) / 2
	case predAvgNNW:
		return (n + nw) / 2
	case predAvgNNE:
		return (n + ne) / 2
	case predAvgAll:
		return (6*n - 2*int64(nn) + 7*w + int64(ww) + int64(nee) + 3*ne + 8) / 16
	}
	return 0
}

// references gathers the properties that come from earlier channels.
func (m *modular) references(ci, y, n int, refs []int32) {
	c := m.channels[ci]
	refs = refs[:n*propsPerRef*c.w]
	clear(refs)
	k := 0
	for i := ci - 1; i >= 0 && k < n; i-- {
		o := m.channels[i]
		if !o.like(c) {
			continue
		}
		cur := o.row(y)
		up := cur
		if y > 0 {
			up = o.row(y - 1)
		}
		var west, nw int32
		if y > 0 {
			west, nw = up[0], up[0]
		}
		for x, v := range cur {
			north := west
			if y > 0 {
				north = up[x]
			} else {
				nw = west
			}
			q := (*[propsPerRef]int32)(refs[(x*n+k)*propsPerRef:])
			d := int64(v) - wideGradient(west, north, nw)
			q[0], q[1] = abs32(v), v
			q[2], q[3] = int32(max(d, -d)), int32(d)
			west, nw = v, north
		}
		k++
	}
}

func (c *channel) decodeGradient(r *bitReader, s *symbols, sc *modularScratch) {
	lut := &sc.lut
	for y := range c.h {
		row := c.row(y)
		if y == 0 {
			w := int32(0)
			for x := range row {
				w += signed(s.readCluster(r, lut[clampInt(int(w), -lutHalf, lutHalf-1)+lutHalf]))
				row[x] = w
			}
			r.check()
			continue
		}
		up := c.row(y - 1)[:len(row)]
		w, nw := up[0], up[0]
		if !s.code.lz77 && !s.code.usePrefix {
			c.gradientRow(r, s, lut, row, up)
			continue
		}
		for x := range row {
			n := up[x]
			g := w + n - nw
			w = gradient(w, n, nw) + signed(s.readCluster(r, lut[clampInt(int(g), -lutHalf, lutHalf-1)+lutHalf]))
			nw = n
			row[x] = w
		}
	}
}

// gradientRow is decodeGradient with everything inline.
func (c *channel) gradientRow(r *bitReader, s *symbols, lut *[2 * lutHalf]uint8, row, up []int32) {
	w, nw := up[0], up[0]
	code := s.code
	la := code.logAlpha & 15
	shift := (probBits - la) & 15
	state := s.state
	for x := range row {
		n := up[x]
		g := w + n - nw
		k := lut[(clampInt(int(g), -lutHalf, lutHalf-1)+lutHalf)&(2*lutHalf-1)]
		r.refill()
		i := state & (probOne - 1) >> shift
		e := uint64(code.ans[int(k)<<la+int(i)])
		pos := state & (1<<shift - 1)
		keep := -(uint64(int64(uint64(uint8(e)))-1-int64(pos)) >> 63)
		v := uint32(uint64(i) ^ (uint64(i)^e>>8&255)&keep)
		e ^= e >> 32 & 0xffff0000 & keep
		pos += uint32(e>>32&keep) & 0xffff
		state = (state>>probBits)*uint32(e>>16&0xffff) + pos&0xffff
		if state < 1<<16 {
			state = state<<16 | r.take(16)
		}
		if cfg := &code.configs[k]; v >= cfg.split {
			v = cfg.extend(v, r)
		}
		w = gradient(w, n, nw) + signed(v)
		nw = n
		row[x] = w
	}
	s.state = state
}

func (c *channel) decodeWeighted(r *bitReader, s *symbols, h *weightedHeader, sc *modularScratch) {
	wp, lut := &sc.wp, &sc.lut
	wp.start(h, c.w)
	up := sc.rows[:c.w+1]
	for y := range c.h {
		row := c.row(y)
		if y == 0 {
			w := int32(0)
			for x := range row {
				p, prop := wp.predict(x, w, w, w, w, w)
				w = int32(p) + signed(s.readCluster(r, lut[clampInt(int(prop), -lutHalf, lutHalf-1)+lutHalf]))
				wp.update(x, w)
				row[x] = w
			}
			r.check()
			continue
		}
		p := c.row(y - 1)
		copy(up, p)
		up[c.w] = p[c.w-1]
		uu := p
		if y > 1 {
			uu = c.row(y - 2)
		}
		uu = uu[:len(row)]
		n := up[0]
		w, nw := n, n
		for x := range row {
			ne := up[x+1]
			p, prop := wp.predict(x, n, w, ne, nw, uu[x])
			w = int32(p) + signed(s.readCluster(r, lut[clampInt(int(prop), -lutHalf, lutHalf-1)+lutHalf]))
			wp.update(x, w)
			row[x] = w
			nw, n = n, ne
		}
	}
}

// weighted is the self-correcting predictor. It mixes four predictions by
// how well each did nearby.
type weighted struct {
	header     weightedHeader
	width      int
	cur, prev  [][4]uint32 // errors of the four, plus those of the pixel after
	curE, preE []int32     // error of the mix, from one pixel to the left
	each       [4]int64
	mix        int64
	scaled     [4][64]uint32 // weights divided by 1 to 64
}

var reciprocal = func() (t [64]uint32) {
	for i := range t {
		t[i] = uint32((1 << 24) / (i + 1))
	}
	return
}()

func (s *weighted) start(h *weightedHeader, w int) {
	s.header, s.width = *h, w
	for i := range s.scaled {
		for k, v := range reciprocal {
			s.scaled[i][k] = h.w[i] * v
		}
	}
	if cap(s.cur) < w+1 {
		s.cur, s.prev = make([][4]uint32, w+1), make([][4]uint32, w+1)
		s.curE, s.preE = make([]int32, w+1), make([]int32, w+1)
	}
	s.cur, s.prev, s.curE, s.preE = s.cur[:w+1], s.prev[:w+1], s.curE[:w+1], s.preE[:w+1]
	clear(s.cur)
	clear(s.prev)
	clear(s.curE)
	clear(s.preE)
}

func errorWeight(e uint32, scaled *[64]uint32) uint32 {
	shift := uint(bits.Len32((e+1)>>6)) & 31
	return 4 + scaled[e>>shift&63]>>shift
}

// predict gives the prediction for column x and the property for contexts.
// Columns must come in order.
func (s *weighted) predict(x int, north, west, neast, nwest, nnorth int32) (int64, int32) {
	if x == 0 {
		s.cur, s.prev = s.prev, s.cur
		s.curE, s.preE = s.preE, s.curE
		s.curE[0] = 0
	}
	east, left := min(x+1, s.width-1), max(x-1, 0)
	en, ee, ew := &s.prev[x], &s.prev[east], &s.prev[left]
	w0 := errorWeight(en[0]+ee[0]+ew[0], &s.scaled[0])
	w1 := errorWeight(en[1]+ee[1]+ew[1], &s.scaled[1])
	w2 := errorWeight(en[2]+ee[2]+ew[2], &s.scaled[2])
	w3 := errorWeight(en[3]+ee[3]+ew[3], &s.scaled[3])

	tw := int64(s.curE[x])
	tn, tnw, tne := int64(s.preE[x+1]), int64(s.preE[left+1]), int64(s.preE[east+1])
	// The one furthest from zero, the first of equals. These become
	// conditional moves, as branches would be hard to predict.
	prop, top := tw, max(tw, -tw)
	a := max(tn, -tn)
	if a > top {
		prop = tn
	}
	top = max(top, a)
	a = max(tnw, -tnw)
	if a > top {
		prop = tnw
	}
	top = max(top, a)
	a = max(tne, -tne)
	if a > top {
		prop = tne
	}
	h := &s.header
	n, w, ne := int64(north)<<3, int64(west)<<3, int64(neast)<<3
	nw, nn := int64(nwest)<<3, int64(nnorth)<<3
	p0 := w + ne - n
	p1 := n - (tn+tw+tne)*h.p1>>5
	p2 := w - (tn+tw+tnw)*h.p2>>5
	p3 := n - (tnw*h.p3[0]+tn*h.p3[1]+tne*h.p3[2]+(nn-n)*h.p3[3]+(nw-w)*h.p3[4])>>5
	s.each = [4]int64{p0, p1, p2, p3}

	shift := uint(bits.Len64(uint64(w0)+uint64(w1)+uint64(w2)+uint64(w3))-5) & 63
	w0, w1, w2, w3 = w0>>shift, w1>>shift, w2>>shift, w3>>shift
	sum := w0 + w1 + w2 + w3
	mix := int64(sum>>1) - 1 + p0*int64(w0) + p1*int64(w1) + p2*int64(w2) + p3*int64(w3)
	mix = mix * int64(reciprocal[(sum-1)&63]) >> 24
	within := max(min(w, ne, n), min(max(w, ne, n), mix))
	if (tn^tw)|(tn^tnw) <= 0 {
		mix = within
	}
	s.mix = mix
	return (mix + 3) >> 3, int32(prop)
}

func (s *weighted) update(x int, v int32) {
	p := int64(v) << 3
	s.curE[x+1] = int32(s.mix - p)
	c, n := &s.cur[x], &s.prev[x+1]
	d0, d1, d2, d3 := s.each[0]-p, s.each[1]-p, s.each[2]-p, s.each[3]-p
	k0, k1 := uint32((max(d0, -d0)+3)>>3), uint32((max(d1, -d1)+3)>>3)
	k2, k3 := uint32((max(d2, -d2)+3)>>3), uint32((max(d3, -d3)+3)>>3)
	c[0], c[1], c[2], c[3] = k0, k1, k2, k3
	n[0] += k0
	n[1] += k1
	n[2] += k2
	n[3] += k3
}

// undo reverses the transforms.
func (m *modular) undo(h *modularHeader) {
	for i := len(h.transforms) - 1; i >= 0; i-- {
		switch t := &h.transforms[i]; t.id {
		case transformRCT:
			m.undoRCT(t)
		case transformPalette:
			m.undoPalette(t, &h.weighted)
		case transformSqueeze:
			for k := len(t.steps) - 1; k >= 0; k-- {
				m.undoSqueeze(t.steps[k])
			}
		}
	}
}

func (m *modular) undoRCT(t *transform) {
	m.same(t.begin, 3)
	c := m.channels[t.begin:][:3]
	in := [3]*channel(c)
	kind := t.kind % 7
	if kind != 0 {
		par.Rows(in[0].h, 1+(1<<16)/(in[0].w+1), m.workers, func(lo, hi int) {
			for y := lo; y < hi; y++ {
				undoRCTRow(kind, in[0].row(y), in[1].row(y), in[2].row(y))
			}
		})
	}
	p := t.kind / 7
	c[p%3], c[(p+1+p/3)%3], c[(p+2-p/3)%3] = in[0], in[1], in[2]
}

func undoRCTRowScalar(kind int, a, b, c []int32) {
	b, c = b[:len(a)], c[:len(a)]
	if kind == 6 {
		for x, y := range a {
			co, cg := b[x], c[x]
			t := y - cg>>1
			g := cg + t
			v := t - co>>1
			a[x], b[x], c[x] = v+co, g, v
		}
		return
	}
	for x, u := range a {
		v, w := b[x], c[x]
		if kind&1 != 0 {
			w += u
		}
		switch kind >> 1 {
		case 1:
			v += u
		case 2:
			v += (u + w) >> 1
		}
		b[x], c[x] = v, w
	}
}

const (
	smallCube = 4 * 4 * 4
	largeCube = 5
)

// paletteColor is component c of a color that is not in the palette.
func paletteColor(i, colors, c, depth int) int32 {
	if c >= 3 {
		return 0
	}
	if i < 0 {
		i = -(i + 1) % (1 + 2*(len(deltaPalette)-1))
		v := deltaPalette[(i+1)>>1][c]
		if i&1 == 0 {
			v = -v
		}
		return v << max(depth-8, 0)
	}
	scale := func(v int) int32 { return int32(v * (1<<depth - 1) >> 2) }
	if i -= colors; i < smallCube {
		return scale(i>>(2*c)%4) + 1<<max(0, depth-3)
	}
	i -= smallCube
	for range c {
		i /= largeCube
	}
	return scale(i % largeCube)
}

func (m *modular) undoPalette(t *transform, h *weightedHeader) {
	pal, index := m.channels[0], m.channels[t.begin+1]
	n, w := pal.h, index.w
	out := make([]*channel, n)
	out[0] = index
	for i := 1; i < n; i++ {
		out[i] = newChannel(w, index.h, index.hs, index.vs)
	}
	if t.begin >= m.meta-1 {
		m.meta--
	} else {
		m.meta -= 2 - n
	}
	list := append(append([]*channel{}, m.channels[1:t.begin+1]...), out...)
	m.channels = append(list, m.channels[t.begin+2:]...)
	if w == 0 || index.h == 0 {
		return
	}
	depth := min(m.depth, 24)
	color := func(c int, i int32) int32 {
		if i >= 0 && int(i) < pal.w {
			return pal.pix[c*pal.stride+int(i)]
		}
		return paletteColor(int(i), pal.w, c, depth)
	}
	if t.deltas == 0 && t.pred == predZero {
		par.Rows(index.h, 1+(1<<16)/(w+1), m.workers, func(lo, hi int) {
			for y := lo; y < hi; y++ {
				in := index.row(y)
				for c := n - 1; c >= 0; c-- {
					row, colors := out[c].row(y)[:len(in)], pal.row(c)
					if n == 1 {
						for x, i := range in {
							i = max(min(i, int32(pal.w)-1), 0)
							if len(colors) > 0 {
								row[x] = colors[i]
							}
						}
						continue
					}
					for x, i := range in {
						if uint(i) < uint(len(colors)) {
							row[x] = colors[i]
						} else {
							row[x] = color(c, i)
						}
					}
				}
			}
		})
		return
	}
	at := make([]int32, 0, w*index.h)
	for y := range index.h {
		at = append(at, index.row(y)...)
	}
	par.Each(n, m.workers, func(c int) {
		var wp weighted
		if t.pred == predWeighted {
			wp.start(h, w)
		}
		o := out[c]
		up := make([]int32, w+2)
		for y := range index.h {
			row, in := o.row(y), at[y*w:][:w]
			uu := up
			if y > 0 {
				p := o.row(y - 1)
				copy(up, p)
				up[w], up[w+1] = p[w-1], p[w-1]
				if uu = p; y > 1 {
					uu = o.row(y - 2)
				}
			}
			west := up[0]
			ww, nw := west, west
			for x, i := range in {
				n, ne, nee, nn := up[x], up[x+1], up[x+2], uu[x]
				if y == 0 {
					n, ne, nee, nn, nw = west, west, west, west, west
				}
				v := color(c, i)
				var p int64
				if t.pred == predWeighted {
					p, _ = wp.predict(x, n, west, ne, nw, nn)
				}
				if int(i) < t.deltas {
					if t.pred != predWeighted {
						p = predict(uint8(t.pred), west, n, nw, ne, nn, ww, nee)
					}
					v = int32(int64(v) + p)
				}
				if t.pred == predWeighted {
					wp.update(x, v)
				}
				row[x] = v
				if ww = west; x == 0 {
					ww = v
				}
				nw, west = n, v
			}
		}
	})
}

// tendency guesses the difference of two pixels from their mean a, the pixel
// before and the mean after.
func tendency(b, a, n int32) int32 {
	d := int32(0)
	if b >= a && a >= n {
		d = (4*b - 3*n - a + 6) / 12
		if d-d&1 > 2*(b-a) {
			d = 2*(b-a) + 1
		}
		if d+d&1 > 2*(a-n) {
			d = 2 * (a - n)
		}
	} else if b <= a && a <= n {
		d = (4*b - 3*n - a - 6) / 12
		if d+d&1 < 2*(b-a) {
			d = 2*(b-a) - 1
		}
		if d-d&1 < 2*(a-n) {
			d = 2 * (a - n)
		}
	}
	return d
}

func (m *modular) undoSqueeze(s squeeze) {
	end := s.begin + s.n
	at := len(m.channels) - s.n
	if s.inPlace {
		at = end
	}
	if s.begin < m.meta {
		m.meta -= s.n
	}
	for i := range s.n {
		c, rest := m.channels[s.begin+i], m.channels[at+i]
		if s.horizontal {
			m.channels[s.begin+i] = m.joinColumns(c, rest)
		} else {
			m.channels[s.begin+i] = m.joinRows(c, rest)
		}
		c.release()
		rest.release()
	}
	m.channels = append(m.channels[:at], m.channels[at+s.n:]...)
}

func (m *modular) joinColumns(c, rest *channel) *channel {
	out := newChannel(c.w+rest.w, c.h, c.hs-1, c.vs)
	par.Rows(c.h, 1+(1<<14)/(c.w+1), m.workers, func(lo, hi int) {
		for y := lo; y < hi; y++ {
			avg, res, o := c.row(y), rest.row(y), out.row(y)
			left := avg[0]
			for x, d := range res {
				a := avg[x]
				next := a
				if x+1 < len(avg) {
					next = avg[x+1]
				}
				d += tendency(left, a, next)
				v := a + d/2
				left = v - d
				o[2*x], o[2*x+1] = v, left
			}
			if len(avg) > len(res) {
				o[len(o)-1] = avg[len(avg)-1]
			}
		}
	})
	return out
}

func (m *modular) joinRows(c, rest *channel) *channel {
	out := newChannel(c.w, c.h+rest.h, c.hs, c.vs-1)
	par.Rows(c.w, 64, m.workers, func(lo, hi int) {
		for y := range rest.h {
			avg, res := c.row(y)[lo:hi], rest.row(y)[lo:hi]
			next, up := avg, avg
			if y+1 < c.h {
				next = c.row(y + 1)[lo:hi]
			}
			if y > 0 {
				up = out.row(2*y - 1)[lo:hi]
			}
			joinRow(out.row(2 * y)[lo:hi], out.row(2*y + 1)[lo:hi], avg, res, up, next)
		}
		if c.h > rest.h {
			copy(out.row(out.h - 1)[lo:hi], c.row(c.h - 1)[lo:hi])
		}
	})
	return out
}

func joinRowScalar(a, b, avg, res, up, next []int32) {
	n := len(a)
	b, avg, res, up, next = b[:n], avg[:n], res[:n], up[:n], next[:n]
	for x := range a {
		m := avg[x]
		d := res[x] + tendency(up[x], m, next[x])
		v := m + d/2
		a[x], b[x] = v, v-d
	}
}
