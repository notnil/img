// Package rgb converts decoded pictures from YCbCr to RGB with smooth chroma.
//
// The decoders of JPEG, WebP, AVIF and HEIC return most photographs as
// *image.YCbCr, which is what the files hold: it takes less than half the
// memory of RGB and loses nothing when it is encoded again. The colour of a
// single pixel, as the At method and image/draw see it, then comes from the
// nearest chroma sample. Convert interpolates between the samples, as browsers
// and the C libraries do, which is closer to the original picture.
package rgb

import (
	"image"
	"image/draw"

	"github.com/notnil/img/internal/par"
	"github.com/notnil/img/internal/yuv"
)

// Convert returns *image.YCbCr as *image.RGBA and *image.NYCbCrA as
// *image.NRGBA, with the same bounds. It returns any other image as it is.
func Convert(m image.Image) image.Image {
	switch m := m.(type) {
	case *image.YCbCr:
		return &image.RGBA{Pix: pixels(m), Stride: 4 * m.Rect.Dx(), Rect: m.Rect}
	case *image.NYCbCrA:
		pix := pixels(&m.YCbCr)
		w := m.Rect.Dx()
		par.Rows(m.Rect.Dy(), 64, limit(m.Rect), func(lo, hi int) {
			for y := lo; y < hi; y++ {
				row := pix[4*w*y:][:4*w]
				a := m.A[m.AOffset(m.Rect.Min.X, m.Rect.Min.Y+y):][:w]
				for x, v := range a {
					row[4*x+3] = v
				}
			}
		})
		return &image.NRGBA{Pix: pix, Stride: 4 * w, Rect: m.Rect}
	}
	return m
}

func limit(r image.Rectangle) int {
	if r.Dx()*r.Dy() < 1<<16 {
		return 1
	}
	return 0
}

func pixels(m *image.YCbCr) []byte {
	if m.Rect.Empty() {
		return nil
	}
	switch m.SubsampleRatio {
	case image.YCbCrSubsampleRatio411, image.YCbCrSubsampleRatio410:
		// Rare enough to leave to the standard library.
		n := image.NewRGBA(m.Rect)
		draw.Draw(n, m.Rect, m, m.Rect.Min, draw.Src)
		return n.Pix
	}
	return yuv.Smooth(m, limit(m.Rect))
}
