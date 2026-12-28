package jxl

import (
	"math"
	"sync"
	"sync/atomic"

	"github.com/notnil/img/internal/par"
)

// A canvas holds the finished pixels of a frame for later ones.
type canvas struct {
	w, h   int
	planes []plane
}

func newCanvas(w, h, n int) *canvas {
	c := &canvas{w: w, h: h, planes: make([]plane, n)}
	for i := range c.planes {
		c.planes[i] = newPlane(w, h)
	}
	return c
}

// frame is the state of decoding one frame.
type frame struct {
	info    *Info
	header  *frameHeader
	workers int
	before  *[4]*canvas // frames saved before their color conversion

	patches []patch
	dots    [][]splineDot
	noise   *noise
	visible int
	hidden  int

	dcFactors [3]float32
	tables    [numQuant]*quantTable
	tree      *tree
	mod       modular
	modHeader modularHeader
	grouped   int // first channel that is split into groups
	lossy     *varDCT
	color     [3]plane
}

// each runs fn for many tasks and passes on the first failure. Every
// goroutine brings its own scratch space.
func (f *frame) each(n int, fn func(i int, s *groupScratch)) {
	var mu sync.Mutex
	var first error
	var stop atomic.Bool
	par.Each(n, f.workers, func(i int) {
		if stop.Load() {
			return
		}
		err := func() (err error) {
			defer catch(&err)
			s := scratchPool.Get().(*groupScratch)
			fn(i, s)
			scratchPool.Put(s)
			return nil
		}()
		if err != nil {
			stop.Store(true)
			mu.Lock()
			defer mu.Unlock()
			if first == nil {
				first = err
			}
		}
	})
	if first != nil {
		panic(first)
	}
}

var scratchPool = sync.Pool{New: func() any { return new(groupScratch) }}

func (f *frame) decode(sections []*bitReader, dc *canvas) {
	h, r := f.header, sections[0]
	f.readGlobal(r, dc)
	at := func(i int) *bitReader {
		if len(sections) == 1 {
			return r
		}
		return sections[i]
	}
	groups, dcGroups := h.groups(), h.dcGroups()
	useDC := h.flags&flagUseDC != 0
	f.each(dcGroups, func(g int, s *groupScratch) {
		r := at(1 + g)
		if f.lossy != nil && !useDC {
			f.decodeDC(r, g, &s.modular)
		}
		f.decodeModularGroup(r, h.groupDim*8, g%h.dcx, g/h.dcx, 3, math.MaxInt, 1+dcGroups+g, &s.modular)
		if f.lossy != nil {
			f.decodeBlockInfo(r, g, &s.modular)
		}
		r.check()
	})
	if f.lossy != nil {
		if h.flags&(flagNoSmooth|flagUseDC) == 0 {
			f.smoothDC()
		}
		f.readACHeader(at(1 + dcGroups))
	}
	f.each(groups, func(g int, s *groupScratch) {
		rs := make([]*bitReader, h.passes)
		for i := range rs {
			rs[i] = at(2 + dcGroups + i*groups + g)
		}
		if f.lossy != nil {
			f.decodeAC(rs, g, s)
		}
		for i, r := range rs {
			lo, hi := h.shifts(i)
			f.decodeModularGroup(r, h.groupDim, g%h.gx, g/h.gx, lo, hi, 1+3*dcGroups+numQuant+i*groups+g, &s.modular)
			r.check()
		}
	})
	f.mod.undo(&f.modHeader)
}

func (f *frame) readGlobal(r *bitReader, dc *canvas) {
	h, m := f.header, f.info
	if h.flags&flagPatches != 0 {
		for _, e := range h.extraUp {
			if e != h.up {
				fail("patches at mixed resolutions")
			}
		}
		f.readPatches(r)
	}
	var splines []quantSpline
	var adjust int32
	if h.flags&flagSplines != 0 {
		splines, adjust = f.readSplines(r)
	}
	if h.flags&flagNoise != 0 {
		f.noise = &noise{}
		f.noise.read(r)
	}
	f.dcFactors = [3]float32{1.0 / 4096, 1.0 / 512, 1.0 / 256}
	if !r.flag() {
		for i := range f.dcFactors {
			if f.dcFactors[i] = r.half() / 128; f.dcFactors[i] < 1e-8 {
				fail("bad quantizer")
			}
		}
	}
	if !h.modular {
		f.startVarDCT(r)
		if h.flags&flagUseDC != 0 {
			if dc == nil || dc.w < h.bw || dc.h < h.bh || h.hsMax|h.vsMax != 0 {
				fail("missing averages")
			}
			copy(f.lossy.dc[:], dc.planes)
		}
	}
	if splines != nil {
		f.layoutSplines(splines, adjust)
	}
	colors := m.colors()
	if m.XYB || h.ycbcr {
		colors = 3
	}
	if r.flag() {
		f.tree = readTree(r, min(1024+h.w*h.h*(m.colors()+len(m.Extra))/16, 1<<22))
	}
	if !h.modular {
		colors = 0
	}
	for c := range colors {
		f.mod.channels = append(f.mod.channels, &channel{
			w: shiftUp(h.cw, h.hs[c]), h: shiftUp(h.ch, h.vs[c]), hs: int(h.hs[c]), vs: int(h.vs[c]),
		})
	}
	w, ht := h.canvasSize()
	for _, up := range h.extraUp {
		shift := int(log2ceil(up) - log2ceil(h.up))
		f.mod.channels = append(f.mod.channels, &channel{w: ceilDiv(w, up), h: ceilDiv(ht, up), hs: shift, vs: shift})
	}
	f.mod.depth, f.mod.workers = m.Depth.Bits, f.workers
	if len(f.mod.channels) == 0 {
		return
	}
	for _, c := range f.mod.channels {
		c.stride = c.w
	}
	f.modHeader.read(r)
	f.mod.prepare(f.modHeader.transforms)
	f.mod.allocate()
	n := f.mod.meta
	for n < len(f.mod.channels) && f.mod.channels[n].w <= h.groupDim && f.mod.channels[n].h <= h.groupDim {
		n++
	}
	f.grouped = n
	f.mod.decodeChannels(r, &f.modHeader, f.tree, 0, n, new(modularScratch))
	r.check()
}

// decodeModularGroup reads the part of the channels with the given shifts
// that lies in one group.
func (f *frame) decodeModularGroup(r *bitReader, dim, gx, gy, lo, hi, stream int, s *modularScratch) {
	var views []*channel
	for _, c := range f.mod.channels[min(f.grouped, len(f.mod.channels)):] {
		if k := min(c.hs, c.vs); k < lo || k > hi {
			continue
		}
		x0, y0 := gx*dim>>c.hs, gy*dim>>c.vs
		w, h := min(dim>>c.hs, c.w-x0), min(dim>>c.vs, c.h-y0)
		if w > 0 && h > 0 {
			views = append(views, &channel{w: w, h: h, hs: c.hs, vs: c.vs, stride: c.stride, pix: c.pix[y0*c.stride+x0:]})
		}
	}
	if len(views) == 0 {
		return
	}
	var h modularHeader
	h.read(r)
	m := modular{channels: views, depth: f.info.Depth.Bits, workers: 1}
	if len(h.transforms) > 0 {
		// The transforms may reorder the channels, so those need new space.
		m.channels = nil
		for _, v := range views {
			m.channels = append(m.channels, &channel{w: v.w, h: v.h, hs: v.hs, vs: v.vs, stride: v.w})
		}
		m.prepare(h.transforms)
		m.allocate()
	}
	m.decodeChannels(r, &h, f.tree, stream, len(m.channels), s)
	if len(h.transforms) > 0 {
		m.undo(&h)
		for i, v := range views {
			for y := range v.h {
				copy(v.row(y), m.channels[i].row(y))
			}
			m.channels[i].release()
		}
	}
}

// release recycles what the frame no longer needs once it is rendered.
func (f *frame) release() {
	for _, c := range f.mod.channels {
		c.release()
	}
	if f.lossy == nil {
		return
	}
	for c := range f.color {
		f.color[c].release()
		if f.header.flags&flagUseDC == 0 {
			f.lossy.dc[c].release()
		}
	}
}

// integers tells that the pixels need no floating point.
func (f *frame) integers() bool {
	h := f.header
	return h.modular && !f.info.XYB && !h.ycbcr && !h.gab && h.epf == 0 && h.up == 1 &&
		h.flags&(flagPatches|flagSplines|flagNoise) == 0 && f.info.sameResolution(h)
}

func (m *Info) sameResolution(h *frameHeader) bool {
	for _, u := range h.extraUp {
		if u != 1 {
			return false
		}
	}
	return true
}

// render computes the frame up to the color conversion and hands out rows of
// the colors and extra channels, in any order.
func (f *frame) render(emit func(y int, rows [][]float32)) {
	h := f.header
	w, ht := h.canvasSize()
	colors := f.info.colors()
	if f.info.XYB || h.ycbcr || f.lossy != nil {
		colors = 3
	}
	var edge edgeFilter
	if h.epf > 0 {
		edge.sigma, edge.stride = f.sigmas()
		edge.border = h.epfBorder
		edge.scales = h.epfScale[:]
		if colors == 1 {
			edge.scales = []float32{h.epfScale[0] + h.epfScale[1] + h.epfScale[2]}
		}
	}
	if f.noise != nil {
		f.noise.generate(f, w, ht)
	}
	if f.lossy != nil && h.hsMax|h.vsMax == 0 {
		f.rows(h.ch, func(lo, hi int) {
			for c := range f.color {
				for y := lo; y < hi; y++ {
					extend(f.color[c].padded(y), h.cw)
				}
			}
		})
	}
	par.Rows(ht, max(16, 1+(1<<16)/(w+1)), f.workers, func(lo, hi int) {
		last := f.colorSource(colors)
		var extras []*stage
		for i := range f.info.Extra {
			extras = append(extras, f.extraSource(i))
		}
		if h.gab {
			last = smoothStage(last, &h.gabWeights)
		}
		if h.epf > 0 {
			e := edge
			if h.epf == 3 {
				e.offsets, e.cross = farther, true
				last = e.stage(last, h.epfSigma0)
			}
			e.offsets, e.cross = nearby, true
			last = e.stage(last, 1)
			if h.epf >= 2 {
				e.cross = false
				last = e.stage(last, h.epfSigma2)
			}
		}
		if len(f.patches) > 0 || f.dots != nil {
			last, extras = f.overlay(last, extras)
		}
		if h.up > 1 {
			last = f.info.upsampleStage(last, log2ceil(h.up), w, ht)
		}
		for i, up := range h.extraUp {
			if up > 1 {
				if extras[i].n > 1 {
					extras[i] = pick(extras[i], colors+i)
				}
				extras[i] = f.info.upsampleStage(extras[i], log2ceil(up), w, ht)
			}
		}
		last.start(lo)
		for _, e := range extras {
			if e != last {
				e.start(lo)
			}
		}
		rows := make([][]float32, colors+len(extras))
		for y := lo; y < hi; y++ {
			for c := range colors {
				rows[c] = last.row(c, y)[pad:][:w]
			}
			for i, e := range extras {
				c := 0
				if e.n > 1 {
					c = colors + i
				}
				rows[colors+i] = e.row(c, y)[pad:][:w]
			}
			if f.noise != nil {
				c := correlation{factor: defaultFactor, baseB: 1}
				if f.lossy != nil {
					c = f.lossy.color
				}
				f.noise.add([3][]float32(rows), y, c.x(c.dcX), c.b(c.dcB))
			}
			emit(y, rows)
		}
		last.release()
		for _, e := range extras {
			e.release()
		}
	})
}

// pick is a stage with one plane of another.
func pick(from *stage, c int) *stage {
	s := newStage(from, from.w, from.h, 1, 0)
	s.make = func(y int, out [][]float32) { copy(out[0], from.row(c, y)) }
	return s
}

// overlay draws patches and splines. The stage has all channels, and takes
// the place of those of the extra channels.
func (f *frame) overlay(last *stage, extras []*stage) (*stage, []*stage) {
	if len(f.patches) == 0 {
		extras = append([]*stage{}, extras...)
		s := newStage(last, last.w, last.h, last.n, 0)
		s.make = func(y int, out [][]float32) {
			rows := make([][]float32, len(out))
			for c := range out {
				copy(out[c], last.row(c, y))
				rows[c] = out[c][pad:][:s.w]
			}
			f.drawDots(rows, y)
		}
		return s, extras
	}
	n := last.n
	s := newStage(last, last.w, last.h, n+len(extras), 0)
	begun := false
	s.make = func(y int, out [][]float32) {
		if !begun {
			for _, e := range extras {
				e.start(y)
			}
			begun = true
		}
		rows := make([][]float32, len(out))
		for c := range out {
			if c < n {
				copy(out[c], last.row(c, y))
			} else {
				copy(out[c], extras[c-n].row(0, y))
			}
			rows[c] = out[c][pad:][:s.w]
		}
		f.drawPatches(rows, y)
		if f.dots != nil {
			f.drawDots(rows, y)
		}
	}
	all := make([]*stage, len(extras))
	for i := range all {
		all[i] = s
	}
	return s, all
}

func (f *frame) colorSource(colors int) *stage {
	h, m := f.header, f.info
	if f.lossy != nil {
		if h.hsMax|h.vsMax == 0 {
			return &stage{w: h.cw, h: h.ch, n: 3, direct: f.color[:]}
		}
		return f.chromaSource(func(c int) *stage {
			p := &f.color[c]
			s := newStage(nil, p.w, p.h, 1, 0)
			s.make = func(y int, out [][]float32) { copy(out[0][pad:], p.row(y)) }
			return s
		})
	}
	ch := f.mod.channels
	if m.XYB {
		s := newStage(nil, h.cw, h.ch, 3, 0)
		k := f.dcFactors
		s.make = func(y int, out [][]float32) {
			qy, qx, qb := ch[0].row(y), ch[1].row(y), ch[2].row(y)
			ox, oy, ob := out[0][pad:], out[1][pad:], out[2][pad:]
			for x := range s.w {
				ox[x], oy[x] = float32(qx[x])*k[0], float32(qy[x])*k[1]
				ob[x] = (float32(qb[x]) + float32(qy[x])) * k[2]
			}
		}
		return s
	}
	if h.hsMax|h.vsMax != 0 {
		return f.chromaSource(func(c int) *stage {
			s := newStage(nil, ch[c].w, ch[c].h, 1, 0)
			s.make = func(y int, out [][]float32) { m.Depth.floats(out[0][pad:], ch[c].row(y)) }
			return s
		})
	}
	s := newStage(nil, h.cw, h.ch, colors, 0)
	s.make = func(y int, out [][]float32) {
		for c, o := range out {
			m.Depth.floats(o[pad:], ch[c].row(y))
		}
	}
	return s
}

// chromaSource joins planes of different resolutions.
func (f *frame) chromaSource(open func(c int) *stage) *stage {
	h := f.header
	var parts [3]*stage
	for c := range parts {
		p := open(c)
		if h.hs[c] > 0 {
			p = widen(p)
		}
		if h.vs[c] > 0 {
			p = heighten(p)
		}
		parts[c] = p
	}
	s := newStage(nil, h.cw, h.ch, 3, 0)
	begun := false
	s.make = func(y int, out [][]float32) {
		for c, o := range out {
			if !begun {
				parts[c].start(y)
			}
			copy(o[pad:][:s.w], parts[c].row(0, y)[pad:])
		}
		begun = true
	}
	return s
}

func (f *frame) extraSource(i int) *stage {
	ch := f.mod.channels[len(f.mod.channels)-len(f.info.Extra)+i]
	s := newStage(nil, ch.w, ch.h, 1, 0)
	d := f.info.Extra[i].Depth
	s.make = func(y int, out [][]float32) { d.floats(out[0][pad:], ch.row(y)) }
	return s
}

// floats converts samples to a range of 0 to 1.
func (d Depth) floats(out []float32, in []int32) {
	out = out[:len(in)]
	if d.ExpBits == 0 {
		k := float32(1 / float64(uint64(1)<<d.Bits-1))
		for x, v := range in {
			out[x] = float32(v) * k
		}
		return
	}
	if d.Bits == 32 && d.ExpBits == 8 {
		for x, v := range in {
			out[x] = math.Float32frombits(uint32(v))
		}
		return
	}
	frac := d.Bits - d.ExpBits - 1
	bias := 1<<(d.ExpBits-1) - 1
	for x, v := range in {
		e := int(uint32(v)>>frac) & (1<<d.ExpBits - 1)
		m := float64(uint32(v) & (1<<frac - 1))
		if e == 0 {
			e = 1
		} else {
			m += float64(int(1) << frac)
		}
		m = math.Ldexp(m, e-bias-frac)
		if uint32(v)>>(d.Bits-1)&1 != 0 {
			m = -m
		}
		out[x] = float32(m)
	}
}
