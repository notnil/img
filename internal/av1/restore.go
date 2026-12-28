package av1

import (
	"sync"

	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
)

const (
	lrPad    = 3
	lrMaxW   = 256 + 128
	lrStride = lrMaxW + 16
)

type lrScratch struct {
	src  []uint16 // a stripe with a border of three samples
	mid  [70 * lrStride]uint16
	a, b [2][3][lrStride]int32
	t    [2][lrStride]int32
	sum  [2][lrStride]int32
}

var lrScratches = sync.Pool{New: func() any { return new(lrScratch) }}

type lrPlane struct {
	units      []lrParams
	rows, cols int
}

// stripeEdges keeps the lines around the stripes that restorePlane works on,
// two above and two below each, as they are before CDEF.
func (d *decoder) stripeEdges(pl *[3]Plane) (edges [3][]uint16) {
	for p := range pl {
		if d.h.lrType[p] == restoreNone {
			continue
		}
		from, sy := &pl[p], subOf(p, d.sy)
		n, w := (from.H<<sy+8+63)>>6, from.W
		edges[p] = mem.Uint16.Get(4 * n * w)
		for i := range n {
			for j, y := range [4]int{(i*64-8)>>sy - 2, (i*64-8)>>sy - 1, (i*64 + 56) >> sy, (i*64+56)>>sy + 1} {
				copy(edges[p][(4*i+j)*w:][:w], from.Pix[min(max(y, 0), from.H-1)*from.Stride:])
			}
		}
	}
	return
}

// restorePlane filters a plane. Lines just outside a stripe of 64 luma lines
// come from edges, see stripeEdges.
func (d *decoder) restorePlane(p int, pl *Plane, edges []uint16) {
	sy := 0
	if p > 0 {
		sy = d.sy
	}
	h := pl.H
	n := (h<<sy + 8 + 63) >> 6
	par.Rows(n, 1, d.workers, func(lo, hi int) {
		s := lrScratches.Get().(*lrScratch)
		defer lrScratches.Put(s)
		st := pl.W + 2*lrPad + 16
		s.src = mem.Uint16.Get(st * (64 + 2*lrPad))
		defer mem.Uint16.Put(s.src)
		for i := lo; i < hi; i++ {
			y0, y1 := max(0, i*64-8)>>sy, min(h, (i*64+56)>>sy)
			if y0 < y1 {
				d.restoreStripe(p, pl, edges[4*i*pl.W:], y0, y1, (i*64+56)>>sy, s, st)
			}
		}
	})
}

func (d *decoder) restoreStripe(p int, dst *Plane, edges []uint16, y0, y1, end int, s *lrScratch, st int) {
	sy := 0
	if p > 0 {
		sy = d.sy
	}
	g := &d.lr[p]
	u := d.h.lrUnit[p]
	row := g.units[min((y0+8>>sy)>>u, g.rows-1)*g.cols:][:g.cols]
	w, h := dst.W, dst.H
	any := false
	for i := range row {
		any = any || row[i].typ != restoreNone
	}
	if !any {
		return
	}
	for y := y0 - lrPad; y < y1+lrPad; y++ {
		k := min(max(y, 0), h-1)
		var from []uint16
		switch {
		case k < y0:
			from = edges[(max(k, y0-2)-y0+2)*w:]
		case k >= end:
			from = edges[(min(k, end+1)-end+2)*w:]
		default:
			from = dst.Pix[k*dst.Stride:]
		}
		line := s.src[(y-y0+lrPad)*st:][:w+2*lrPad]
		copy(line[lrPad:], from[:w])
		for i := range lrPad {
			line[i], line[w+lrPad+i] = line[lrPad], line[w+lrPad-1]
		}
	}
	size := 1 << u
	for i := range row {
		x0, x1 := i*size, (i+1)*size
		if i == len(row)-1 {
			x1 = w
		}
		out := dst.Pix[y0*dst.Stride+x0:]
		in := s.src[x0:]
		switch row[i].typ {
		case restoreWiener:
			d.wiener(out, dst.Stride, in, st, x1-x0, y1-y0, &row[i], s)
		case restoreSgrproj:
			d.selfGuided(out, dst.Stride, in, st, x1-x0, y1-y0, &row[i], s)
		default:
			for y := range y1 - y0 {
				copy(out[y*dst.Stride:][:x1-x0], in[(y+lrPad)*st+lrPad:])
			}
		}
	}
}

// wiener applies a separable seven tap filter. src starts three rows above and
// three samples left of the unit.
func (d *decoder) wiener(dst []uint16, dstSt int, src []uint16, st, w, h int, u *lrParams, s *lrScratch) {
	depth := d.s.bitDepth
	taps := func(c [3]int8) (f [4]int32) {
		f[0], f[1], f[2] = int32(c[0]), int32(c[1]), int32(c[2])
		f[3] = 128 - 2*(f[0]+f[1]+f[2])
		return
	}
	fh, fv := taps(u.h), taps(u.v)
	shift := uint8(3)
	if depth == 12 {
		shift = 5
	}
	round := int32(1)<<(depth+6) + 1<<(shift-1)
	limit := int32(1)<<(depth+8-int(shift)) - 1
	for y := range h + 2*lrPad {
		wienerH(s.mid[y*lrStride:][:w], src[y*st:][:w+6], &fh, round, limit, shift)
	}
	shift = 14 - shift
	round = 1<<(shift-1) - 1<<(depth+int(shift)-1)
	for y := range h {
		wienerV(dst[y*dstSt:][:w], s.mid[y*lrStride:], &fv, round, int32(d.maxv), shift)
	}
}

func wienerHScalar(dst, src []uint16, f *[4]int32, round, limit int32, shift uint8) {
	for x := range dst {
		p := (*[7]uint16)(src[x:])
		v := (int32(p[0])+int32(p[6]))*f[0] + (int32(p[1])+int32(p[5]))*f[1] +
			(int32(p[2])+int32(p[4]))*f[2] + int32(p[3])*f[3] + round
		dst[x] = uint16(min(max(v>>(shift&31), 0), limit))
	}
}

func wienerVScalar(dst, mid []uint16, f *[4]int32, round, limit int32, shift uint8) {
	mid = mid[:6*lrStride+len(dst)]
	for x := range dst {
		at := func(i int) int32 { return int32(mid[i*lrStride+x]) }
		v := (at(0)+at(6))*f[0] + (at(1)+at(5))*f[1] + (at(2)+at(4))*f[2] + at(3)*f[3] + round
		dst[x] = uint16(min(max(v>>(shift&31), 0), limit))
	}
}

// selfGuided applies the edge preserving filter pair.
func (d *decoder) selfGuided(dst []uint16, dstSt int, src []uint16, st, w, h int, u *lrParams, s *lrScratch) {
	set := &sgrParams[u.set]
	w0 := int32(u.w[0])
	w1 := 128 - w0 - int32(u.w[1])
	depth := uint8(d.s.bitDepth - 8)
	rows := func(i int) (a, b *[3][lrStride]int32) { return &s.a[i], &s.b[i] }
	calc := func(r, y int) {
		// Averages around row y, for samples -1 to w.
		a, b := rows(2 - r)
		k := (y + 3) % 3
		if r == 2 {
			k = (y + 1) >> 1 & 1
		}
		sgrStats(a[k][:w+2], b[k][:w+2], src[(y+lrPad-r)*st+lrPad-1-r:], st, r, uint32(set[2-r]), depth, &s.sum)
	}
	if set[0] != 0 {
		calc(2, -1)
	}
	if set[1] != 0 {
		calc(1, -1)
		calc(1, 0)
	}
	clear(s.t[0][:w])
	clear(s.t[1][:w])
	for y := range h {
		line := src[(y+lrPad)*st+lrPad:][:w]
		if set[0] != 0 {
			a, b := rows(0)
			if y&1 == 0 {
				calc(2, y+1)
				sgrEven(s.t[0][:w], line, a[0][:], a[1][:], b[0][:], b[1][:])
			} else {
				k := (y + 1) >> 1 & 1
				sgrOdd(s.t[0][:w], line, a[k][:], b[k][:])
			}
		}
		if set[1] != 0 {
			calc(1, y+1)
			a, b := rows(1)
			k0, k1, k2 := (y+2)%3, y%3, (y+1)%3
			sgrFull(s.t[1][:w], line, a[k0][:], a[k1][:], a[k2][:], b[k0][:], b[k1][:], b[k2][:])
		}
		sgrMix(dst[y*dstSt:][:w], line, s.t[0][:w], s.t[1][:w], w0, w1, int32(d.maxv))
	}
}

// sgrStats computes the filter coefficients of one row. src points at the top
// left sample of the first window.
func sgrStatsScalar(a, b []int32, src []uint16, st, r int, scale uint32, depth uint8, sum *[2][lrStride]int32) {
	n := 2*r + 1
	area, inv := int32(9), uint32(455)
	if r == 2 {
		area, inv = 25, 164
	}
	m := len(a) + 2*r
	s, q := sum[0][:m], sum[1][:m]
	clear(s)
	clear(q)
	for y := range n {
		for x, v := range src[y*st:][:m] {
			s[x] += int32(v)
			q[x] += int32(v) * int32(v)
		}
	}
	for x := range a {
		var t, tq int32
		for i := x; i < x+n; i++ {
			t += s[i]
			tq += q[i]
		}
		v := (tq + 1<<(2*depth)>>1) >> (2 * depth)
		m := (t + 1<<depth>>1) >> depth
		p := uint32(max(v*area-m*m, 0))
		z := (p*scale + 1<<19) >> 20
		k := uint32(sgrXByX[min(z, 255)])
		a[x] = int32((k*uint32(t)*inv + 1<<11) >> 12)
		b[x] = int32(k)
	}
}

func sgrEvenScalar(t []int32, src []uint16, a0, a1, b0, b1 []int32) {
	n := len(t) + 2
	a0, a1, b0, b1 = a0[:n], a1[:n], b0[:n], b1[:n]
	for x := range t {
		b := (b0[x+1]+b1[x+1])*6 + (b0[x]+b0[x+2]+b1[x]+b1[x+2])*5
		a := (a0[x+1]+a1[x+1])*6 + (a0[x]+a0[x+2]+a1[x]+a1[x+2])*5
		t[x] = (a - b*int32(src[x]) + 1<<8) >> 9
	}
}

func sgrOddScalar(t []int32, src []uint16, a, b []int32) {
	n := len(t) + 2
	a, b = a[:n], b[:n]
	for x := range t {
		t[x] = (a[x+1]*6 + (a[x]+a[x+2])*5 - (b[x+1]*6+(b[x]+b[x+2])*5)*int32(src[x]) + 1<<7) >> 8
	}
}

func sgrFullScalar(t []int32, src []uint16, a0, a1, a2, b0, b1, b2 []int32) {
	n := len(t) + 2
	a0, a1, a2, b0, b1, b2 = a0[:n], a1[:n], a2[:n], b0[:n], b1[:n], b2[:n]
	for x := range t {
		b := (b1[x]+b1[x+1]+b1[x+2]+b0[x+1]+b2[x+1])*4 + (b0[x]+b0[x+2]+b2[x]+b2[x+2])*3
		a := (a1[x]+a1[x+1]+a1[x+2]+a0[x+1]+a2[x+1])*4 + (a0[x]+a0[x+2]+a2[x]+a2[x+2])*3
		t[x] = (a - b*int32(src[x]) + 1<<8) >> 9
	}
}

func sgrMixScalar(dst, src []uint16, t0, t1 []int32, w0, w1, maxv int32) {
	src, t0, t1 = src[:len(dst)], t0[:len(dst)], t1[:len(dst)]
	for x := range dst {
		v := int32(src[x]) + (t0[x]*w0+t1[x]*w1+1<<10)>>11
		dst[x] = uint16(min(max(v, 0), maxv))
	}
}

// upscale widens a plane coded at reduced horizontal resolution.
func upscale(dst, src *Plane, inW, srcW, maxv, workers int) {
	outW := dst.W
	step := (inW<<14 + outW>>1) / outW
	e := outW*step - inW<<14
	start := ((-((outW-inW)<<13)+outW>>1)/outW + 128 - e/2) & 0x3fff
	par.Rows(src.H, 16, workers, func(lo, hi int) {
		line := make([]int32, srcW+8+4)
		for y := lo; y < hi; y++ {
			for x := range line {
				line[x] = int32(src.Pix[y*src.Stride+clip(x-4, 0, srcW-1)])
			}
			out := dst.Pix[y*dst.Stride:][:outW]
			mx, sx := start, 0
			for x := range out {
				f := &resizeFilter[mx>>8]
				s := (*[8]int32)(line[min(sx, len(line)-8):])
				sum := int32(0)
				for i, c := range f {
					sum += int32(c) * s[i]
				}
				out[x] = uint16(min(max((64-sum)>>7, 0), int32(maxv)))
				mx += step
				sx += mx >> 14
				mx &= 0x3fff
			}
		}
	})
}
