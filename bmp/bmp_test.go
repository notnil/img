package bmp

import (
	"bytes"
	"image/color"
	"testing"

	"github.com/notnil/img/internal/testimg"
)

func TestRoundTrip(t *testing.T) {
	for _, s := range [][2]int{{1, 1}, {5, 3}, {97, 60}, {1201, 700}} {
		for name, m := range testimg.All(s[0], s[1]) {
			var b bytes.Buffer
			if err := Encode(&b, m); err != nil {
				t.Fatal(err)
			}
			got, err := Decode(&b)
			if err != nil {
				t.Fatalf("%s %v: %v", name, s, err)
			}
			b8 := m.Bounds()
			for y := range min(s[1], 80) {
				for x := range s[0] {
					w := color.NRGBAModel.Convert(m.At(b8.Min.X+x, b8.Min.Y+y)).(color.NRGBA)
					g := color.NRGBAModel.Convert(got.At(x, y)).(color.NRGBA)
					if w != g && w.A != 0 {
						t.Fatalf("%s %v (%d,%d): %v want %v", name, s, x, y, g, w)
					}
				}
			}
		}
	}
}

func TestCorpus(t *testing.T) {
	testimg.Corpus(t, []string{".bmp"}, []string{"bmp-conformance/valid"}, func(p string, data []byte) {
		if _, err := DecodeBytes(data); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	})
	testimg.Corpus(t, []string{".bmp"}, []string{"bmp-conformance", "image-rs/test-images/bmp"}, func(p string, data []byte) {
		if c, err := DecodeConfig(bytes.NewReader(data)); err == nil && c.Width*c.Height < 1<<24 {
			DecodeBytes(data)
		}
	})
}

func FuzzDecode(f *testing.F) {
	for _, m := range testimg.All(9, 7) {
		var b bytes.Buffer
		Encode(&b, m)
		f.Add(b.Bytes())
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if c, err := DecodeConfig(bytes.NewReader(data)); err != nil || c.Width*c.Height > 1<<20 {
			return
		}
		DecodeBytes(data)
	})
}
