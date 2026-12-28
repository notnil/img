package jxl

import (
	"math"
	"sync"

	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
)

// absorbance is the inverse of the matrix in defaultOpsin.
var absorbance = [9]float32{
	0.30, 0.622, 0.078,
	0.23, 0.692, 0.078,
	0.24342268924547819, 0.20476744424496821, 0.55180986650955360,
}

const (
	opsinBias = 0.0037930732552754493
	biasRoot  = 0.15595420054924863
)

func linearTable(bits int) []float32 {
	t := make([]float32, 1<<bits)
	for i := range t {
		v := float64(i) / float64(len(t)-1)
		if v <= 0.04045 {
			v /= 12.92
		} else {
			v = math.Pow((v+0.055)/1.055, 2.4)
		}
		t[i] = float32(v)
	}
	return t
}

var linear8 = sync.OnceValue(func() []float32 { return linearTable(8) })
var linear16 = sync.OnceValue(func() []float32 { return linearTable(16) })

// cubeRoot is for positive numbers.
func cubeRoot(x float32) float32 {
	y := math.Float32frombits(uint32(int32(float32(int32(math.Float32bits(x)))*(1.0/3))) + 0x2a514067)
	for range 2 {
		c := float32(y*y) * y
		y = y * float32(c+float32(x+x)) / float32(float32(c+c)+x)
	}
	return y
}

func toXYBScalar(r, g, b []float32) {
	m := &absorbance
	g, b = g[:len(r)], b[:len(r)]
	for i, v := range r {
		u, w := g[i], b[i]
		l := cubeRoot(float32(v*m[0])+float32(u*m[1])+float32(w*m[2])+opsinBias) - biasRoot
		n := cubeRoot(float32(v*m[3])+float32(u*m[4])+float32(w*m[5])+opsinBias) - biasRoot
		s := cubeRoot(float32(v*m[6])+float32(u*m[7])+float32(w*m[8])+opsinBias) - biasRoot
		r[i], g[i], b[i] = (l-n)*0.5, (l+n)*0.5, s
	}
}

func (e *lossyEncoder) rows(n int, fn func(lo, hi int)) {
	par.Rows(n, 1+(1<<15)/(e.h.cw+1), e.o.Workers, fn)
}

// toXYB fills the planes and repeats the last pixels to the end of the
// blocks.
func (e *lossyEncoder) toXYB(cs []*channel) {
	h := e.h
	for c := range e.color {
		e.color[c] = newPlane(h.bw*8, h.bh*8)
	}
	table := linear8()
	if e.info.Depth.Bits == 16 {
		table = linear16()
	}
	e.rows(h.ch, func(lo, hi int) {
		for y := lo; y < hi; y++ {
			var p [3][]float32
			for c := range p {
				p[c] = e.color[c].row(y)
				in := cs[min(c, e.info.colors()-1)].row(y)
				o := p[c][:len(in)]
				if len(e.extra) > 0 {
					// What cannot be seen should at least be cheap.
					last := float32(0)
					for x, a := range e.extra[0].row(y) {
						if a != 0 {
							last = table[in[x]]
						}
						o[x] = last
					}
				} else {
					for x, v := range in {
						o[x] = table[v]
					}
				}
			}
			toXYB(p[0][:h.cw], p[1][:h.cw], p[2][:h.cw])
			for c := range p {
				for x := h.cw; x < len(p[c]); x++ {
					p[c][x] = p[c][h.cw-1]
				}
			}
		}
	})
	for c := range e.color {
		for y := h.ch; y < h.bh*8; y++ {
			copy(e.color[c].row(y), e.color[c].row(h.ch-1))
		}
	}
	for _, c := range cs[:e.info.colors()] {
		c.release()
	}
}

// sharpen makes up for the smoothing of the decoder, by two steps towards
// what the smoothing turns into the image. It works in place, on bands of rows
// that take the ones next to them from a copy.
func (e *lossyEncoder) sharpen() {
	const a, b = 0.115169525, 0.061248592
	const k = 1 / (1 + 4*(a+b))
	const band, near = 64, 2
	par.Each(3, e.o.Workers, func(c int) {
		in := &e.color[c]
		w, h := in.w, in.h
		size := w + 2*pad
		for y := range h {
			extend(in.padded(y), w)
		}
		bands := ceilDiv(h, band)
		// Two rows above and two below the start of each band.
		edges := mem.Float32.Get(bands * 2 * near * size)
		edge := func(i, j int) []float32 { return edges[(i*2*near+j)*size:][:size] }
		for i := 1; i < bands; i++ {
			for j := range 2 * near {
				copy(edge(i, j), in.padded(min(i*band-near+j, h-1)))
			}
		}
		par.Each(bands, e.o.Workers, func(i int) {
			lo, hi := i*band, min((i+1)*band, h)
			from := func(y int) []float32 {
				y = min(max(y, 0), h-1)
				if y < lo {
					return edge(i, y-lo+near)
				}
				if y >= hi {
					return edge(i+1, y-hi+near)
				}
				return in.padded(y)
			}
			space := mem.Float32.Get(5 * size)
			tmp := space[4*size:]
			// The rows after the first step, which needs one more on each side.
			once := func(y int) []float32 { return space[(y&3)*size:][:size] }
			step := func(o, now, want []float32) {
				o, now, want = o[pad:][:w], now[pad:][:w], want[pad:][:w]
				for x, s := range tmp[pad:][:w] {
					o[x] = now[x] + (want[x] - s)
				}
			}
			first := func(y int) {
				if y < 0 || y >= h {
					return
				}
				m := from(y)
				smoothRow(tmp, from(y-1), m, from(y+1), w, k, a*k, b*k)
				step(once(y), m, m)
				extend(once(y), w)
			}
			first(lo - 1)
			first(lo)
			for y := lo; y < hi; y++ {
				first(y + 1)
				smoothRow(tmp, once(max(y-1, 0)), once(y), once(min(y+1, h-1)), w, k, a*k, b*k)
				o := in.padded(y)
				step(o, once(y), o)
			}
			mem.Float32.Put(space)
		})
		mem.Float32.Put(edges)
	})
}

// analysis is the space for choosing how to code a group.
type analysis struct {
	e    *lossyEncoder
	dct  dctScratch
	base [3][]float32 // coefficients of the 64 plain blocks of a tile
	try  [3][]float32
	mean [3][]float32
	done [3][]float32
	at   int
	kx   float32
	kb   float32
}

var analysisPool = sync.Pool{New: func() any {
	const n = 64 * 64
	b := make([]float32, 9*n+2*1024*64+3*1024)
	s := new(analysis)
	next := func(n int) (p []float32) {
		p, b = b[:n:n], b[n:]
		return p
	}
	for c := range 3 {
		s.base[c], s.try[c], s.done[c], s.mean[c] = next(n), next(n), next(n), next(1024)
	}
	s.dct.mid, s.dct.turned = next(1024*64), next(1024*64)
	return s
}}

func (s *analysis) group(g int) {
	h := s.e.h
	n := h.groupDim / 8
	x0, y0 := g%h.gx*n, g/h.gx*n
	bw, bh := min(n, h.bw-x0), min(n, h.bh-y0)
	for y := 0; y < bh; y += tileBlocks {
		for x := 0; x < bw; x += tileBlocks {
			s.tile(x0+x, y0+y, min(bw-x, tileBlocks), min(bh-y, tileBlocks))
		}
	}
	b := &s.e.groups[g]
	for c := range b.coefs {
		b.coefs[c] = mem.Int16.Zeroed(bw * bh * 64)
	}
	s.at = 0
	s.e.eachBlock(g, func(kind, x, y int) { s.encode(b, kind, x, y) })
}

// rate guesses the bits for a block, and adds its weighted error.
func (s *analysis) rate(kind int, quant float32, co *[3][]float32, best float32) float32 {
	sh := shapes[kind]
	inv := inverseTables[sh.quant]()
	size := sh.blocks() * 64
	step := s.e.scale / quant
	cost := float32(bitsBlock)
	for _, c := range [3]int{1, 0, 2} {
		k := step * s.e.steps[c]
		cost += rateCoefs(co[c][:size], co[1][:size], inv[c][:size], s.factor(c), 1/k, s.e.weights[c]*k*k)
		if cost > best {
			break
		}
	}
	return cost
}

// factor is how much of Y component c has.
func (s *analysis) factor(c int) float32 {
	switch c {
	case 0:
		return s.kx
	case 2:
		return s.kb
	}
	return 0
}

const (
	bitsBlock   = 12
	bitsNonzero = 1.2
	bitsRoot    = 3.4
	deadZone    = 0.42 // added before cutting off the fraction
)

// rateCoefs sums bits and errors of coefficients less k times those of Y.
func rateCoefsScalar(co, ys, inv []float32, k, scale, weight float32) float32 {
	ys, inv = ys[:len(co)], inv[:len(co)]
	var cost, dist lanes
	for i, v := range co {
		v -= float32(k * ys[i])
		a := abs(float32(float32(v*inv[i]) * scale))
		q := float32(int32(a + deadZone))
		d := float32(a-q) / inv[i]
		dist[i&7] += float32(d * d)
		if q > 0 {
			cost[i&7] += bitsNonzero + float32(bitsRoot*float32(math.Sqrt(float64(q))))
		}
	}
	var c, d float32
	for i := range cost {
		c += cost[i]
		d += dist[i]
	}
	return c + float32(d*weight)
}

// quantizeScalar writes the integers for coefficients and changes those to what
// the decoder will see. It returns whether any is not zero.
func quantizeScalar(out []int16, co, ys, inv []float32, k, scale float32, bias *[2]float32) bool {
	out, ys, inv = out[:len(co)], ys[:len(co)], inv[:len(co)]
	any := int16(0)
	for i, v := range co {
		p := float32(k * ys[i])
		v = float32(float32((v-p)*inv[i]) * scale)
		q := int32(abs(v) + deadZone)
		f := float32(q)
		r := f - bias[1]/max(f, 1)
		if q == 1 {
			r = bias[0]
		}
		if q == 0 {
			r = 0
		}
		if v < 0 {
			q, r = -q, -r
		}
		out[i] = int16(q)
		any |= int16(q)
		co[i] = p + r/float32(inv[i]*scale)
	}
	return any != 0
}

// tile chooses the transforms of up to 8 by 8 blocks and how colors follow
// from brightness.
func (s *analysis) tile(bx, by, bw, bh int) {
	e := s.e
	h := e.h
	var dc [1]float32
	for y := range bh {
		for x := range bw {
			at := (y*8 + x) * 64
			for c := range 3 {
				p := &e.color[c]
				s.dct.forward(dct8x8, p.pix[(by+y)*8*p.stride+(bx+x)*8:], p.stride, s.base[c][at:][:64], dc[:], 1)
				s.base[c][at] = 0
			}
		}
	}
	s.correlate(bx, by, bw, bh)
	for y := range bh {
		for x := range bw {
			i := (by+y)*h.bw + bx + x
			e.quant[i] = baseQuant - 1
			e.kinds[i] = dct8x8 | blockStart
			e.sharp.pix[i] = 3
		}
	}
	s.choose(bx, by, bw, bh)
}

// correlate finds the factors of Y in X and B.
func (s *analysis) correlate(bx, by, bw, bh int) {
	e := s.e
	inv := inverseTables[0]()
	fit := func(c int, base float32) int32 {
		var xy, yy float32
		for y := range bh {
			for x := range bw {
				at := (y*8 + x) * 64
				a, b, w := s.base[c][at:][:64], s.base[1][at:][:64], inv[c][:64]
				for i, v := range a {
					l := w[i] * b[i]
					xy += float32(float32((v-float32(base*b[i]))*w[i]) * l)
					yy += float32(l * l)
				}
			}
		}
		// The bias keeps noise from counting.
		k := e.scale / baseQuant * e.steps[c]
		return int32(clampInt(int(math.Round(float64(xy/(yy+float32(k*k)*0.5+1e-9)*defaultFactor))), -128, 127))
	}
	kx, kb := fit(0, 0), fit(2, 1)
	t := by/tileBlocks*e.tilesX.w + bx/tileBlocks
	e.tilesX.pix[t], e.tilesB.pix[t] = kx, kb
	s.setFactors(t)
}

func (s *analysis) setFactors(t int) {
	s.kx = float32(s.e.tilesX.pix[t]) / defaultFactor
	s.kb = 1 + float32(s.e.tilesB.pix[t])/defaultFactor
}

// choose merges and splits blocks where that costs less.
func (s *analysis) choose(bx, by, bw, bh int) {
	e := s.e
	stride := e.h.bw
	var cost [8][8]float32 // of the transforms that start in each block
	const huge = 1e30
	try := func(kind, x, y int, best float32) float32 {
		sh := shapes[kind]
		w, h := 1<<sh.lw, 1<<sh.lh
		if x+w > bw || y+h > bh {
			return huge
		}
		for c := range 3 {
			p := &e.color[c]
			s.dct.forward(kind, p.pix[(by+y)*8*p.stride+(bx+x)*8:], p.stride, s.try[c], s.mean[c], 32)
			clearLow(s.try[c], kind)
		}
		return s.rate(kind, baseQuant, &s.try, best)
	}
	set := func(kind, x, y int, c float32) {
		sh := shapes[kind]
		for i := range 1 << sh.lh {
			for j := range 1 << sh.lw {
				e.kinds[(by+y+i)*stride+bx+x+j] = uint8(kind)
				cost[y+i][x+j] = 0
			}
		}
		e.kinds[(by+y)*stride+bx+x] = uint8(kind) | blockStart
		cost[y][x] = c
	}
	for y := range bh {
		for x := range bw {
			at := (y*8 + x) * 64
			co := [3][]float32{s.base[0][at:][:64], s.base[1][at:][:64], s.base[2][at:][:64]}
			best := s.rate(dct8x8, baseQuant, &co, huge)
			cost[y][x] = best
			if e.o.Effort >= 2 && best > 60 {
				for _, k := range [...]int{dct4x8, dct8x4, dct4x4} {
					if c := try(k, x, y, best); c < best {
						best = c
						set(k, x, y, c)
					}
				}
			}
		}
	}
	sum := func(x, y, w, h int) (t float32) {
		for i := y; i < min(y+h, bh); i++ {
			for j := x; j < min(x+w, bw); j++ {
				t += cost[i][j]
			}
		}
		return t
	}
	merge := func(x, y, n, whole, tall, wide int) {
		// Halves: two tall blocks next to each other, or two wide ones.
		now := sum(x, y, n, n)
		var a, b, c, d, all float32 = huge, huge, huge, huge, huge
		if tall >= 0 {
			la, lb := sum(x, y, n/2, n), sum(x+n/2, y, n/2, n)
			a, b = min(try(tall, x, y, la), la), min(try(tall, x+n/2, y, lb), lb)
			lc, ld := sum(x, y, n, n/2), sum(x, y+n/2, n, n/2)
			c, d = min(try(wide, x, y, lc), lc), min(try(wide, x, y+n/2, ld), ld)
			all = try(whole, x, y, min(now, a+b, c+d))
			switch m := min(a+b, c+d, all); {
			case m >= now:
			case m == all:
				set(whole, x, y, all)
			case m == a+b:
				if a < la {
					set(tall, x, y, a)
				}
				if b < lb {
					set(tall, x+n/2, y, b)
				}
			default:
				if c < lc {
					set(wide, x, y, c)
				}
				if d < ld {
					set(wide, x, y+n/2, d)
				}
			}
			return
		}
		if all = try(whole, x, y, now); all < now {
			set(whole, x, y, all)
		}
	}
	for y := 0; y < bh; y += 2 {
		for x := 0; x < bw; x += 2 {
			merge(x, y, 2, dct16x16, dct16x8, dct8x16)
		}
	}
	for y := 0; y < bh; y += 4 {
		for x := 0; x < bw; x += 4 {
			merge(x, y, 4, dct32x32, dct32x16, dct16x32)
		}
	}
	if bw == 8 && bh == 8 {
		merge(0, 0, 8, dct64x64, -1, -1)
	}
}

// clearLow removes the coefficients that follow from averages.
func clearLow(co []float32, kind int) {
	sh := shapes[kind]
	long, short := 1<<max(sh.lw, sh.lh), 1<<min(sh.lw, sh.lh)
	for y := range short {
		clear(co[y*long*8:][:long])
	}
}

var decodedBias = [3][2]float32{
	{defaultOpsin.quant[0], defaultOpsin.quant[3]},
	{defaultOpsin.quant[1], defaultOpsin.quant[3]},
	{defaultOpsin.quant[2], defaultOpsin.quant[3]},
}

// encode quantizes a block.
func (s *analysis) encode(b *groupBlocks, kind, x, y int) {
	e := s.e
	h := e.h
	sh := shapes[kind]
	size := sh.blocks() * 64
	for c := range 3 {
		p := &e.color[c]
		s.dct.forward(kind, p.pix[y*8*p.stride+x*8:], p.stride, s.try[c], s.mean[c], 32)
		clearLow(s.try[c], kind)
	}
	quant := float32(e.quant[y*h.bw+x]) + 1
	step := e.scale / quant
	inv := inverseTables[sh.quant]()
	s.setFactors(y/tileBlocks*e.tilesX.w + x/tileBlocks)
	for _, c := range [3]int{1, 0, 2} {
		quantize(b.coefs[c][s.at:][:size], s.try[c][:size], s.try[1][:size], inv[c][:size], s.factor(c), 1/(step*e.steps[c]), &decodedBias[c])
	}
	s.at += size
	f := [3]float32{e.quantDC / 4096, e.quantDC / 512, e.quantDC / 256}
	round := func(v float32) int32 { return int32(math.Floor(float64(v) + 0.5)) }
	for i := range 1 << sh.lh {
		for j := range 1 << sh.lw {
			at := (y+i)*h.bw + x + j
			k := i*32 + j
			q := round(s.mean[1][k] / f[1])
			e.dc[0].pix[at] = q
			e.dc[1].pix[at] = round(s.mean[0][k] / f[0])
			e.dc[2].pix[at] = round((s.mean[2][k] - float32(q)*f[1]) / f[2])
		}
	}
}
