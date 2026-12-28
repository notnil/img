package jxl

import "math"

const (
	notCovered = 255
	blockStart = 128
	tileBlocks = 8 // side of the tiles that share a color correlation

	nonzeroGroups   = 37
	densityContexts = 458
	defaultFactor   = 84
)

// blockContexts picks one of a few sets of contexts for a block.
type blockContexts struct {
	dcLimits [3][]int32
	qLimits  []uint32
	dcCount  int
	clusters []uint8
	count    int
}

func (b *blockContexts) read(r *bitReader) {
	*b = blockContexts{dcCount: 1}
	if r.flag() {
		b.setDefault()
		return
	}
	for c := range b.dcLimits {
		b.dcLimits[c] = make([]int32, r.bits(4))
		for i := range b.dcLimits[c] {
			b.dcLimits[c][i] = signed(r.u32(wide(4), from(8, 16), from(16, 272), from(32, 65808)))
		}
		b.dcCount *= len(b.dcLimits[c]) + 1
	}
	b.qLimits = make([]uint32, r.bits(4))
	for i := range b.qLimits {
		b.qLimits[i] = r.u32(wide(2), from(3, 4), from(5, 12), from(8, 44)) + 1
	}
	if n := b.dcCount * (len(b.qLimits) + 1); n > 64 {
		fail("too many block contexts")
	} else if b.clusters, b.count = readClusters(r, 3*numOrders*n); b.count > 16 {
		fail("too many block contexts")
	}
}

func (b *blockContexts) setDefault() {
	*b = blockContexts{dcCount: 1}
	b.clusters = []uint8{
		0, 1, 2, 2, 3, 3, 4, 5, 6, 6, 6, 6, 6,
		7, 8, 9, 9, 10, 11, 12, 13, 14, 14, 14, 14, 14,
		7, 8, 9, 9, 10, 11, 12, 13, 14, 14, 14, 14, 14,
	}
	b.count = 15
}

func (b *blockContexts) contexts() int { return b.count * (nonzeroGroups + densityContexts) }

// of gives the set for component c.
func (b *blockContexts) of(dc int, quant uint32, order, c int) int {
	q := 0
	for _, l := range b.qLimits {
		if quant > l {
			q++
		}
	}
	i := 2
	if c < 2 {
		i = c ^ 1
	}
	return int(b.clusters[((i*numOrders+order)*(len(b.qLimits)+1)+q)*b.dcCount+dc])
}

func (b *blockContexts) nonzeros(predicted, set int) int {
	i := 36
	if predicted < 8 {
		i = predicted
	} else if predicted < 64 {
		i = 4 + predicted/2
	}
	return i*b.count + set
}

var positionContext = [64]uint16{
	0, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 15, 16, 16, 17, 17, 18, 18, 19,
	19, 20, 20, 21, 21, 22, 22, 23, 23, 23, 23, 24, 24, 24, 24, 25, 25, 25, 25, 26, 26, 26, 26, 27,
	27, 27, 27, 28, 28, 28, 28, 29, 29, 29, 29, 30, 30, 30, 30,
}

var leftContext = func() (t [64]uint16) {
	limits := [...]struct{ upTo, v int }{{1, 0}, {2, 31}, {4, 62}, {8, 93}, {12, 123}, {20, 152}, {32, 180}, {63, 206}}
	k := 0
	for i := 1; i < 64; i++ {
		if i > limits[k].upTo {
			k++
		}
		t[i] = uint16(limits[k].v)
	}
	return
}()

// correlation predicts the X and B components from Y.
type correlation struct {
	factor       float32
	baseX, baseB float32
	dcX, dcB     int32
}

func (c *correlation) read(r *bitReader) {
	*c = correlation{factor: defaultFactor, baseB: 1}
	if r.flag() {
		return
	}
	c.factor = float32(r.u32(val(defaultFactor), val(256), from(8, 2), from(16, 258)))
	c.baseX, c.baseB = r.half(), r.half()
	if c.baseX > 4 || c.baseB > 4 {
		fail("bad color correlation")
	}
	c.dcX, c.dcB = int32(r.bits(8))-128, int32(r.bits(8))-128
}

func (c *correlation) x(v int32) float32 { return c.baseX + float32(v)/c.factor }
func (c *correlation) b(v int32) float32 { return c.baseB + float32(v)/c.factor }

// acPass is what decoding one pass takes.
type acPass struct {
	orders [numOrders][3][]uint32
	code   *entropyCode
}

// varDCT holds the state of a lossy frame.
type varDCT struct {
	scale     float32 // the global quantizer step
	quantDC   float32
	contexts  blockContexts
	color     correlation
	histogram int
	passes    []acPass
	bias      [4]float32
	stepX     float32
	stepB     float32

	bw, bh    int
	tw, th    int
	dc        [3]plane
	dcContext []uint8
	kinds     []uint8 // transform of each block, plus blockStart
	quant     []uint8 // quantizer less one
	sharp     []uint8
	tilesX    []int8
	tilesB    []int8
}

func (f *frame) startVarDCT(r *bitReader) {
	h := f.header
	v := &varDCT{bw: h.bw, bh: h.bh, tw: ceilDiv(h.bw, tileBlocks), th: ceilDiv(h.bh, tileBlocks)}
	f.lossy = v
	global := r.u32(from(11, 1), from(11, 2049), from(12, 4097), from(16, 8193))
	dc := r.u32(val(16), from(5, 1), from(8, 1), from(16, 1))
	v.scale = 65536 / float32(global)
	v.quantDC = v.scale / float32(dc)
	v.contexts.read(r)
	v.color.read(r)
	r.check()
	n := v.bw * v.bh
	for c := range v.dc {
		v.dc[c] = newPlane(v.bw>>h.hs[c], v.bh>>h.vs[c])
		f.color[c] = newPlane(v.bw*8>>h.hs[c], v.bh*8>>h.vs[c])
	}
	b := make([]uint8, 4*n)
	v.dcContext, v.kinds, v.quant, v.sharp = b[:n:n], b[n:2*n:2*n], b[2*n:3*n:3*n], b[3*n:]
	for i := range v.kinds {
		v.kinds[i] = notCovered
	}
	v.tilesX, v.tilesB = make([]int8, v.tw*v.th), make([]int8, v.tw*v.th)
	v.bias = f.info.opsin.quant
	v.stepX = float32(math.Pow(0.8, float64(h.xScale)-2))
	v.stepB = float32(math.Pow(0.8, float64(h.bScale)-2))
}

// dcBlocks is the area of a DC group in blocks.
func (f *frame) dcBlocks(g int) (x0, y0, w, h int) {
	n := f.header.groupDim
	x0, y0 = g%f.header.dcx*n, g/f.header.dcx*n
	return x0, y0, min(f.header.bw-x0, n), min(f.header.bh-y0, n)
}

func (f *frame) decodeDC(r *bitReader, g int, sc *modularScratch) {
	v, h := f.lossy, f.header
	mul := v.quantDC / float32(int(1)<<r.bits(2))
	x0, y0, bw, bh := f.dcBlocks(g)
	m := modular{depth: f.info.Depth.Bits, workers: 1}
	for _, c := range [3]int{1, 0, 2} {
		m.channels = append(m.channels, newChannel(bw>>h.hs[c], bh>>h.vs[c], 0, 0))
	}
	m.decode(r, f.tree, 1+g, sc)
	in := [3]*channel{m.channels[1], m.channels[0], m.channels[2]}
	var k [3]float32
	for c := range k {
		k[c] = f.dcFactors[c] * mul
	}
	kx, kb := float32(0), float32(0)
	if h.hsMax == 0 && h.vsMax == 0 {
		kx, kb = v.color.x(v.color.dcX), v.color.b(v.color.dcB)
	}
	for c, ch := range in {
		for y := range ch.h {
			out := v.dc[c].row(y0>>h.vs[c] + y)[x0>>h.hs[c]:]
			for x, q := range ch.row(y) {
				out[x] = float32(q) * k[c]
			}
			if c == 1 || kx == 0 && kb == 0 {
				continue
			}
			mix := kx
			if c == 2 {
				mix = kb
			}
			for x, q := range in[1].row(y) {
				out[x] += float32(q) * k[1] * mix
			}
		}
	}
	if v.contexts.dcCount == 1 {
		for _, c := range m.channels {
			c.release()
		}
		return
	}
	above := func(limits []int32, v int32) (n int) {
		for _, l := range limits {
			if v > l {
				n++
			}
		}
		return n
	}
	l := &v.contexts.dcLimits
	for y := range bh {
		row := v.dcContext[(y0+y)*v.bw+x0:][:bw]
		qx, qy, qb := in[0].row(y>>h.vs[0]), in[1].row(y>>h.vs[1]), in[2].row(y>>h.vs[2])
		for x := range row {
			i := above(l[0], qx[x>>h.hs[0]])*(len(l[2])+1) + above(l[2], qb[x>>h.hs[2]])
			row[x] = uint8(i*(len(l[1])+1) + above(l[1], qy[x>>h.hs[1]]))
		}
	}
	for _, c := range m.channels {
		c.release()
	}
}

// decodeBlockInfo reads the transform and quantizer of each block.
func (f *frame) decodeBlockInfo(r *bitReader, g int, sc *modularScratch) {
	v := f.lossy
	x0, y0, bw, bh := f.dcBlocks(g)
	count := int(r.bits(log2ceil(bw*bh))) + 1
	tw, th := ceilDiv(bw, tileBlocks), ceilDiv(bh, tileBlocks)
	m := modular{depth: f.info.Depth.Bits, workers: 1, channels: []*channel{
		newChannel(tw, th, 3, 3), newChannel(tw, th, 3, 3), newChannel(count, 2, 0, 0), newChannel(bw, bh, 0, 0),
	}}
	m.decode(r, f.tree, 1+2*f.header.dcGroups()+g, sc)
	for y := range th {
		i := (y0/tileBlocks+y)*v.tw + x0/tileBlocks
		for x, k := range m.channels[0].row(y) {
			v.tilesX[i+x] = int8(clampInt(int(k), -128, 127))
		}
		for x, k := range m.channels[1].row(y) {
			v.tilesB[i+x] = int8(clampInt(int(k), -128, 127))
		}
	}
	kinds, quants := m.channels[2].row(0), m.channels[2].row(1)
	next := 0
	for y := range bh {
		at := (y0+y)*v.bw + x0
		sharp := m.channels[3].row(y)
		for x := range bw {
			if uint32(sharp[x]) > 7 {
				fail("bad filter strength")
			}
			v.sharp[at+x] = uint8(sharp[x])
			if v.kinds[at+x] != notCovered {
				continue
			}
			if next >= count || uint32(kinds[next]) >= numTransforms {
				fail("bad transform")
			}
			k := uint8(kinds[next])
			w, h := 1<<shapes[k].lw, 1<<shapes[k].lh
			if x&31+w > 32 || y&31+h > 32 || x+w > bw || y+h > bh {
				fail("transform out of bounds")
			}
			q := uint8(clampInt(int(quants[next]), 0, 255))
			next++
			for i := range h {
				for j := range w {
					v.kinds[at+i*v.bw+x+j] = k
					v.quant[at+i*v.bw+x+j] = q
				}
			}
			v.kinds[at+x] = k | blockStart
		}
	}
}

// smoothDC hides steps in the averages where that stays within what the
// quantizer allows.
func (f *frame) smoothDC() {
	v, h := f.lossy, f.header
	if h.hsMax != 0 || h.vsMax != 0 {
		fail("smoothing of subsampled color")
	}
	if v.bw <= 2 || v.bh <= 2 {
		return
	}
	const (
		side   = 0.20345139757231578
		corner = 0.0334829185968739
		center = 1 - 4*(side+corner)
	)
	var inv [3]float32
	var out [3]plane
	for c := range inv {
		inv[c] = 1 / (f.dcFactors[c] * v.quantDC)
		out[c] = newPlane(v.bw, v.bh)
		copy(out[c].row(0), v.dc[c].row(0))
		copy(out[c].row(v.bh-1), v.dc[c].row(v.bh-1))
	}
	f.rows(v.bh-2, func(lo, hi int) {
		for y := lo + 1; y < hi+1; y++ {
			var up, mid, down, o [3][]float32
			for c := range up {
				up[c], mid[c], down[c], o[c] = v.dc[c].row(y-1), v.dc[c].row(y), v.dc[c].row(y+1), out[c].row(y)
				o[c][0], o[c][v.bw-1] = mid[c][0], mid[c][v.bw-1]
			}
			for x := 1; x < v.bw-1; x++ {
				gap := float32(0.5)
				var d [3]float32
				for c := range d {
					a, m, b := (*[3]float32)(up[c][x-1:]), (*[3]float32)(mid[c][x-1:]), (*[3]float32)(down[c][x-1:])
					d[c] = (a[0]+a[2]+b[0]+b[2])*corner + (a[1]+m[0]+m[2]+b[1])*side + m[1]*center - m[1]
					gap = max(gap, abs(d[c]*inv[c]))
				}
				k := max(3-4*gap, 0)
				for c := range d {
					o[c][x] = mid[c][x] + d[c]*k
				}
			}
		}
	})
	for c := range v.dc {
		v.dc[c].release()
	}
	v.dc = out
}

func abs(v float32) float32 {
	return math.Float32frombits(math.Float32bits(v) &^ (1 << 31))
}

// readACHeader reads the quantizer tables, coefficient orders and codes.
func (f *frame) readACHeader(r *bitReader) {
	v := f.lossy
	f.readQuantTables(r)
	v.histogram = int(r.bits(log2ceil(f.header.groups()))) + 1
	n := v.histogram * v.contexts.contexts()
	v.passes = make([]acPass, f.header.passes)
	for i := range v.passes {
		p := &v.passes[i]
		used := r.u32(val(0x5f), val(0x13), val(0), wide(numOrders))
		var s *symbols
		if used != 0 {
			s = newSymbols(readCode(r, 8, true), r, 0)
		}
		for o, size := range orderSizes {
			if used>>o&1 == 0 {
				continue
			}
			low := 1 << (size[0] + size[1])
			for c := range 3 {
				list := readPermutation(r, s, low*64, low)
				natural := naturalOrder[o]()
				for k, i := range list {
					list[k] = natural[i]
				}
				p.orders[o][c] = list
			}
		}
		if used != 0 {
			s.finish(r)
		}
		p.code = readCode(r, n, true)
		// Broken streams reach a little further than the contexts.
		p.code.clusters = append(p.code.clusters, make([]uint8, 16)...)
	}
}

func (p *acPass) order(o uint8, c int) []uint32 {
	if l := p.orders[o][c]; l != nil {
		return l
	}
	return naturalOrder[o]()
}

type groupScratch struct {
	modular  modularScratch
	dct      dctScratch
	block    [3][]float32
	ints     []int32
	nonzeros [][3][32 * 32]uint8
	streams  []symbols
	bases    []int
	alphaRow []int32
}

func (s *groupScratch) init(passes int) {
	if s.block[0] == nil {
		b := make([]float32, 4*1024*64)
		const n = 1024 * 64
		s.block = [3][]float32{b[:n:n], b[n : 2*n : 2*n], b[2*n : 3*n : 3*n]}
		s.dct.mid = b[3*n:]
	}
	if len(s.nonzeros) < passes {
		s.nonzeros = make([][3][32 * 32]uint8, passes)
		s.streams = make([]symbols, passes)
		s.bases = make([]int, passes)
		if passes > 1 && s.ints == nil {
			s.ints = make([]int32, 1024*64)
		}
	}
}

func addScaledScalar(d, s []float32, k float32) {
	s = s[:len(d)]
	for i := range d {
		d[i] += s[i] * k
	}
}

// decodeAC decodes the coefficients of a group and puts its pixels in place.
func (f *frame) decodeAC(rs []*bitReader, g int, s *groupScratch) {
	v, h := f.lossy, f.header
	s.init(len(rs))
	for i, r := range rs {
		k := int(r.bits(log2ceil(v.histogram)))
		if k >= v.histogram {
			fail("bad histogram")
		}
		s.bases[i] = k * v.contexts.contexts()
		s.streams[i].start(v.passes[i].code, r, 0)
		s.nonzeros[i] = [3][32 * 32]uint8{}
	}
	n := h.groupDim / 8
	x0, y0 := g%h.gx*n, g/h.gx*n
	bw, bh := min(h.bw-x0, n), min(h.bh-y0, n)
	for by := range bh {
		for bx := range bw {
			at := (y0+by)*v.bw + x0 + bx
			if kind := v.kinds[at]; kind != notCovered && kind&blockStart != 0 {
				f.decodeBlock(rs, s, int(kind&^blockStart), at, x0, y0, bx, by)
			}
		}
		for i := range rs {
			rs[i].check()
		}
	}
	for i := range rs {
		s.streams[i].finish(rs[i])
	}
}

func (f *frame) decodeBlock(rs []*bitReader, s *groupScratch, kind, at, x0, y0, bx, by int) {
	v, h := f.lossy, f.header
	sh := shapes[kind]
	lw, lh := uint(sh.lw), uint(sh.lh)
	w, ht := 1<<lw, 1<<lh
	low, lgLow := w*ht, lw+lh
	size := low * 64
	quant := uint32(v.quant[at]) + 1
	step := v.scale / float32(quant)
	steps := [3]float32{step * v.stepX, step, step * v.stepB}
	table := f.table(sh.quant)
	var any [3]bool
	subsampled := h.hsMax != 0 || h.vsMax != 0
	for _, c := range [3]int{1, 0, 2} {
		sx, sy := bx>>h.hs[c], by>>h.vs[c]
		if subsampled && (sx<<h.hs[c] != bx || sy<<h.vs[c] != by) {
			continue
		}
		set := v.contexts.of(int(v.dcContext[at]), quant, int(sh.order), c)
		coefs := s.block[c][:size]
		total := 0
		for i, r := range rs {
			p, st := &v.passes[i], &s.streams[i]
			nz := &s.nonzeros[i][c]
			predicted := 32
			switch {
			case sx > 0 && sy > 0:
				predicted = (int(nz[(sy-1)*32+sx]) + int(nz[sy*32+sx-1]) + 1) / 2
			case sx > 0:
				predicted = int(nz[sy*32+sx-1])
			case sy > 0:
				predicted = int(nz[(sy-1)*32+sx])
			}
			left := int(st.read(r, s.bases[i]+v.contexts.nonzeros(predicted, set)))
			if left > size-low {
				fail("too many coefficients")
			}
			mean := uint8(shiftUp(left, lgLow))
			for y := range ht {
				row := nz[(sy+y)*32+sx:][:w]
				for x := range row {
					row[x] = mean
				}
			}
			if left == 0 {
				continue
			}
			if total == 0 {
				if len(rs) == 1 {
					clear(coefs)
				} else {
					clear(s.ints[:size])
				}
			}
			total += left
			clusters := p.code.clusters[s.bases[i]+v.contexts.count*nonzeroGroups+densityContexts*set:]
			order := p.order(sh.order, c)[:size]
			if len(rs) == 1 {
				st.coefficients(r, clusters, order, coefs, table[c], steps[c], &v.bias, c, left, low, lgLow)
				continue
			}
			shift := uint(0)
			if i < len(h.passShift) {
				shift = h.passShift[i]
			}
			st.passCoefficients(r, clusters, order, s.ints, shift, left, low, lgLow)
		}
		any[c] = total > 0
		if total > 0 && len(rs) > 1 {
			t, k, b, near := table[c][:size], steps[c], v.bias[3], v.bias[c]
			for i, q := range s.ints[:size] {
				d := float32(0)
				switch {
				case q == 1:
					d = near
				case q == -1:
					d = -near
				case q != 0:
					d = float32(q) - b/float32(q)
				}
				coefs[i] = d * t[i] * k
			}
		}
	}
	if any[1] {
		t := (y0+by)/tileBlocks*v.tw + (x0+bx)/tileBlocks
		for _, c := range [2]int{0, 2} {
			k := v.color.x(int32(v.tilesX[t]))
			if c == 2 {
				k = v.color.b(int32(v.tilesB[t]))
			}
			if k == 0 {
				continue
			}
			if !any[c] {
				clear(s.block[c][:size])
				any[c] = true
			}
			addScaled(s.block[c][:size], s.block[1][:size], k)
		}
	}
	for c := range 3 {
		sx, sy := (x0+bx)>>h.hs[c], (y0+by)>>h.vs[c]
		if subsampled {
			if sx<<h.hs[c] != x0+bx || sy<<h.vs[c] != y0+by {
				continue
			}
			if sx+w > v.dc[c].w || sy+ht > v.dc[c].h {
				fail("transform out of bounds")
			}
		}
		dc := v.dc[c].pix[sy*v.dc[c].stride+sx:]
		p := &f.color[c]
		out := p.pix[sy*8*p.stride+sx*8:]
		co := s.block[c][:size]
		if !any[c] {
			if low == 1 {
				for y := range 8 {
					row := rows8(out, y*p.stride)
					for x := range row {
						row[x] = dc[0]
					}
				}
				continue
			}
			clear(co)
		}
		switch {
		case kind == dct8x8:
			co[0] = dc[0] * 8
			s.dct.block8(co, out, p.stride)
		case low > 1:
			s.dct.lowCoefficients(co, lw, lh, dc, v.dc[c].stride)
			s.dct.blockToPixels(co, lw, lh, out, p.stride)
		default:
			co[0] = dc[0]
			switch kind {
			case dct4x4:
				co[0] *= 4
			case dct4x8, dct8x4:
				co[0] *= 4 * math.Sqrt2
			}
			s.dct.special(kind, co, out, p.stride)
		}
	}
}

// coefficients decodes and scales the coefficients of a block, of which left
// are not zero.
func (st *symbols) coefficients(r *bitReader, clusters []uint8, order []uint32, out, table []float32, step float32, bias *[4]float32, c, left, low int, lgLow uint) {
	prev := 1
	if left > len(order)/16 {
		prev = 0
	}
	near, far := bias[c], bias[3]
	table = table[:len(out)]
	round := 1<<lgLow - 1
	for k := low; k < len(order) && left > 0; k++ {
		ctx := (int(leftContext[(left+round)>>lgLow&63])+int(positionContext[k>>lgLow&63]))*2 + prev
		q := st.readCluster(r, clusters[ctx])
		if prev = 0; q == 0 {
			continue
		}
		prev = 1
		left--
		d := near
		if q > 2 {
			d = float32((q + 1) >> 1)
			d -= far / d
		}
		if q&1 != 0 {
			d = -d
		}
		i := order[k]
		out[i] = d * table[i] * step
	}
	if left > 0 {
		fail("bad coefficients")
	}
}

func (st *symbols) passCoefficients(r *bitReader, clusters []uint8, order []uint32, out []int32, shift uint, left, low int, lgLow uint) {
	prev := 1
	if left > len(order)/16 {
		prev = 0
	}
	round := 1<<lgLow - 1
	for k := low; k < len(order) && left > 0; k++ {
		ctx := (int(leftContext[(left+round)>>lgLow&63])+int(positionContext[k>>lgLow&63]))*2 + prev
		q := st.readCluster(r, clusters[ctx])
		if prev = 0; q != 0 {
			prev = 1
			left--
			out[order[k]] += signed(q) << shift
		}
	}
	if left > 0 {
		fail("bad coefficients")
	}
}
