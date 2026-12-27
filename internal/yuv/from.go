package yuv

import (
	"image"
	"image/color"

	"github.com/notnil/img/internal/par"
	"github.com/notnil/img/internal/pix"
)

// Layout says how FromImage represents an image.
type Layout struct {
	Exact   bool // keep RGB as it is, in the order G, B, R
	Full    bool // full resolution chroma
	Workers int
}

// FromImage converts an image to full range planes, of eight bits or, from
// images that have more, ten. Colour uses the BT.601 matrix of JFIF. The
// second frame holds the opacity and is nil if every pixel is opaque.
func FromImage(m image.Image, o Layout) (*Frame, *Frame) {
	r := m.Bounds()
	w, h := r.Dx(), r.Dy()
	f := &Frame{BitDepth: 8, FullRange: true, Primaries: 1, Transfer: 13, Matrix: 6}
	gray := func(depth int) *Frame {
		g := *f
		g.Mono, g.SubX, g.SubY, g.BitDepth = true, 1, 1, depth
		return g.New(w, h)
	}
	rows := func(fn func(y int)) {
		par.Rows(h, 64, o.Workers, func(lo, hi int) {
			for y := lo; y < hi; y++ {
				fn(y)
			}
		})
	}
	switch m := m.(type) {
	case *image.Gray:
		g := gray(8)
		rows(func(y int) { widen(g.Planes[0].Row(y), m.Pix[y*m.Stride:][:w]) })
		return g, nil
	case *image.Gray16:
		g := gray(10)
		rows(func(y int) {
			row, p := g.Planes[0].Row(y), m.Pix[y*m.Stride:][:2*w]
			for x := range row {
				row[x] = ten(uint32(p[2*x])<<8 | uint32(p[2*x+1]))
			}
		})
		return g, nil
	case *image.YCbCr:
		if g := fromYCbCr(m, *f, o); g != nil {
			return g, nil
		}
	case *image.NYCbCrA:
		if g := fromYCbCr(&m.YCbCr, *f, o); g != nil {
			if m.Opaque() {
				return g, nil
			}
			a := gray(8)
			rows(func(y int) { widen(a.Planes[0].Row(y), m.A[y*m.AStride:][:w]) })
			return g, a
		}
	}
	f.SubX, f.SubY = 1, 1
	if o.Full || o.Exact {
		f.SubX, f.SubY = 0, 0
	}
	if o.Exact {
		f.Matrix = MatrixIdentity
	}
	deep := false
	switch m.(type) {
	case *image.RGBA64, *image.NRGBA64:
		deep = true
	}
	var a *Frame
	if deep {
		f.BitDepth = 10
	}
	g := f.New(w, h)
	row := func(y int, out []uint32) bool { return true }
	if deep {
		if op, ok := m.(interface{ Opaque() bool }); !ok || !op.Opaque() {
			a = gray(10)
		}
		row = func(y int, out []uint32) bool {
			for x := range w {
				c := color.NRGBA64Model.Convert(m.At(r.Min.X+x, r.Min.Y+y)).(color.NRGBA64)
				out[3*x], out[3*x+1], out[3*x+2] = uint32(ten(uint32(c.R))), uint32(ten(uint32(c.G))), uint32(ten(uint32(c.B)))
				if a != nil {
					a.Planes[0].Row(y)[x] = ten(uint32(c.A))
				}
			}
			return true
		}
	} else {
		p, stride, opaque := pix.NRGBA(m)
		if !opaque {
			a = gray(8)
		}
		row = func(y int, out []uint32) bool {
			s := p[y*stride:][:4*w]
			out = out[:3*w]
			for x := range w {
				q := s[4*x : 4*x+4 : 4*x+4]
				out[3*x], out[3*x+1], out[3*x+2] = uint32(q[0]), uint32(q[1]), uint32(q[2])
			}
			if a != nil {
				d := a.Planes[0].Row(y)
				for x := range d {
					d[x] = uint16(s[4*x+3])
				}
			}
			return true
		}
	}
	par.Rows((h+1)/2, 32, o.Workers, func(lo, hi int) {
		var buf [2][]uint32
		for i := range buf {
			buf[i] = make([]uint32, 3*w)
		}
		for y := 2 * lo; y < min(2*hi, h); y += 2 {
			n := min(2, h-y)
			for i := range n {
				row(y+i, buf[i])
			}
			if n == 1 {
				copy(buf[1], buf[0])
			}
			g.fromRGB(y, n, buf[0], buf[1])
		}
	})
	return g, a
}

func ten(v uint32) uint16 { return uint16((v*1023 + 32767) / 65535) }

func widen(dst []uint16, src []uint8) {
	for i := range dst {
		dst[i] = uint16(src[i])
	}
}

// fromYCbCr copies the planes if they have a layout that can be kept.
func fromYCbCr(m *image.YCbCr, f Frame, o Layout) *Frame {
	if o.Exact || o.Full && m.SubsampleRatio != image.YCbCrSubsampleRatio444 || !m.Rect.Min.Eq(image.Point{}) {
		return nil
	}
	switch m.SubsampleRatio {
	case image.YCbCrSubsampleRatio444:
	case image.YCbCrSubsampleRatio420:
		f.SubX, f.SubY = 1, 1
	default:
		return nil
	}
	g := f.New(m.Rect.Dx(), m.Rect.Dy())
	for p, src := range [3][]uint8{m.Y, m.Cb, m.Cr} {
		pl, st := &g.Planes[p], m.CStride
		if p == 0 {
			st = m.YStride
		}
		par.Rows(pl.H, 64, o.Workers, func(lo, hi int) {
			for y := lo; y < hi; y++ {
				widen(pl.Row(y), src[y*st:][:pl.W])
			}
		})
	}
	return g
}

// fromRGB fills the planes for n lines from y.
func (f *Frame) fromRGB(y, n int, a, b []uint32) {
	if f.Matrix == MatrixIdentity {
		for i, s := range [2][]uint32{a, b} {
			if i == n {
				break
			}
			g, u, v := f.Planes[0].Row(y+i), f.Planes[1].Row(y+i), f.Planes[2].Row(y+i)
			for x := range g {
				v[x], g[x], u[x] = uint16(s[3*x]), uint16(s[3*x+1]), uint16(s[3*x+2])
			}
		}
		return
	}
	const (
		ry, gy, by = 19595, 38470, 7471
		rb, gb     = 11056, 21712
		gr, br     = 27440, 5328
	)
	mid := uint32(1) << (f.BitDepth - 1)
	top := uint32(1)<<f.BitDepth - 1
	for i, s := range [2][]uint32{a, b} {
		if i == n {
			break
		}
		row := f.Planes[0].Row(y + i)
		s = s[:3*len(row)]
		for x := range row {
			row[x] = uint16((s[3*x]*ry + s[3*x+1]*gy + s[3*x+2]*by + 1<<15) >> 16)
		}
		if f.SubX == 0 {
			u, v := f.Planes[1].Row(y+i), f.Planes[2].Row(y+i)
			off := mid<<16 + 1<<15 - 1
			for x := range u {
				r, g, b := s[3*x], s[3*x+1], s[3*x+2]
				u[x] = uint16(min((off+b<<15-r*rb-g*gb)>>16, top))
				v[x] = uint16(min((off+r<<15-g*gr-b*br)>>16, top))
			}
		}
	}
	if f.SubX == 0 {
		return
	}
	u, v := f.Planes[1].Row(y/2), f.Planes[2].Row(y/2)
	off := mid<<18 + 1<<17 - 1
	for x := range u {
		p := 6 * x
		q := p + 3
		if q >= len(a) {
			q = p
		}
		r := a[p] + a[q] + b[p] + b[q]
		g := a[p+1] + a[q+1] + b[p+1] + b[q+1]
		l := a[p+2] + a[q+2] + b[p+2] + b[q+2]
		u[x] = uint16(min((off+l<<15-r*rb-g*gb)>>18, top))
		v[x] = uint16(min((off+r<<15-g*gr-l*br)>>18, top))
	}
}
