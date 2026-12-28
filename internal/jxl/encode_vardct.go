package jxl

import (
	"cmp"
	"math"
	"math/bits"
	"slices"
	"sync"

	"github.com/notnil/img/internal/fdct"
	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
)

// pixelsToBlock is the inverse of blockToPixels.
func (s *dctScratch) pixelsToBlock(in []float32, stride int, lw, lh uint, co []float32) {
	lgw, lgh := lw+3, lh+3
	w, h := 1<<lgw, 1<<lgh
	mid := s.mid[:w*h]
	for x := 0; x < w; x += 8 {
		for y := range h {
			s.a[y] = *rows8(in, y*stride+x)
		}
		forwardDCT(s.a[:], s.b[:], lgh, 8)
		for y := range h {
			*rows8(mid, y*w+x) = s.a[y]
		}
	}
	out := co
	if w > h {
		out = s.turned[:w*h]
	}
	for y := 0; y < h; y += 8 {
		for x := 0; x < w; x += 8 {
			var t [8]lanes
			for i := range t {
				t[i] = *rows8(mid, (y+i)*w+x)
			}
			fdct.Turn((*[8]lanes)(s.a[x:]), &t)
		}
		forwardDCT(s.a[:], s.b[:], lgw, 8)
		for x := range w {
			*rows8(out, x*h+y) = s.a[x]
		}
	}
	if w > h {
		transpose(co, out, h, w)
	}
}

func (s *dctScratch) pixelsToBlock8(in []float32, stride int, co []float32) {
	v := (*fdct.Lanes)(s.a[:64])
	for y := range 8 {
		v[y] = *rows8(in, y*stride)
	}
	fdct.Forward(v, 3, 8)
	top, turned := (*[8]lanes)(v[:]), (*[8]lanes)(v[8:])
	fdct.Turn(turned, top)
	*top = *turned
	fdct.Forward(v, 3, 8)
	for x := range 8 {
		*rows8(co, x*8) = v[x]
	}
}

// averages gives what lowCoefficients would need to make the low
// coefficients of a block.
func (s *dctScratch) averages(co []float32, lw, lh uint, dc []float32, stride int) {
	w, h := 1<<lw, 1<<lh
	var t [32][32]float32
	for y := 0; y < h; y += 8 {
		n := min(h-y, 8)
		for x := range w {
			rx := resample[lw][x]
			for i := range n {
				k := x*h*8 + y + i
				if w > h {
					k = (y+i)*w*8 + x
				}
				s.a[x][i] = co[k] / (rx * resample[lh][y+i])
			}
		}
		if w > 1 {
			fdct.Inverse((*fdct.Lanes)(s.a[:64]), int(lw), n)
		}
		for x := range w {
			for i := range n {
				t[y+i][x] = s.a[x][i]
			}
		}
	}
	for x := 0; x < w; x += 8 {
		n := min(w-x, 8)
		for y := range h {
			s.a[y] = *rows8(t[y][:], x)
		}
		if h > 1 {
			fdct.Inverse((*fdct.Lanes)(s.a[:64]), int(lh), n)
		}
		for y := range h {
			copy(dc[y*stride+x:][:n], s.a[y][:n])
		}
	}
}

// pixelsToSpecial is the inverse of special for the kinds that the encoder
// uses.
func (s *dctScratch) pixelsToSpecial(kind int, in []float32, stride int, co []float32) {
	v := (*fdct.Lanes)(s.a[:64])
	c := (*[64]float32)(co)
	if kind == dct4x4 {
		for y := range 2 {
			for i := range 4 {
				v[i] = *rows8(in, (y*4+i)*stride)
			}
			fdct.Forward(v, 2, 8)
			turn4(v)
			fdct.Forward(v, 2, 8)
			for i := range 4 {
				a := &v[i]
				*(*lanes)(c[(y+i*2)*8:]) = lanes{a[0], a[4], a[1], a[5], a[2], a[6], a[3], a[7]}
			}
		}
		a := corners(c)
		c[0], c[1], c[8], c[9] = a[0]/4, a[1]/4, a[2]/4, a[3]/4
		return
	}
	var m, t [8]lanes
	for y := range t {
		t[y] = *rows8(in, y*stride)
	}
	if kind == dct4x8 {
		fdct.Turn(&m, &t)
		t = m
	}
	copy(v[:], t[:])
	fdct.Forward(v, 3, 8)
	copy(t[:], v[:])
	fdct.Turn(&m, &t)
	for half := range 2 {
		copy(v[:], m[half*4:][:4])
		fdct.Forward(v, 2, 8)
		for i := range 4 {
			*(*lanes)(c[(half+i*2)*8:]) = v[i]
		}
	}
	a, b := c[0], c[8]
	c[0], c[8] = (a+b)/2, (a-b)/2
}

// forward computes the coefficients of any transform that the encoder uses,
// and the averages of its blocks.
func (s *dctScratch) forward(kind int, in []float32, stride int, co, dc []float32, dcStride int) {
	sh := shapes[kind]
	switch {
	case kind == dct8x8:
		s.pixelsToBlock8(in, stride, co)
		dc[0] = co[0] / 8
	case sh.blocks() > 1:
		s.pixelsToBlock(in, stride, uint(sh.lw), uint(sh.lh), co)
		s.averages(co, uint(sh.lw), uint(sh.lh), dc, dcStride)
	default:
		s.pixelsToSpecial(kind, in, stride, co)
		dc[0] = co[0] / 4
		if kind != dct4x4 {
			dc[0] = co[0] / (4 * math.Sqrt2)
		}
	}
}

// inverseTables are the reciprocals of the default quantizer tables.
var inverseTables = func() (f [numQuant]func() *quantTable) {
	for i := range f {
		f[i] = sync.OnceValue(func() *quantTable {
			t := libraryTables[i]()
			var o quantTable
			for c := range t {
				o[c] = make([]float32, len(t[c]))
				for k, v := range t[c] {
					o[c][k] = 1 / v
				}
			}
			return &o
		})
	}
	return
}()

// lossyEncoder holds the state of a lossy frame.
type lossyEncoder struct {
	info    *Info
	h       *frameHeader
	o       *EncodeOptions
	color   [3]plane // XYB, padded to whole blocks
	extra   []*channel
	global  int // quantizers, as in the file
	dcQuant int
	scale   float32 // step for a quantizer of one
	quantDC float32
	steps   [3]float32 // of the components, relative to Y
	weights [3]float32 // of squared errors against bits

	dc             [3]*channel // Y, X and B
	tilesX, tilesB *channel
	kinds          []uint8
	quant          []uint8 // less one
	sharp          *channel
	groups         []groupBlocks
}

// groupBlocks has the quantized coefficients of a group, the blocks one after
// the other.
type groupBlocks struct {
	coefs  [3][]int16
	tokens []token
}

const (
	baseQuant = 12 // the usual quantizer
	acQuant   = 0.79
	lambda    = 4
)

func (e *lossyEncoder) setDistance(d float32) {
	h := e.h
	d = max(d, 0.05)
	e.global = clampInt(int(65536*acQuant/(float64(d)*baseQuant)+0.5), 1, 65535)
	e.scale = 65536 / float32(e.global)
	dd := max(0.5*d, min(d, 1.5*float32(math.Pow(float64(d)/1.5, 0.83))))
	e.dcQuant = clampInt(int(min(1.5/dd, 50)*e.scale+0.5), 1, 65536)
	e.quantDC = e.scale / float32(e.dcQuant)
	h.xScale, h.bScale = 2, 2
	if d > 2.5 {
		h.xScale = 3
	}
	e.steps = [3]float32{float32(math.Pow(0.8, float64(h.xScale)-2)), 1, float32(math.Pow(0.8, float64(h.bScale)-2))}
	// An error of a step has a cost in bits that is the same everywhere.
	table := libraryTables[0]()
	for c := range e.weights {
		k := e.scale / baseQuant * e.steps[c] * table[c][9]
		e.weights[c] = lambda / (k * k)
	}
	h.gab = d > 0.3
	switch {
	case d < 0.7:
		h.epf = 0
	case d < 1.5:
		h.epf = 1
	case d < 4:
		h.epf = 2
	default:
		h.epf = 3
	}
}

// drawn tells a screenshot or drawing from a photograph by the pixels that
// equal their neighbours. The smoothing that hides the edges of blocks in
// photographs costs bits at each sharp edge.
func drawn(cs []*channel) bool {
	c := cs[len(cs)/2] // green
	flat, all := 0, 0
	for y := 1; y < c.h; y += max(1, c.h/256) {
		up, row := c.row(y-1), c.row(y)
		for x := 1; x < c.w; x++ {
			if row[x] == row[x-1] && row[x] == up[x] {
				flat++
			}
		}
		all += c.w - 1
	}
	return flat*2 > all
}

func encodeLossy(info *Info, cs []*channel, o *EncodeOptions) []byte {
	info.XYB = true
	h := &frameHeader{w: info.Width, h: info.Height, up: 1, passes: 1, groupShift: 1}
	h.layout()
	e := &lossyEncoder{info: info, h: h, o: o}
	e.setDistance(o.Distance)
	colors := info.colors()
	h.gab = h.gab && !drawn(cs[:colors])
	e.extra = cs[colors:]
	e.toXYB(cs)
	if h.gab {
		e.sharpen()
	}
	n := h.bw * h.bh
	for c := range e.dc {
		e.dc[c] = newChannel(h.bw, h.bh, 0, 0)
	}
	tw, th := ceilDiv(h.bw, tileBlocks), ceilDiv(h.bh, tileBlocks)
	e.tilesX, e.tilesB = newChannel(tw, th, 3, 3), newChannel(tw, th, 3, 3)
	e.sharp = newChannel(h.bw, h.bh, 0, 0)
	e.kinds, e.quant = make([]uint8, n), make([]uint8, n)
	e.groups = make([]groupBlocks, h.groups())
	par.Each(h.groups(), o.Workers, func(g int) {
		s := analysisPool.Get().(*analysis)
		s.e = e
		s.group(g)
		s.e = nil
		analysisPool.Put(s)
	})
	for c := range e.color {
		e.color[c].release()
	}
	return e.write()
}

// eachBlock lists the transforms of a group in the order of the file.
func (e *lossyEncoder) eachBlock(g int, fn func(kind, x, y int)) {
	h := e.h
	n := h.groupDim / 8
	x0, y0 := g%h.gx*n, g/h.gx*n
	for y := y0; y < min(y0+n, h.bh); y++ {
		for x := x0; x < min(x0+n, h.bw); x++ {
			if k := e.kinds[y*h.bw+x]; k&blockStart != 0 {
				fn(int(k&^blockStart), x, y)
			}
		}
	}
}

// tokens turns the coefficients of a group into tokens and releases them.
func (e *lossyEncoder) tokens(g int, ctx *blockContexts, orders *[numOrders][3][]uint32) []token {
	b := &e.groups[g]
	scratch := tokenScratch.Get().(*[]token)
	out := (*scratch)[:0]
	var nonzeros [3][32 * 32]uint8
	at := 0
	e.eachBlock(g, func(kind, x, y int) {
		sh := shapes[kind]
		w, h := 1<<sh.lw, 1<<sh.lh
		low, lgLow := w*h, uint(sh.lw+sh.lh)
		size := low * 64
		quant := uint32(e.quant[y*e.h.bw+x]) + 1
		sx, sy := x&31, y&31
		for _, c := range [3]int{1, 0, 2} {
			set := ctx.of(0, quant, int(sh.order), c)
			co := b.coefs[c][at:][:size]
			order := orders[sh.order][c][:size]
			left := 0
			last := 0
			for k := low; k < size; k++ {
				if co[order[k]] != 0 {
					left++
					last = k
				}
			}
			nz := &nonzeros[c]
			predicted := 32
			switch {
			case sx > 0 && sy > 0:
				predicted = (int(nz[(sy-1)*32+sx]) + int(nz[sy*32+sx-1]) + 1) / 2
			case sx > 0:
				predicted = int(nz[sy*32+sx-1])
			case sy > 0:
				predicted = int(nz[(sy-1)*32+sx])
			}
			out = append(out, newToken(ctx.nonzeros(predicted, set), uint32(left)))
			mean := uint8(shiftUp(left, lgLow))
			for i := range h {
				for j := range w {
					nz[(sy+i)*32+sx+j] = mean
				}
			}
			if left == 0 {
				continue
			}
			base := ctx.count*nonzeroGroups + densityContexts*set
			prev := 1
			if left > size/16 {
				prev = 0
			}
			round := low - 1
			for k := low; k <= last; k++ {
				q := co[order[k]]
				i := (int(leftContext[(left+round)>>lgLow&63])+int(positionContext[k>>lgLow&63]))*2 + prev
				out = append(out, newToken(base+i, unsigned(int32(q))))
				if prev = 0; q != 0 {
					prev = 1
					left--
				}
			}
		}
		at += size
	})
	for c := range b.coefs {
		mem.Int16.Put(b.coefs[c])
		b.coefs[c] = nil
	}
	ts := tokenPool.Get(len(out))
	copy(ts, out)
	*scratch = out
	tokenScratch.Put(scratch)
	return ts
}

// tokenScratch is for streams whose length is not known yet.
var tokenScratch = sync.Pool{New: func() any { return new([]token) }}

// chooseOrders sorts coefficients by how often they are zero, where that
// saves more than it takes to describe. It returns the tokens for that.
func (e *lossyEncoder) chooseOrders() (orders [numOrders][3][]uint32, used uint32, ts []token) {
	groups := len(e.groups)
	type counts [numOrders][3][]uint32
	each := func(fn func(sum *counts, order uint8, c int, co []int16)) *counts {
		n := min(par.Workers(e.o.Workers), groups)
		sums := make([]counts, n)
		par.Each(n, e.o.Workers, func(i int) {
			for g := i * groups / n; g < (i+1)*groups/n; g++ {
				at := 0
				e.eachBlock(g, func(kind, x, y int) {
					sh := shapes[kind]
					size := sh.blocks() * 64
					for c := range 3 {
						fn(&sums[i], sh.order, c, e.groups[g].coefs[c][at:][:size])
					}
					at += size
				})
			}
		})
		for i := 1; i < n; i++ {
			for o := range sums[i] {
				for c, l := range sums[i][o] {
					if sums[0][o][c] == nil {
						sums[0][o][c] = l
						continue
					}
					for k, v := range l {
						sums[0][o][c][k] += v
					}
				}
			}
		}
		return &sums[0]
	}
	hits := each(func(sum *counts, o uint8, c int, co []int16) {
		l := sum[o][c]
		if l == nil {
			l = make([]uint32, len(co))
			sum[o][c] = l
		}
		for k, v := range co {
			if v != 0 {
				l[k]++
			}
		}
	})
	var places [numOrders][3][2][]uint32 // of each coefficient in the old and new order
	for o := range orders {
		natural := naturalOrder[o]()
		low := 1 << (orderSizes[o][0] + orderSizes[o][1])
		for c, l := range hits[o] {
			orders[o][c] = natural
			if l == nil {
				continue
			}
			// Rough steps of frequency keep the order from being random.
			sorted := slices.Clone(natural)
			slices.SortStableFunc(sorted[low:], func(a, b uint32) int {
				return cmp.Compare(rough(l[b]), rough(l[a]))
			})
			orders[o][c] = sorted
			for i, list := range [2][]uint32{natural, sorted} {
				p := make([]uint32, len(list))
				for k, v := range list {
					p[v] = uint32(k)
				}
				places[o][c][i] = p
			}
		}
	}
	saved := each(func(sum *counts, o uint8, c int, co []int16) {
		l := sum[o][c]
		if l == nil {
			l = make([]uint32, 2)
			sum[o][c] = l
		}
		var last [2]uint32
		p, q := places[o][c][0], places[o][c][1]
		for k, v := range co {
			if v != 0 {
				last[0], last[1] = max(last[0], p[k]), max(last[1], q[k])
			}
		}
		l[0] += last[0]
		l[1] += last[1]
	})
	for o := range orders {
		if hits[o][0] == nil {
			continue
		}
		natural := naturalOrder[o]()
		low := 1 << (orderSizes[o][0] + orderSizes[o][1])
		var list []token
		gain := float32(0)
		for c := range orders[o] {
			gain += 0.4 * float32(int64(saved[o][c][0])-int64(saved[o][c][1]))
			list = permutation(list, natural, orders[o][c], places[o][c][0], low)
		}
		var w bitWriter
		writeTokens(&w, slices.Clone(list), 8)
		if gain > float32(w.len()) {
			used |= 1 << o
			ts = append(ts, list...)
		} else {
			orders[o] = [3][]uint32{natural, natural, natural}
		}
	}
	return orders, used, ts
}

func rough(v uint32) int {
	if v == 0 {
		return -1
	}
	return int(2 * log2(v))
}

// permutation appends what readPermutation needs to turn the natural order
// into another one.
func permutation(ts []token, natural, order, place []uint32, skip int) []token {
	n := len(order) - skip
	end := n
	for end > 0 && order[skip+end-1] == natural[skip+end-1] {
		end--
	}
	context := func(v uint32) int { return min(bits.Len32(v), 7) }
	ts = append(ts, newToken(context(uint32(len(order))), uint32(end)))
	// Counts of the items used up before each place.
	tree := make([]uint32, n+1)
	prev := uint32(0)
	for _, v := range order[skip:][:end] {
		at := int(place[v]) - skip
		d := uint32(at)
		for i := at; i > 0; i &= i - 1 {
			d -= tree[i]
		}
		for i := at + 1; i <= n; i += i & -i {
			tree[i]++
		}
		ts = append(ts, newToken(context(prev), d))
		prev = d
	}
	return ts
}

// graft puts a subtree in place of node at.
func (t *tree) graft(at uint32, o *tree) {
	base, leaves := uint32(len(t.nodes)), uint32(len(t.leaves))
	t.leaves = append(t.leaves, o.leaves...)
	move := func(n treeNode) treeNode {
		if n.prop < 0 {
			n.child += leaves
		} else {
			n.child += base - 1
		}
		return n
	}
	t.nodes[at] = move(o.nodes[0])
	for _, n := range o.nodes[1:] {
		t.nodes = append(t.nodes, move(n))
	}
}

func (e *lossyEncoder) write() []byte {
	h, o := e.h, e.o
	parts := make([]bitWriter, h.sections())
	part := func(i int) *bitWriter {
		if len(parts) == 1 {
			return &parts[0]
		}
		return &parts[i]
	}
	dcGroups, groups := h.dcGroups(), h.groups()

	// All streams share one tree that first looks at the kind of stream.
	dcs, infos := make([]stream, dcGroups), make([]stream, dcGroups)
	for g := range dcs {
		gx, gy := g%h.dcx, g/h.dcx
		dcs[g].id, infos[g].id = 1+g, 1+2*dcGroups+g
		for _, c := range e.dc {
			dcs[g].channels = append(dcs[g].channels, c.view(gx, gy, h.groupDim))
		}
		tiles := h.groupDim / tileBlocks
		infos[g].channels = []*channel{
			e.tilesX.view(gx, gy, tiles), e.tilesB.view(gx, gy, tiles), e.blockList(gx, gy), e.sharp.view(gx, gy, h.groupDim),
		}
	}
	var alphas []stream
	if len(e.extra) > 0 {
		if groups == 1 {
			alphas = []stream{{channels: e.extra}}
		} else {
			alphas = make([]stream, groups)
			for g := range alphas {
				alphas[g].id = 1 + 3*dcGroups + numQuant + g
				for _, c := range e.extra {
					alphas[g].channels = append(alphas[g].channels, c.view(g%h.gx, g/h.gx, h.groupDim))
				}
			}
		}
	}
	t := &tree{nodes: make([]treeNode, 1)}
	split := func(at uint32, val int) uint32 {
		n := uint32(len(t.nodes))
		t.nodes[at] = treeNode{1, int32(val), n}
		t.nodes = append(t.nodes, treeNode{}, treeNode{})
		return n
	}
	at := uint32(0)
	if len(alphas) > 1 {
		n := split(at, 3*dcGroups)
		t.graft(n, learnTree(alphas, o))
		at = n + 1
	}
	n := split(at, 2*dcGroups)
	t.graft(n, learnTree(infos, o))
	at = n + 1
	if len(alphas) == 1 {
		n := split(at, 0)
		t.graft(n+1, learnTree(alphas, o))
		at = n
	}
	t.graft(at, learnTree(dcs, o))

	w := part(0)
	w.flag(true) // default factors of averages
	w.u32(uint32(e.global), from(11, 1), from(11, 2049), from(12, 4097), from(16, 8193))
	w.u32(uint32(e.dcQuant), val(16), from(5, 1), from(8, 1), from(16, 1))
	w.flag(true) // default block contexts
	w.flag(true) // default color correlation
	w.flag(true) // there is a tree
	t.write(w)
	all := append(append(dcs, infos...), alphas...)
	streams := make([][]token, len(all))
	par.Each(len(all), o.Workers, func(i int) {
		n := 0
		for _, c := range all[i].channels {
			n += c.w * c.h
		}
		s := neighbourPool.Get().(*neighbours)
		streams[i] = s.tokens(tokenPool.Get(n)[:0], t, all[i].channels, all[i].id)
		neighbourPool.Put(s)
	})
	code := newCode(streams, len(t.leaves), modularConfig, false, o.Workers)
	code.write(w)
	put := func(w *bitWriter, i int) {
		new(modularHeader).write(w)
		code.stream(w, streams[i])
		tokenPool.Put(streams[i])
	}
	if len(alphas) == 1 {
		put(w, 2*dcGroups)
	} else if len(alphas) > 1 {
		// The global stream is there, but has no small enough channels.
		new(modularHeader).write(w)
	}
	for g := range dcGroups {
		w := part(1 + g)
		w.bits(0, 2) // no extra precision
		put(w, g)
		_, _, bw, bh := e.dcBlocks(g)
		w.bits(uint64(infos[g].channels[2].w-1), log2ceil(bw*bh))
		put(w, dcGroups+g)
	}

	var ctx blockContexts
	ctx.setDefault()
	orders, used, orderTokens := e.chooseOrders()
	acs := make([][]token, groups)
	par.Each(groups, o.Workers, func(g int) { acs[g] = e.tokens(g, &ctx, &orders) })
	ac := newCode(acs, ctx.contexts(), defaultConfig, false, o.Workers)
	w = part(1 + dcGroups)
	w.flag(true)                // default quantizer tables
	w.bits(0, log2ceil(groups)) // one set of histograms
	w.u32(used, val(0x5f), val(0x13), val(0), wide(numOrders))
	if used != 0 {
		writeTokens(w, orderTokens, 8)
	}
	ac.write(w)
	par.Each(groups, o.Workers, func(g int) {
		w := part(2 + dcGroups + g)
		ac.stream(w, acs[g])
		tokenPool.Put(acs[g])
		if len(alphas) > 1 {
			put(w, 2*dcGroups+g)
		}
	})
	var out bitWriter
	out.info(e.info)
	out.header(h, e.info)
	out.sections(parts)
	return out.buf
}

func (e *lossyEncoder) dcBlocks(g int) (x0, y0, w, h int) {
	f := frame{header: e.h}
	return f.dcBlocks(g)
}

// blockList has the transforms and quantizers of a DC group in two rows.
func (e *lossyEncoder) blockList(gx, gy int) *channel {
	x0, y0, w, h := e.dcBlocks(gy*e.h.dcx + gx)
	var kinds, quants []int32
	for y := y0; y < y0+h; y++ {
		for x := x0; x < x0+w; x++ {
			if k := e.kinds[y*e.h.bw+x]; k&blockStart != 0 {
				kinds = append(kinds, int32(k&^blockStart))
				quants = append(quants, int32(e.quant[y*e.h.bw+x]))
			}
		}
	}
	return &channel{w: len(kinds), h: 2, stride: len(kinds), pix: append(kinds, quants...)}
}
