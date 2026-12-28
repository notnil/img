package rgb

import (
	"image"
	"image/color"
	"math/rand/v2"
	"testing"
)

var ratios = []image.YCbCrSubsampleRatio{
	image.YCbCrSubsampleRatio444, image.YCbCrSubsampleRatio422, image.YCbCrSubsampleRatio420,
	image.YCbCrSubsampleRatio440, image.YCbCrSubsampleRatio411, image.YCbCrSubsampleRatio410,
}

func near(a, b, tol int) bool { return a-b <= tol && b-a <= tol }

// Convert must match a direct computation of the interpolation, for whole
// pictures and for parts that start anywhere.
func TestConvert(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for range 600 {
		ratio := ratios[rng.IntN(len(ratios))]
		x0, y0 := rng.IntN(5), rng.IntN(5)
		w, h := 1+rng.IntN(150), 1+rng.IntN(20)
		if rng.IntN(20) == 0 {
			w, h = 301, 299 // enough for several goroutines
		}
		m := image.NewNYCbCrA(image.Rect(0, 0, x0+w+rng.IntN(3), y0+h+rng.IntN(3)), ratio)
		for _, p := range [][]byte{m.Y, m.Cb, m.Cr, m.A} {
			for i := range p {
				p[i] = byte(rng.Uint32())
			}
		}
		m = m.SubImage(image.Rect(x0, y0, x0+w, y0+h)).(*image.NYCbCrA)
		got := Convert(m).(*image.NRGBA)
		plain := Convert(&m.YCbCr).(*image.RGBA)
		if got.Rect != m.Rect || plain.Rect != m.Rect {
			t.Fatalf("bounds %v and %v, want %v", got.Rect, plain.Rect, m.Rect)
		}
		sx, sy := 0, 0
		switch ratio {
		case image.YCbCrSubsampleRatio420:
			sx, sy = 1, 1
		case image.YCbCrSubsampleRatio422:
			sx = 1
		case image.YCbCrSubsampleRatio440:
			sy = 1
		}
		// other is the second nearest sample position, inside the picture.
		other := func(x, sub, lo, hi int) int {
			if sub == 0 {
				return x
			}
			return min(max(x+x&1*4-2, lo), hi-1)
		}
		r := m.Rect
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				ox, oy := other(x, sx, r.Min.X, r.Max.X), other(y, sy, r.Min.Y, r.Max.Y)
				mix := func(p []byte) uint8 {
					at := func(x, y int) int { return int(p[m.COffset(x, y)]) }
					return uint8((9*at(x, y) + 3*at(ox, y) + 3*at(x, oy) + at(ox, oy) + 8) >> 4)
				}
				l := m.Y[m.YOffset(x, y)]
				cr, cg, cb := color.YCbCrToRGB(l, mix(m.Cb), mix(m.Cr))
				g := got.NRGBAAt(x, y)
				if !near(int(cr), int(g.R), 1) || !near(int(cg), int(g.G), 1) || !near(int(cb), int(g.B), 1) || g.A != m.A[m.AOffset(x, y)] {
					t.Fatalf("%v %v (%d, %d): got %v, want %d %d %d", ratio, r, x, y, g, cr, cg, cb)
				}
				p := plain.RGBAAt(x, y)
				if p != (color.RGBA{g.R, g.G, g.B, 255}) {
					t.Fatalf("%v (%d, %d): opaque %v, with alpha %v", ratio, x, y, p, g)
				}
			}
		}
	}
	if m := Convert(&image.YCbCr{}); !m.Bounds().Empty() {
		t.Fatal("empty picture")
	}
	g := image.NewGray(image.Rect(0, 0, 1, 1))
	if Convert(g) != image.Image(g) {
		t.Fatal("other images must come back as they are")
	}
}

func BenchmarkConvert(b *testing.B) {
	m := image.NewYCbCr(image.Rect(0, 0, 4000, 3000), image.YCbCrSubsampleRatio420)
	b.SetBytes(4000 * 3000)
	for b.Loop() {
		Convert(m)
	}
}
