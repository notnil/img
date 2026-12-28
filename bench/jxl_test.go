package main

import (
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"testing"

	gen "github.com/gen2brain/jxl"
	"github.com/notnil/img/jxl"
)

// distance is the root mean square and the largest difference of samples of
// 16 bits.
func distance(a, b image.Image) (rms float64, worst int) {
	r := a.Bounds()
	if r.Size() != b.Bounds().Size() {
		return math.Inf(1), 65535
	}
	sum := 0.0
	for y := range r.Dy() {
		for x := range r.Dx() {
			p, q := a.(image.RGBA64Image).RGBA64At(x, y), b.(image.RGBA64Image).RGBA64At(x, y)
			for _, d := range [4]int{
				int(p.R) - int(q.R), int(p.G) - int(q.G), int(p.B) - int(q.B), int(p.A) - int(q.A),
			} {
				worst = max(worst, d, -d)
				sum += float64(d * d)
			}
		}
	}
	return math.Sqrt(sum / float64(4*r.Dx()*r.Dy())), worst
}

// jxlDiffers has the files where the other decoder gives another image by
// design. Without a color management system it returns linear light for lossy
// images with an ICC profile, where we return sRGB, and it leaves out the
// black channel of CMYK images.
var jxlDiffers = map[string]bool{
	"cmyk_layers.jxl": true,
	"grayscale.jxl":   true, "grayscale_5.jxl": true,
	"patches.jxl": true, "patches_5.jxl": true,
	"progressive.jxl": true, "progressive_5.jxl": true,
}

// TestJXLCorpus compares images with those of gen2brain/jxl.
func TestJXLCorpus(t *testing.T) {
	files, _ := filepath.Glob(os.Getenv("IMG_CORPUS") + "/jxl/*/*.jxl")
	if len(files) == 0 {
		t.Skip("IMG_CORPUS is not set")
	}
	for _, p := range files {
		name := filepath.Base(p)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			got, err := jxl.DecodeBytes(b)
			f, _ := os.Open(p)
			defer f.Close()
			want, wantErr := gen.Decode(f, gen.Options{Level: 10})
			if wantErr != nil {
				t.Logf("gen2brain fails (%v), we return %v", wantErr, err)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			rms, worst := distance(got, want)
			msg := fmt.Sprintf("%T %v rms %.1f worst %d", got, got.Bounds().Size(), rms, worst)
			if rms > 260 && !jxlDiffers[name] {
				t.Error(msg)
			} else {
				t.Log(msg)
			}
		})
	}
}
