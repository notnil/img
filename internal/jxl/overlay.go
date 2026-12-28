package jxl

import (
	"math"
	"slices"
)

// The ways that a patch combines with what lies below. The later ones come in
// pairs, with the patch above or below.
const (
	patchNone = iota
	patchReplace
	patchAdd
	patchMultiply
	patchOver
	patchUnder
	patchWeightedAdd
	patchWeightedAddUnder
	numPatchModes
)

type patchBlend struct {
	mode, alpha int
	clamp       bool
}

type patch struct {
	from         *canvas
	x0, y0, w, h int // in the reference
	x, y         int
	blends       []patchBlend // of the colors and each extra channel
}

func (f *frame) readPatches(r *bitReader) {
	h, extra := f.header, len(f.info.Extra)
	xsize, ysize := h.cw, h.ch
	if !h.modular {
		xsize, ysize = h.bw*8, h.bh*8
	}
	s := newSymbols(readCode(r, 10, true), r, 0)
	limit := 1024 + xsize*ysize/4
	n := int(s.read(r, 0))
	if n > limit {
		fail("too many patches")
	}
	for range n {
		ref := s.read(r, 1)
		if ref > 3 {
			fail("bad patch")
		}
		p := patch{from: f.before[ref]}
		p.x0, p.y0 = int(s.read(r, 3)), int(s.read(r, 3))
		p.w, p.h = int(s.read(r, 2))+1, int(s.read(r, 2))+1
		if p.from == nil || p.x0+p.w > p.from.w || p.y0+p.h > p.from.h {
			fail("patch outside of its source")
		}
		count := int(s.read(r, 7)) + 1
		if len(f.patches)+count > 4*limit {
			fail("too many patches")
		}
		for i := range count {
			if i == 0 {
				p.x, p.y = int(s.read(r, 4)), int(s.read(r, 4))
			} else {
				p.x += int(s.readSigned(r, 6))
				p.y += int(s.readSigned(r, 6))
			}
			if p.x < 0 || p.y < 0 || p.x+p.w > xsize || p.y+p.h > ysize {
				fail("patch out of bounds")
			}
			p.blends = make([]patchBlend, 1+extra)
			for k := range p.blends {
				b := &p.blends[k]
				if b.mode = int(min(s.read(r, 5), 255)); b.mode >= numPatchModes {
					fail("bad patch")
				}
				if b.mode >= patchOver && extra > 1 {
					if b.alpha = int(s.read(r, 8)); b.alpha >= extra {
						fail("bad patch")
					}
				}
				if b.mode >= patchMultiply {
					b.clamp = s.read(r, 9) != 0
				}
			}
			r.check()
			f.patches = append(f.patches, p)
		}
	}
	s.finish(r)
}

func clamped(v float32, clamp bool) float32 {
	if clamp {
		return min(max(v, 0), 1)
	}
	return v
}

// blender combines rows of pixels with alpha.
type blender struct {
	colors int
	extra  []Extra
	old    [][]float32
}

func unionAlpha(a, b float32) (sum, inverse float32) {
	sum = 1 - (1-a)*(1-b)
	if sum > 0 {
		inverse = 1 / sum
	}
	return sum, inverse
}

// blend draws the row fg on bg, both of n pixels for every channel.
func (b *blender) blend(bg, fg [][]float32, n int, modes []patchBlend) {
	b.old = b.old[:0]
	var old [][]float32
	for i := range b.extra {
		row := bg[b.colors+i][:n]
		if modes[0].mode >= patchOver || slices.ContainsFunc(modes[1:], func(m patchBlend) bool { return m.mode >= patchOver }) {
			row = slices.Clone(row)
		}
		old = append(old, row)
	}
	for i := range b.extra {
		m := modes[1+i]
		out, in := bg[b.colors+i][:n], fg[b.colors+i][:n]
		b.channel(out, in, old, fg[b.colors:], m, i, false)
	}
	m := modes[0]
	hasAlpha := slices.ContainsFunc(b.extra, func(e Extra) bool { return e.Kind == ExtraAlpha })
	if m.mode >= patchOver && !hasAlpha {
		switch m.mode {
		case patchOver:
			m.mode = patchReplace
		case patchUnder:
			return
		default:
			m.mode = patchAdd
		}
	}
	for c := range b.colors {
		b.channel(bg[c][:n], fg[c][:n], old, fg[b.colors:], m, -1, false)
	}
	if m.mode == patchOver || m.mode == patchUnder {
		// The colors also set the alpha.
		b.channel(bg[b.colors+m.alpha][:n], fg[b.colors+m.alpha][:n], old, fg[b.colors:], m, m.alpha, true)
	}
}

// channel blends extra channel i, or a color when i is negative.
func (b *blender) channel(out, in []float32, old, fg [][]float32, m patchBlend, i int, again bool) {
	in = in[:len(out)]
	switch m.mode {
	case patchReplace:
		copy(out, in)
	case patchAdd:
		for x, v := range in {
			out[x] += v
		}
	case patchMultiply:
		for x, v := range in {
			out[x] *= clamped(v, m.clamp)
		}
	case patchOver, patchUnder:
		// What lies on top, and its alpha.
		top, ta, low, la := in, fg[m.alpha][:len(out)], out, old[m.alpha][:len(out)]
		if again || i == m.alpha {
			low = la
		}
		if m.mode == patchUnder {
			top, ta, low, la = low, la, top, ta
		}
		premultiplied := b.extra[m.alpha].Premultiplied
		for x := range out {
			a := clamped(ta[x], m.clamp)
			switch {
			case i == m.alpha:
				out[x] = 1 - (1-a)*(1-la[x])
			case premultiplied:
				out[x] = top[x] + low[x]*(1-a)
			default:
				_, k := unionAlpha(a, la[x])
				out[x] = (top[x]*a + low[x]*la[x]*(1-a)) * k
			}
		}
	case patchWeightedAdd:
		if i != m.alpha {
			for x, v := range in {
				out[x] += v * clamped(fg[m.alpha][x], m.clamp)
			}
		}
	case patchWeightedAddUnder:
		if i == m.alpha {
			copy(out, in)
			break
		}
		for x, v := range in {
			out[x] = v + out[x]*clamped(old[m.alpha][x], m.clamp)
		}
	}
}

// drawPatches draws the parts of the patches that lie on row y. rows have no
// padding.
func (f *frame) drawPatches(rows [][]float32, y int) {
	b := blender{colors: len(rows) - len(f.info.Extra), extra: f.info.Extra}
	bg, fg := make([][]float32, len(rows)), make([][]float32, len(rows))
	for i := range f.patches {
		p := &f.patches[i]
		n := min(p.w, f.header.cw-p.x)
		if y < p.y || y >= p.y+p.h || n <= 0 {
			continue
		}
		for c := range rows {
			bg[c] = rows[c][p.x:]
			fg[c] = p.from.planes[c].row(p.y0 + y - p.y)[p.x0:]
		}
		b.blend(bg, fg, n, p.blends)
	}
}

type point struct{ x, y float32 }

func (p point) add(q point) point            { return point{p.x + q.x, p.y + q.y} }
func (p point) sub(q point) point            { return point{p.x - q.x, p.y - q.y} }
func (p point) mul(k float32) point          { return point{p.x * k, p.y * k} }
func (p point) mix(q point, t float32) point { return p.add(q.sub(p).mul(t)) }
func (p point) length() float32 {
	return float32(math.Hypot(float64(p.x), float64(p.y)))
}

type quantSpline struct {
	points [][2]int
	dct    [4][32]int32 // of X, Y, B and the width
}

// splineDot is a blurry dot. Splines are drawn as many of them.
type splineDot struct {
	x, y     float32
	reach    float32
	invSigma float32
	strength float32
	color    [3]float32
}

const splineSide = 1 << 23

func (f *frame) readSplines(r *bitReader) (list []quantSpline, adjust int32) {
	s := newSymbols(readCode(r, 6, true), r, 0)
	n := int(s.read(r, 2)) + 1
	limit := min(1<<20, f.header.w*f.header.h/2)
	if n > limit {
		fail("too many splines")
	}
	list = make([]quantSpline, n)
	x, y := 0, 0
	for i := range list {
		ux, uy := s.read(r, 1), s.read(r, 1)
		if i == 0 {
			x, y = int(ux), int(uy)
		} else {
			x += int(signed(ux))
			y += int(signed(uy))
		}
		if max(x, -x, y, -y) >= splineSide {
			fail("bad spline")
		}
		list[i].points = [][2]int{{x, y}}
		r.check()
	}
	adjust = s.readSigned(r, 0)
	total := 0
	for i := range list {
		q := &list[i]
		k := int(s.read(r, 3))
		if total += k; total > limit {
			fail("too many splines")
		}
		var d [2]int
		at := q.points[0]
		for range k {
			for i := range d {
				d[i] += int(s.readSigned(r, 4))
				at[i] += d[i]
				if max(d[i], -d[i], at[i], -at[i]) >= splineSide {
					fail("bad spline")
				}
			}
			if d == [2]int{} {
				fail("bad spline")
			}
			q.points = append(q.points, at)
		}
		for c := range q.dct {
			for i := range q.dct[c] {
				q.dct[c][i] = s.readSigned(r, 5)
			}
		}
		r.check()
	}
	s.finish(r)
	return list, adjust
}

// layoutSplines turns splines into dots, sorted into rows.
func (f *frame) layoutSplines(list []quantSpline, adjust int32) {
	cw, ch := f.header.cw, f.header.ch
	color := correlation{factor: defaultFactor, baseB: 1}
	if f.lossy != nil {
		color = f.lossy.color
	}
	kx, kb := color.x(color.dcX), color.b(color.dcB)
	inverse := 1 / (1 + float32(adjust)/8)
	if adjust < 0 {
		inverse = 1 - float32(adjust)/8
	}
	// Bounds the work: the length of all splines times the reach of each dot.
	budget := min(float64(cw)*float64(ch)*1024+1<<32, 1<<36)
	f.dots = make([][]splineDot, ch)
	for _, q := range list {
		var dct [4][32]float32
		for c, k := range [4]float32{0.0042, 0.075, 0.07, 0.3333} {
			for i, v := range q.dct[c] {
				dct[c][i] = float32(v) * k * inverse
			}
			dct[c][0] *= math.Sqrt2 / 2
		}
		for i, v := range dct[1] {
			dct[0][i] += kx * v
			dct[2][i] += kb * v
		}
		pts := make([]point, len(q.points))
		length := 0.0
		for i, p := range q.points {
			pts[i] = point{float32(p[0]), float32(p[1])}
			if i > 0 {
				length += float64(pts[i].sub(pts[i-1]).length())
			}
		}
		if budget -= length * 16; budget < 0 {
			fail("splines too long")
		}
		dots, steps := evenly(smoothCurve(pts))
		total := float32(len(dots)-2) + steps[len(steps)-1]
		if total <= 0 {
			continue
		}
		for i, p := range dots {
			t := 31 * min(float32(i)/total, 1)
			var v [4]float32
			for k := range 32 {
				cos := float32(math.Sqrt2 * math.Cos(math.Pi/32*float64(k)*(float64(t)+0.5)))
				for c := range v {
					v[c] += dct[c][k] * cos
				}
			}
			sigma, strength := v[3], steps[i]
			if s := 1 / sigma; sigma == 0 || s-s != 0 || sigma-sigma != 0 {
				continue
			}
			top := 0.01 * strength
			for _, c := range v[:3] {
				top = max(top, abs(c*strength))
			}
			d := splineDot{x: p.x, y: p.y, invSigma: 1 / sigma, strength: 0.25 * sigma * strength, color: [3]float32(v[:3])}
			d.reach = float32(math.Sqrt(-2 * float64(sigma) * float64(sigma) * (math.Log(0.1)*3 - math.Log(float64(top)))))
			if d.reach != d.reach || d.reach > 1<<24 {
				continue
			}
			y0 := max(int(math.Round(float64(d.y-d.reach))), 0)
			y1 := min(int(math.Round(float64(d.y+d.reach))), ch-1)
			for y := y0; y <= y1; y++ {
				f.dots[y] = append(f.dots[y], d)
			}
			if budget -= float64(max(y1-y0, 0)) * float64(min(2*d.reach, float32(cw))+1); budget < 0 {
				fail("splines too long")
			}
		}
	}
}

// smoothCurve is a centripetal Catmull-Rom spline through the points.
func smoothCurve(points []point) []point {
	n := len(points)
	if n == 1 {
		return points
	}
	const steps = 16
	ext := append([]point{points[0].add(points[0].sub(points[1]))}, points...)
	ext = append(ext, points[n-1].add(points[n-1].sub(points[n-2])))
	var out []point
	for i := range n - 1 {
		p := ext[i:][:4]
		var d, t [4]float32
		for k := range 3 {
			d[k] = float32(math.Sqrt(float64(p[k+1].sub(p[k]).length())))
			t[k+1] = t[k] + d[k]
		}
		out = append(out, p[1])
		for s := 1; s < steps; s++ {
			at := d[0] + float32(s)/steps*d[1]
			var a [3]point
			for k := range a {
				a[k] = p[k].mix(p[k+1], (at-t[k])/d[k])
			}
			var b [2]point
			for k := range b {
				b[k] = a[k].mix(a[k+1], (at-t[k])/(d[k]+d[k+1]))
			}
			out = append(out, b[0].mix(b[1], (at-t[1])/d[1]))
		}
	}
	return append(out, points[n-1])
}

// evenly places points one pixel apart on a line. The last step is shorter.
func evenly(points []point) ([]point, []float32) {
	out, steps := []point{points[0]}, []float32{1}
	gone := float32(0)
	for i, p := range points[1:] {
		at := points[i]
		d := p.sub(at)
		length := d.length()
		step := d.mul(1 / length)
		if gone+length >= 1 {
			at = at.add(step.mul(1 - gone))
			out, steps = append(out, at), append(steps, 1)
			gone--
		}
		for gone += length; gone >= 1; gone-- {
			at = at.add(step)
			out, steps = append(out, at), append(steps, 1)
		}
	}
	return append(out, points[len(points)-1]), append(steps, gone)
}

func smoothErf(x float32) float32 {
	a := abs(x)
	d := (((a*7.77394369e-02+2.05260015e-04)*a+2.32120216e-01)*a+2.77820801e-01)*a + 1
	d *= d
	d = 1 - 1/(d*d)
	if x < 0 {
		return -d
	}
	return d
}

func (f *frame) drawDots(rows [][]float32, y int) {
	for i := range f.dots[y] {
		d := &f.dots[y][i]
		x0 := max(0, int(math.Round(float64(d.x-d.reach))))
		x1 := min(f.header.cw, int(math.Round(float64(d.x+d.reach)))+1)
		dy := float32(y) - d.y
		for x := x0; x < x1; x++ {
			dx := float32(x) - d.x
			r := float32(math.Sqrt(float64(dx*dx+dy*dy))) * 0.5
			const e = 0.35355338
			k := smoothErf((r+e)*d.invSigma) - smoothErf((r-e)*d.invSigma)
			k *= k * d.strength
			for c := range 3 {
				rows[c][x] += d.color[c] * k
			}
		}
	}
}
