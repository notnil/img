// Package testimg supplies images and comparison helpers for the codec tests.
package testimg

import (
	"fmt"
	"image"
	"image/color"
	"io/fs"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Photo returns a synthetic image with smooth gradients, edges and noise.
func Photo(w, h int, seed int64) *image.RGBA {
	r := rand.New(rand.NewSource(seed))
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	type blob struct{ x, y, s, r, g, b float64 }
	bl := make([]blob, 6)
	for i := range bl {
		bl[i] = blob{r.Float64() * float64(w), r.Float64() * float64(h), 4 + r.Float64()*float64(w+h)/6, r.Float64()*240 - 120, r.Float64()*240 - 120, r.Float64()*240 - 120}
	}
	c8 := func(v float64) byte { return byte(max(0, min(255, v))) }
	for y := range h {
		for x := range w {
			cr, cg, cb := 128.0, 120.0, 110.0
			for _, b := range bl {
				d := ((float64(x)-b.x)*(float64(x)-b.x) + (float64(y)-b.y)*(float64(y)-b.y)) / (b.s * b.s)
				k := math.Exp(-d)
				cr, cg, cb = cr+k*b.r, cg+k*b.g, cb+k*b.b
			}
			if (x/13+y/17)%5 == 0 {
				cr += 40
				cb -= 30
			}
			n := r.NormFloat64() * 3
			m.SetRGBA(x, y, color.RGBA{c8(cr + n), c8(cg + n), c8(cb + n), 255})
		}
	}
	return m
}

// All returns one image of every standard library type, w by h, with bounds
// that do not start at the origin.
func All(w, h int) map[string]image.Image {
	p := Photo(w, h, int64(w*1000+h))
	r := image.Rect(3, 5, 3+w, 5+h)
	out := map[string]image.Image{}
	rgba, nrgba := image.NewRGBA(r), image.NewNRGBA(r)
	rgbaT, nrgbaT := image.NewRGBA(r), image.NewNRGBA(r)
	r64, n64, r64T, n64T := image.NewRGBA64(r), image.NewNRGBA64(r), image.NewRGBA64(r), image.NewNRGBA64(r)
	gray, g16 := image.NewGray(r), image.NewGray16(r)
	pals := map[string]*image.Paletted{}
	for _, n := range []int{2, 3, 16, 200} {
		pal := make(color.Palette, n)
		for i := range pal {
			pal[i] = color.RGBA{byte(i * 255 / max(1, n-1)), byte(i * 7), byte(255 - i), 255}
		}
		pals[fmt.Sprintf("Paletted%d", n)] = image.NewPaletted(r, pal)
	}
	for y := range h {
		for x := range w {
			c := p.RGBAAt(x, y)
			a := byte(x*9 + y*5)
			if (x/8+y/8)%3 == 0 {
				a = 255
			}
			X, Y := x+3, y+5
			n := color.NRGBA{c.R, c.G, c.B, a}
			rgba.SetRGBA(X, Y, c)
			nrgba.SetNRGBA(X, Y, color.NRGBA{c.R, c.G, c.B, 255})
			nrgbaT.SetNRGBA(X, Y, n)
			rgbaT.Set(X, Y, n)
			lo := uint16(x*31 + y*17)
			w4 := color.NRGBA64{uint16(c.R)<<8 | lo&255, uint16(c.G)<<8 | lo>>1&255, uint16(c.B)<<8 | lo>>2&255, 0xffff}
			r64.Set(X, Y, w4)
			n64.SetNRGBA64(X, Y, w4)
			w4.A = uint16(a)<<8 | uint16(a)
			r64T.Set(X, Y, w4)
			n64T.SetNRGBA64(X, Y, w4)
			gray.Set(X, Y, c)
			g16.Set(X, Y, w4)
			for _, q := range pals {
				q.SetColorIndex(X, Y, byte(int(c.G)*len(q.Palette)/256))
			}
		}
	}
	out["RGBA"], out["NRGBA"], out["RGBAalpha"], out["NRGBAalpha"] = rgba, nrgba, rgbaT, nrgbaT
	out["RGBA64"], out["NRGBA64"], out["RGBA64alpha"], out["NRGBA64alpha"] = r64, n64, r64T, n64T
	out["Gray"], out["Gray16"] = gray, g16
	for k, v := range pals {
		out[k] = v
	}
	return out
}

// Equal reports the first pixel at which a and b differ by more than tol in
// 16-bit colour, ignoring the position of the bounds.
func Equal(a, b image.Image, tol int) error {
	ra, rb := a.Bounds(), b.Bounds()
	if ra.Dx() != rb.Dx() || ra.Dy() != rb.Dy() {
		return fmt.Errorf("size %v, want %v", ra, rb)
	}
	for y := range ra.Dy() {
		for x := range ra.Dx() {
			r0, g0, b0, a0 := a.At(ra.Min.X+x, ra.Min.Y+y).RGBA()
			r1, g1, b1, a1 := b.At(rb.Min.X+x, rb.Min.Y+y).RGBA()
			for _, d := range [4]int{int(r0) - int(r1), int(g0) - int(g1), int(b0) - int(b1), int(a0) - int(a1)} {
				if d > tol || d < -tol {
					return fmt.Errorf("pixel (%d,%d): %x %x %x %x, want %x %x %x %x", x, y, r0, g0, b0, a0, r1, g1, b1, a1)
				}
			}
		}
	}
	return nil
}

// PSNR compares the 8-bit RGB values of a and b.
func PSNR(a, b image.Image) float64 {
	ra, rb := a.Bounds(), b.Bounds()
	var se, n float64
	for y := range ra.Dy() {
		for x := range ra.Dx() {
			r0, g0, b0, _ := a.At(ra.Min.X+x, ra.Min.Y+y).RGBA()
			r1, g1, b1, _ := b.At(rb.Min.X+x, rb.Min.Y+y).RGBA()
			for _, d := range [3]int{int(r0>>8) - int(r1>>8), int(g0>>8) - int(g1>>8), int(b0>>8) - int(b1>>8)} {
				se += float64(d * d)
				n++
			}
		}
	}
	if se == 0 {
		return math.Inf(1)
	}
	return 10 * math.Log10(255*255*n/se)
}

// Corpus walks the files with one of the given suffixes below the given
// subdirectories of $IMG_CORPUS, a checkout of imazen/codec-corpus. The test
// is skipped when the variable is unset.
func Corpus(t testing.TB, suffixes []string, dirs []string, fn func(path string, data []byte)) {
	root := os.Getenv("IMG_CORPUS")
	if root == "" {
		t.Skip("IMG_CORPUS not set")
	}
	n := 0
	for _, d := range dirs {
		filepath.WalkDir(filepath.Join(root, d), func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return nil
			}
			ok := len(suffixes) == 0
			for _, s := range suffixes {
				ok = ok || strings.HasSuffix(strings.ToLower(p), s)
			}
			if !ok {
				return nil
			}
			data, err := os.ReadFile(p)
			if err == nil {
				n++
				rel, _ := filepath.Rel(root, p)
				fn(rel, data)
			}
			return nil
		})
	}
	if n == 0 {
		t.Fatalf("no corpus files in %v", dirs)
	}
	t.Logf("%d corpus files", n)
}
