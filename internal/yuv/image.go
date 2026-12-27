package yuv

import (
	"image"

	"github.com/notnil/img/internal/par"
)

// Code points of matrix coefficients.
const (
	MatrixIdentity    = 0
	MatrixBT709       = 1
	MatrixUnspecified = 2
	MatrixBT601       = 6
	MatrixYCgCo       = 8
	MatrixYCgCoRe     = 16
	MatrixYCgCoRo     = 17
)

// Weights returns the luma weights of red and blue for a matrix.
func Weights(matrix, primaries int) (kr, kb float64) {
	if matrix == 12 {
		switch primaries {
		case 1:
			matrix = 1
		case 9:
			matrix = 9
		case 7:
			matrix = 7
		case 4:
			return 0.2990, 0.1140
		case 11, 12:
			return 0.2290, 0.0793
		}
	}
	switch matrix {
	case 1:
		return 0.2126, 0.0722
	case 4:
		return 0.30, 0.11
	case 7:
		return 0.212, 0.087
	case 9, 10:
		return 0.2627, 0.0593
	}
	return 0.299, 0.114
}

func (f *Frame) rgbMatrix() bool {
	switch f.Matrix {
	case MatrixIdentity, MatrixYCgCo, MatrixYCgCoRe, MatrixYCgCoRo:
		return f.SubX|f.SubY == 0
	}
	return false
}

// jfif reports whether image.YCbCr can hold the samples as they are.
func (f *Frame) jfif() bool {
	return f.BitDepth == 8 && !f.Mono && !f.rgbMatrix() &&
		(f.Matrix == 2 || f.Matrix == 5 || f.Matrix == 6 || f.Matrix > 17 || f.Matrix == 3)
}

func (f *Frame) ratio() image.YCbCrSubsampleRatio {
	switch {
	case f.SubY != 0:
		return image.YCbCrSubsampleRatio420
	case f.SubX != 0:
		return image.YCbCrSubsampleRatio422
	}
	return image.YCbCrSubsampleRatio444
}

// bytes returns component i as eight bit samples in full range.
func (f *Frame) bytes(i, workers int) []uint8 {
	p := &f.Planes[i]
	b := make([]uint8, p.W*p.H)
	add, mul := int32(0), int32(1)<<14
	switch {
	case f.FullRange:
	case i == 0:
		mul = (255<<14 + 109) / 219
		add = -16*mul + 1<<13
	default:
		mul = (255<<14 + 112) / 224
		add = (128<<14 + 1<<13) - 128*mul
	}
	par.Rows(p.H, 64, workers, func(lo, hi int) {
		for y := lo; y < hi; y++ {
			narrow(b[y*p.W:][:p.W], p.Row(y), mul, add)
		}
	})
	return b
}

func narrowScalar(dst []uint8, src []uint16, mul, add int32) {
	src = src[:len(dst)]
	for x, v := range src {
		dst[x] = uint8(min(max((int32(v)*mul+add)>>14, 0), 255))
	}
}

// Image converts a frame, with an optional alpha plane of the same size:
//   - *image.Gray, *image.Gray16 for one component,
//   - *image.YCbCr, *image.NYCbCrA for eight bit BT.601, scaled to full range,
//   - *image.RGBA, *image.NRGBA, or their 64 bit versions, for the rest.
func (f *Frame) Image(alpha *Frame, premultiplied bool, workers int) image.Image {
	r := image.Rect(0, 0, f.W, f.H)
	if alpha != nil && (alpha.W != f.W || alpha.H != f.H) {
		alpha = nil
	}
	if f.jfif() && (alpha == nil || alpha.BitDepth == 8 && !premultiplied) {
		m := image.YCbCr{
			Y: f.bytes(0, workers), Cb: f.bytes(1, workers), Cr: f.bytes(2, workers),
			YStride: f.W, CStride: f.Planes[1].W, SubsampleRatio: f.ratio(), Rect: r,
		}
		if alpha == nil {
			return &m
		}
		return &image.NYCbCrA{YCbCr: m, A: alpha.bytes(0, workers), AStride: f.W}
	}
	if f.Mono && alpha == nil {
		t := f.levels()
		src := &f.Planes[0]
		if f.BitDepth == 8 {
			m := image.NewGray(r)
			par.Rows(f.H, 64, workers, func(lo, hi int) {
				for y := lo; y < hi; y++ {
					row := m.Pix[y*m.Stride:][:f.W]
					for x, v := range src.Row(y) {
						row[x] = uint8(t.scale(v))
					}
				}
			})
			return m
		}
		m := image.NewGray16(r)
		par.Rows(f.H, 64, workers, func(lo, hi int) {
			for y := lo; y < hi; y++ {
				row := m.Pix[y*m.Stride:][:2*f.W]
				for x, v := range src.Row(y) {
					g := t.scale(v)
					row[2*x], row[2*x+1] = uint8(g>>8), uint8(g)
				}
			}
		})
		return m
	}

	depth := f.BitDepth
	if f.rgbMatrix() && f.Matrix >= MatrixYCgCoRe {
		depth -= MatrixYCgCoRo + 1 - f.Matrix // extra bits make these lossless
	}
	wide := depth > 8
	bpp := 4
	if wide {
		bpp = 8
	}
	pix := make([]uint8, bpp*f.W*f.H)
	c := f.converter(wide)
	var at levels
	if alpha != nil {
		at = alpha.levels()
		at.fit(wide)
	}
	par.Rows(f.H, 16, workers, func(lo, hi int) {
		var u, v []uint16
		sub := f.Subsampled()
		if sub {
			u, v = make([]uint16, f.W), make([]uint16, f.W)
		} else if f.Mono {
			u = make([]uint16, f.W)
			for i := range u {
				u[i] = uint16(1) << (f.BitDepth - 1)
			}
			v = u
		}
		for y := lo; y < hi; y++ {
			switch {
			case sub:
				f.chromaRow(u, &f.Planes[1], y)
				f.chromaRow(v, &f.Planes[2], y)
			case !f.Mono:
				u, v = f.Planes[1].Row(y), f.Planes[2].Row(y)
			}
			row := pix[y*bpp*f.W:][:bpp*f.W]
			c.row(row, f.Planes[0].Row(y), u, v)
			if alpha != nil {
				for x, v := range alpha.Planes[0].Row(y) {
					a := at.scale(v)
					if wide {
						row[x*8+6], row[x*8+7] = uint8(a>>8), uint8(a)
					} else {
						row[x*4+3] = uint8(a)
					}
				}
				if premultiplied {
					clampAlpha(row, wide)
				}
			}
		}
	})
	stride := bpp * f.W
	switch {
	case alpha != nil && !premultiplied && wide:
		return &image.NRGBA64{Pix: pix, Stride: stride, Rect: r}
	case alpha != nil && !premultiplied:
		return &image.NRGBA{Pix: pix, Stride: stride, Rect: r}
	case wide:
		return &image.RGBA64{Pix: pix, Stride: stride, Rect: r}
	}
	return &image.RGBA{Pix: pix, Stride: stride, Rect: r}
}

// clampAlpha keeps premultiplied colours valid after rounding.
func clampAlpha(row []uint8, wide bool) {
	if wide {
		for i := 0; i+8 <= len(row); i += 8 {
			a := uint16(row[i+6])<<8 | uint16(row[i+7])
			for k := i; k < i+6; k += 2 {
				if uint16(row[k])<<8|uint16(row[k+1]) > a {
					row[k], row[k+1] = row[i+6], row[i+7]
				}
			}
		}
		return
	}
	for i := 0; i+4 <= len(row); i += 4 {
		a := row[i+3]
		row[i], row[i+1], row[i+2] = min(row[i], a), min(row[i+1], a), min(row[i+2], a)
	}
}

// levels maps luma like samples to the range of the output.
type levels struct {
	lo, mul, max int64
	in           float64
}

func (f *Frame) levels() (t levels) {
	top := int64(1)<<f.BitDepth - 1
	t.in = float64(top)
	if !f.FullRange {
		t.lo = 16 << (f.BitDepth - 8)
		t.in = float64(int64(219) << (f.BitDepth - 8))
	}
	t.fit(f.BitDepth > 8)
	return t
}

func (t *levels) fit(wide bool) {
	t.max = 255
	if wide {
		t.max = 65535
	}
	t.mul = int64(float64(t.max)/t.in*(1<<24) + 0.5)
}

func (t *levels) scale(v uint16) int64 {
	return min(max(((int64(v)-t.lo)*t.mul+1<<23)>>24, 0), t.max)
}

// converter turns rows of Y, Cb and Cr into interleaved RGBA.
type converter struct {
	kind                   int // matrix for the kinds that are not linear
	wide                   bool
	depth                  int
	offY, offC             int32
	y, rv, gu, gv, bu, rnd int32
	shift                  uint8
	max                    int32
	lv                     levels
}

func (f *Frame) converter(wide bool) *converter {
	c := &converter{kind: -1, wide: wide, depth: f.BitDepth, shift: 16, max: 255}
	if wide {
		c.shift, c.max = 13, 65535
	}
	c.rnd = 1 << (c.shift - 1)
	c.lv = f.levels()
	if f.rgbMatrix() {
		c.kind = f.Matrix
		if c.kind >= MatrixYCgCoRe {
			c.depth = f.BitDepth - (MatrixYCgCoRo + 1 - c.kind)
			c.lv = levels{in: float64(int(1)<<c.depth - 1)}
			c.offC = 1 << (f.BitDepth - 1)
			c.lv.fit(wide)
			return c
		}
	}
	c.offC = 1 << (f.BitDepth - 1)
	rangeC := float64(int(1)<<f.BitDepth - 1)
	if !f.FullRange {
		c.offY = 16 << (f.BitDepth - 8)
		rangeC = float64(int(224) << (f.BitDepth - 8))
	}
	one := float64(int32(1) << c.shift)
	sy := float64(c.max) / c.lv.in * one
	sc := float64(c.max) / rangeC * one
	kr, kb := Weights(f.Matrix, f.Primaries)
	kg := 1 - kr - kb
	q := func(v float64) int32 { return int32(v + 0.5) }
	c.y = q(sy)
	c.rv = q(2 * (1 - kr) * sc)
	c.bu = q(2 * (1 - kb) * sc)
	c.gu = q(2 * kb * (1 - kb) / kg * sc)
	c.gv = q(2 * kr * (1 - kr) / kg * sc)
	if c.kind == MatrixYCgCo {
		c.rv = q(sc)
	}
	return c
}

func (c *converter) row(dst []uint8, y, u, v []uint16) {
	u, v = u[:len(y)], v[:len(y)]
	if c.kind < 0 {
		i := 0
		if !c.wide {
			i = c.row8(dst, y, u, v)
		}
		for ; i < len(y); i++ {
			l := (int32(y[i])-c.offY)*c.y + c.rnd
			cb, cr := int32(u[i])-c.offC, int32(v[i])-c.offC
			r := (l + c.rv*cr) >> (c.shift & 31)
			g := (l - c.gu*cb - c.gv*cr) >> (c.shift & 31)
			b := (l + c.bu*cb) >> (c.shift & 31)
			c.put(dst, i, min(max(r, 0), c.max), min(max(g, 0), c.max), min(max(b, 0), c.max))
		}
		return
	}
	for i := range y {
		switch c.kind {
		case MatrixIdentity:
			c.put(dst, i, int32(c.lv.scale(v[i])), int32(c.lv.scale(y[i])), int32(c.lv.scale(u[i])))
		case MatrixYCgCo:
			l := (int32(y[i])-c.offY)*c.y + c.rnd
			cg, co := (int32(u[i])-c.offC)*c.rv, (int32(v[i])-c.offC)*c.rv
			f := func(v int32) int32 { return min(max(v>>(c.shift&31), 0), c.max) }
			c.put(dst, i, f(l-cg+co), f(l+cg), f(l-cg-co))
		default:
			cg, co := int32(u[i])-c.offC, int32(v[i])-c.offC
			t := int32(y[i]) - cg>>1
			g := cg + t
			b := t - co>>1
			r := b + co
			top := int32(1)<<c.depth - 1
			f := func(v int32) int32 { return int32(c.lv.scale(uint16(min(max(v, 0), top)))) }
			c.put(dst, i, f(r), f(g), f(b))
		}
	}
}

func (c *converter) put(dst []uint8, i int, r, g, b int32) {
	if c.wide {
		d := (*[8]uint8)(dst[i*8:])
		d[0], d[1] = uint8(r>>8), uint8(r)
		d[2], d[3] = uint8(g>>8), uint8(g)
		d[4], d[5] = uint8(b>>8), uint8(b)
		d[6], d[7] = 255, 255
		return
	}
	d := (*[4]uint8)(dst[i*4:])
	d[0], d[1], d[2], d[3] = uint8(r), uint8(g), uint8(b), 255
}
