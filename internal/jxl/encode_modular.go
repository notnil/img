package jxl

import (
	"cmp"
	"slices"
	"sync"

	"github.com/notnil/img/internal/par"
)

// write describes the tree in the order that readTree has, and gives leaves
// their numbers.
func (t *tree) write(w *bitWriter) {
	var ts []token
	put := func(context int, v uint32) { ts = append(ts, newToken(context, v)) }
	var leaves []leaf
	queue := []uint32{0}
	for len(queue) > 0 {
		n := &t.nodes[queue[0]]
		queue = queue[1:]
		if n.prop >= 0 {
			put(1, uint32(n.prop+1))
			put(0, unsigned(n.val))
			queue = append(queue, n.child, n.child+1)
			continue
		}
		l := t.leaves[n.child]
		put(1, 0)
		put(2, uint32(l.pred))
		put(3, 0)
		put(4, 0)
		put(5, 0)
		n.child = uint32(len(leaves))
		leaves = append(leaves, l)
	}
	t.leaves = leaves
	writeTokens(w, ts, 6)
}

// write tells the transforms of a stream that uses the global tree.
func (h *modularHeader) write(w *bitWriter) {
	w.flag(true) // the global tree
	w.flag(true) // default predictor
	w.u32(uint32(len(h.transforms)), val(0), val(1), from(4, 2), from(8, 18))
	for _, t := range h.transforms {
		w.bits(uint64(t.id), 2)
		w.u32(uint32(t.begin), wide(3), from(6, 8), from(10, 72), from(13, 1096))
		if t.id == transformRCT {
			w.u32(uint32(t.kind), val(6), wide(2), from(4, 2), from(6, 10))
			continue
		}
		w.u32(uint32(t.n), val(1), val(3), val(4), from(13, 1))
		w.u32(uint32(t.colors), wide(8), from(10, 256), from(12, 1280), from(16, 5376))
		w.u32(uint32(t.deltas), val(0), from(8, 1), from(10, 257), from(16, 1281))
		w.bits(uint64(t.pred), 4)
	}
}

var defaultWeights = weightedHeader{16, 10, [5]int64{7, 7, 7, 0, 0}, [4]uint32{13, 12, 12, 12}}

// neighbours has the properties of a row of pixels, by number, and what
// predictors say.
type neighbours struct {
	props   [firstRefProp + propsPerRef][]int32
	preds   [numPredictors][]int32
	space   []int32
	up, uu  []int32
	wp      weighted
	nodes   []treeNode
	lut     [2 * lutHalf]uint32
	refs    []int32
	samples []int32
}

var neighbourPool = sync.Pool{New: func() any { return new(neighbours) }}

func (n *neighbours) start(w int) {
	const rows = firstRefProp + propsPerRef + numPredictors
	if cap(n.space) < w*rows {
		n.space = make([]int32, w*rows)
		n.up, n.uu = make([]int32, w+2), make([]int32, w+2)
	}
	s := n.space
	for i := range n.props {
		n.props[i], s = s[:w:w], s[w:]
	}
	for i := range n.preds {
		n.preds[i], s = s[:w:w], s[w:]
	}
	n.up, n.uu = n.up[:w+2], n.uu[:w+2]
}

// row fills in what the tree needs for row y of channel c, which has to be
// done from the top when the weighted predictor is among that.
func (n *neighbours) row(c *channel, y int, props, preds uint32) {
	cur, up, uu := c.row(y), n.up, n.uu
	w := c.w
	switch {
	case y == 0:
		// What lies above is the pixel to the left.
		up[0] = 0
		copy(up[1:], cur)
	default:
		copy(up, c.row(y-1))
		up[w], up[w+1] = up[w-1], up[w-1]
		if y > 1 {
			copy(uu, c.row(y-2))
		} else {
			copy(uu, up)
		}
	}
	has := func(set uint32, k int) bool { return set>>k&1 != 0 }
	useWP := has(props, propWeighted) || has(preds, predWeighted)
	if useWP && y == 0 {
		n.wp.start(&defaultWeights, w)
	}
	var row [firstRefProp][]int32
	for i := range row {
		row[i] = n.props[i][:w]
	}
	var out [numPredictors][]int32
	for i := range out {
		out[i] = n.preds[i][:w]
	}
	west := up[0]
	ww, nw := west, west
	grad := int32(0)
	basic := props&^(1<<propGradient|1<<propWeighted) != 0
	more := preds&^(1<<predGradient|1<<predWeighted) != 0
	for x, v := range cur {
		var north, ne, nee, nn int32
		if y == 0 {
			north, ne, nee, nn = west, west, west, west
			nw = west
		} else {
			north, ne, nee, nn = up[x], up[x+1], up[x+2], uu[x]
		}
		g := west + north - nw
		if basic {
			row[2][x], row[3][x] = int32(y), int32(x)
			row[4][x], row[5][x] = abs32(north), abs32(west)
			row[6][x], row[7][x] = north, west
			row[8][x] = west - grad
			row[10][x], row[11][x] = west-nw, nw-north
			row[12][x], row[13][x] = north-ne, north-nn
			row[14][x] = west - ww
		}
		row[propGradient][x] = g
		grad = g
		out[predGradient][x] = min(max(g, min(west, north)), max(west, north))
		if useWP {
			var p int64
			p, row[propWeighted][x] = n.wp.predict(x, north, west, ne, nw, nn)
			out[predWeighted][x] = int32(p)
			n.wp.update(x, v)
		}
		if more {
			for s := preds &^ (1<<predGradient | 1<<predWeighted); s != 0; s &= s - 1 {
				k := uint8(trailing(s))
				out[k][x] = int32(predict(k, west, north, nw, ne, nn, ww, nee))
			}
		}
		nw = north
		if ww = west; x == 0 {
			ww = v
		}
		west = v
	}
}

// usage lists the properties and predictors that nodes look at.
func (t *tree) usage(nodes []treeNode) (props, preds uint32) {
	for _, n := range nodes {
		if n.prop >= 0 {
			props |= 1 << n.prop
		} else {
			preds |= 1 << t.leaves[n.child].pred
		}
	}
	return props, preds
}

// flatten turns a tree over one property into a table, as clusterTable does.
func (n *neighbours) flatten(leaves []leaf) (prop int32, pred uint8, ok bool) {
	prop = -1
	for i, d := range n.nodes {
		if d.prop < 0 {
			p := leaves[d.child].pred
			if i > 0 && prop < 0 || pred != 0 && p != pred {
				return
			}
			pred = p
			continue
		}
		if prop >= 0 && d.prop != prop || d.val < -lutHalf || d.val >= lutHalf-1 {
			return
		}
		prop = d.prop
	}
	if pred == 0 {
		return
	}
	for i := range n.lut {
		d := &n.nodes[0]
		for d.prop >= 0 {
			at := d.child
			if int32(i-lutHalf) <= d.val {
				at++
			}
			d = &n.nodes[at]
		}
		n.lut[i] = d.child
	}
	if prop < 0 {
		prop = propGradient // a single leaf, so any will do
	}
	return prop, pred, true
}

// tokens appends the residuals of the channels of one stream.
func (n *neighbours) tokens(out []token, t *tree, channels []*channel, stream int) []token {
	for ci, c := range channels {
		if c.w == 0 || c.h == 0 {
			continue
		}
		n.nodes = t.prune(ci, stream, n.nodes)
		props, preds := t.usage(n.nodes)
		prop, pred, flat := n.flatten(t.leaves)
		n.start(c.w)
		if props>>firstRefProp != 0 {
			n.refs = slices.Grow(n.refs[:0], c.w*propsPerRef)
		}
		m := modular{channels: channels}
		for y := range c.h {
			n.row(c, y, props, preds)
			row := c.row(y)
			if flat {
				ps, q := n.props[prop][:len(row)], n.preds[pred][:len(row)]
				for x, v := range row {
					k := n.lut[(clampInt(int(ps[x]), -lutHalf, lutHalf-1)+lutHalf)&(2*lutHalf-1)]
					out = append(out, token(uint64(k)<<32|uint64(unsigned(v-q[x]))))
				}
				continue
			}
			if props>>firstRefProp != 0 {
				n.references(&m, ci, y)
			}
			for x, v := range row {
				d := &n.nodes[0]
				for d.prop >= 0 {
					at := d.child
					if n.props[d.prop][x] <= d.val {
						at++
					}
					d = &n.nodes[at]
				}
				p := n.preds[t.leaves[d.child].pred][x]
				out = append(out, token(uint64(d.child)<<32|uint64(unsigned(v-p))))
			}
		}
	}
	return out
}

func (n *neighbours) references(m *modular, ci, y int) {
	w := m.channels[ci].w
	r := n.refs[:w*propsPerRef]
	m.references(ci, y, 1, r)
	for x := range w {
		for k := range propsPerRef {
			n.props[firstRefProp+k][x] = r[x*propsPerRef+k]
		}
	}
}

// doRCT undoes undoRCTRowScalar.
func doRCT(kind int, a, b, c []int32) {
	b, c = b[:len(a)], c[:len(a)]
	if kind == 6 {
		for x, r := range a {
			co := r - c[x]
			t := c[x] + co>>1
			cg := b[x] - t
			a[x], b[x], c[x] = t+cg>>1, co, cg
		}
		return
	}
	for x, u := range a {
		v, w := b[x], c[x]
		switch kind >> 1 {
		case 1:
			v -= u
		case 2:
			v -= (u + w) >> 1
		}
		if kind&1 != 0 {
			w -= u
		}
		b[x], c[x] = v, w
	}
}

func rctOrder(kind int) (a, b, c int) {
	p := kind / 7
	return p % 3, (p + 1 + p/3) % 3, (p + 2 - p/3) % 3
}

// The color transforms to choose from: none, YCoCg, and differences to each
// of the components.
var rctKinds = []int{0, 6, 1*7 + 3, 1*7 + 5, 3, 5, 2*7 + 3, 2*7 + 5, 1*7 + 1, 4}

// chooseRCT applies the best color transform to three channels.
func chooseRCT(cs []*channel) int {
	best, bestCost := 0, 0
	w := cs[0].w
	step := max(cs[0].h/24, 2)
	space := make([]int32, 6*w)
	for i, kind := range rctKinds {
		cost := 0
		for y := step / 2; y < cs[0].h; y += step {
			var rows [2][3][]int32
			for k := range rows {
				for c := range 3 {
					rows[k][c] = space[(k*3+c)*w:][:w]
					copy(rows[k][c], cs[c].row(max(y-1+k, 0)))
				}
				a, b, c := rctOrder(kind)
				rows[k] = [3][]int32{rows[k][a], rows[k][b], rows[k][c]}
				doRCT(kind%7, rows[k][0], rows[k][1], rows[k][2])
			}
			for c := range 3 {
				up, row := rows[0][c], rows[1][c]
				for x := 1; x < w; x++ {
					d := abs32(row[x] - gradient(row[x-1], up[x], up[x-1]))
					cost += int(16 * log2(uint32(d)*2+1))
				}
			}
		}
		if i == 0 || cost < bestCost {
			best, bestCost = kind, cost
		}
	}
	a, b, c := rctOrder(best)
	in := [3]*channel{cs[a], cs[b], cs[c]}
	for y := range cs[0].h {
		doRCT(best%7, in[0].row(y), in[1].row(y), in[2].row(y))
	}
	copy(cs, in[:])
	return best
}

const maxPalette = 1024

// palette replaces channels by one of indexes if there are few colors.
func palette(cs []*channel, workers int) (*transform, []*channel) {
	w, h := cs[0].w, cs[0].h
	type key [4]int32
	var colors []key
	index := map[key]int32{}
	limit := min(maxPalette, w*h/8)
	get := func(y, x int) (k key) {
		for i, c := range cs {
			k[i] = c.pix[y*c.stride+x]
		}
		return k
	}
	last := key{-1}
	for y := range h {
		for x := range w {
			k := get(y, x)
			if k == last {
				continue
			}
			last = k
			if _, ok := index[k]; !ok {
				if len(colors) == limit {
					return nil, cs
				}
				index[k] = 0
				colors = append(colors, k)
			}
		}
	}
	weight := func(k key) int32 { return k[0]*2 + k[1]*5 + k[2] + k[3]*8 }
	slices.SortFunc(colors, func(a, b key) int {
		return cmp.Or(cmp.Compare(weight(a), weight(b)), slices.Compare(a[:], b[:]))
	})
	list := newChannel(len(colors), len(cs), -1, -1)
	for i, k := range colors {
		index[k] = int32(i)
		for c := range cs {
			list.pix[c*list.stride+i] = k[c]
		}
	}
	out := newChannel(w, h, 0, 0)
	par.Rows(h, 16, workers, func(lo, hi int) {
		last, at := key{-1}, int32(0)
		for y := lo; y < hi; y++ {
			for x := range w {
				if k := get(y, x); k != last {
					last, at = k, index[k]
				}
				out.pix[y*w+x] = at
			}
		}
	})
	return &transform{id: transformPalette, n: len(cs), colors: len(colors)}, []*channel{list, out}
}

// view is the part of c that lies in a group.
func (c *channel) view(gx, gy, dim int) *channel {
	x, y := gx*dim, gy*dim
	return &channel{w: min(dim, c.w-x), h: min(dim, c.h-y), stride: c.stride, pix: c.pix[y*c.stride+x:]}
}

// A stream is one entropy coded list of channels.
type stream struct {
	header   modularHeader
	id       int
	channels []*channel
	tokens   []token
}

func encodeLossless(info *Info, cs []*channel, o *EncodeOptions) []byte {
	h := &frameHeader{modular: true, groupShift: 1, w: info.Width, h: info.Height, up: 1, passes: 1}
	h.layout()
	var global stream
	own := slices.Clone(cs)
	t, cs := palette(cs, o.Workers)
	if t != nil {
		global.header.transforms = []transform{*t}
		global.channels, cs = cs[:1], cs[1:]
	}
	groups := make([]stream, h.groups())
	par.Each(len(groups), o.Workers, func(i int) {
		g := &groups[i]
		g.id = 1 + 3*h.dcGroups() + numQuant + i
		for _, c := range cs {
			g.channels = append(g.channels, c.view(i%h.gx, i/h.gx, h.groupDim))
		}
		if len(cs) >= 3 {
			if k := chooseRCT(g.channels); k != 0 {
				g.header.transforms = []transform{{id: transformRCT, kind: k, n: 3}}
			}
		}
	})
	if len(groups) == 1 {
		// Everything fits in the global stream.
		global.header.transforms = append(global.header.transforms, groups[0].header.transforms...)
		global.channels = append(global.channels, groups[0].channels...)
		groups = nil
	}
	all := append([]stream{global}, groups...)
	tr := learnTree(all, o)

	parts := make([]bitWriter, h.sections())
	w := &parts[0]
	w.flag(true) // default DC quantizer
	w.flag(true) // there is a tree
	tr.write(w)
	streams := make([][]token, len(all))
	widths := make([]int, len(all))
	par.Each(len(all), o.Workers, func(i int) {
		n := 0
		for _, c := range all[i].channels {
			n += c.w * c.h
			widths[i] = max(widths[i], c.w)
		}
		s := neighbourPool.Get().(*neighbours)
		streams[i] = s.tokens(tokenPool.Get(n)[:0], tr, all[i].channels, all[i].id)
		neighbourPool.Put(s)
	})
	for _, c := range own {
		c.release()
	}
	var code *encoderCode
	if o.Effort > 2 {
		code = addCopies(streams, widths, len(tr.leaves), modularConfig, o.Workers)
	} else {
		code = newCode(streams, len(tr.leaves), modularConfig, false, o.Workers)
	}
	code.write(w)
	par.Each(len(all), o.Workers, func(i int) {
		w := &parts[0]
		if i > 0 {
			w = &parts[2+h.dcGroups()+i-1]
		}
		all[i].header.write(w)
		if len(streams[i]) > 0 {
			code.stream(w, streams[i])
		}
		tokenPool.Put(streams[i])
	})
	var out bitWriter
	out.info(info)
	out.header(h, info)
	out.sections(parts)
	return out.buf
}
