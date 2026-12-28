package yuv

import (
	"image"

	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
)

// Chroma is interpolated with weights of 3 and 1 between the centres of the
// samples, first over the rows and then over the columns. These are the
// weights of libjpeg, libwebp and libheif.

func widenScalar(dst []uint16, src []uint8) {
	src = src[:len(dst)]
	for i, v := range src {
		dst[i] = uint16(v)
	}
}

// sumRowsScalar sets dst to 3*near + far.
func sumRowsScalar[T uint8 | uint16](dst []uint16, near, far []T) {
	near, far = near[:len(dst)], far[:len(dst)]
	for i := range dst {
		dst[i] = 3*uint16(near[i]) + uint16(far[i])
	}
}

func quarterScalar(p []uint16) {
	for i, v := range p {
		p[i] = (v + 2) >> 2
	}
}

// spreadScalar doubles the columns of a row made by sumRows, from sample i on,
// where i is at least 1. Samples hold up to 12 bits, so 16 bits are enough.
func spreadScalar(dst, sum []uint16, i int) {
	last := len(sum) - 1
	dst[0] = (4*sum[0] + 8) >> 4
	for ; i <= last && 2*i < len(dst); i++ {
		a, b := sum[i-1], sum[i]
		dst[2*i-1] = (3*a + b + 8) >> 4
		dst[2*i] = (a + 3*b + 8) >> 4
	}
	if x := 2*i - 1; x < len(dst) {
		a := sum[i-1]
		b := sum[min(i, last)]
		dst[x] = (3*a + b + 8) >> 4
	}
}

// deepRow does the same for samples of more than 12 bits.
func deepRow(dst, near, far []uint16, subX int) {
	at := func(i int) uint32 {
		i = min(max(i, 0), len(near)-1)
		return 3*uint32(near[i]) + uint32(far[i])
	}
	for x := range dst {
		if subX == 0 {
			dst[x] = uint16((at(x) + 2) >> 2)
			continue
		}
		i := x >> 1
		dst[x] = uint16((3*at(i) + at(i+x&1*2-1) + 8) >> 4)
	}
}

// Smooth converts m to RGBA with interpolated chroma. The layouts 4:1:1 and
// 4:1:0 are not supported.
func Smooth(m *image.YCbCr, workers int) (pix []uint8) {
	f := Frame{BitDepth: 8, FullRange: true, Matrix: MatrixBT601}
	switch m.SubsampleRatio {
	case image.YCbCrSubsampleRatio420:
		f.SubX, f.SubY = 1, 1
	case image.YCbCrSubsampleRatio422:
		f.SubX = 1
	case image.YCbCrSubsampleRatio440:
		f.SubY = 1
	}
	r := m.Rect
	w, h := r.Dx(), r.Dy()
	pix = make([]uint8, 4*w*h)
	c := f.converter(false)
	// The rectangle may start in the middle of a chroma sample.
	skip := r.Min.X & f.SubX
	cw := (w + skip + f.SubX) >> f.SubX
	first, last := r.Min.Y>>f.SubY, (r.Max.Y-1)>>f.SubY
	par.Rows(h, 16, workers, func(lo, hi int) {
		buf := mem.Uint16.Get(3*(w+1) + cw)
		defer mem.Uint16.Put(buf)
		l, u, v, sum := buf[:w], buf[w:][:w+skip], buf[2*w+1:][:w+skip], buf[3*(w+1):]
		for y := r.Min.Y + lo; y < r.Min.Y+hi; y++ {
			widen(l, m.Y[m.YOffset(r.Min.X, y):][:w])
			near := y >> f.SubY
			far := near
			if f.SubY != 0 {
				far = min(max(near+y&1*2-1, first), last)
			}
			a := m.COffset(r.Min.X, near<<f.SubY)
			b := m.COffset(r.Min.X, far<<f.SubY)
			for i, dst := range [2][]uint16{u, v} {
				src := m.Cb
				if i == 1 {
					src = m.Cr
				}
				if f.SubX|f.SubY == 0 {
					widen(dst, src[a:][:w])
				} else if f.SubX == 0 {
					sumRows8(dst, src[a:][:cw], src[b:][:cw])
					quarter(dst)
				} else {
					sumRows8(sum, src[a:][:cw], src[b:][:cw])
					spread(dst, sum)
				}
			}
			c.row(pix[(y-r.Min.Y)*4*w:][:4*w], l, u[skip:], v[skip:])
		}
	})
	return pix
}
