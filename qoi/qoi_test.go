package qoi

import (
	"bytes"
	"image/color"
	"testing"

	"github.com/notnil/img/internal/testimg"
	"github.com/notnil/img/png"
)

func TestHash(t *testing.T) {
	for i := range uint32(1 << 20) {
		px := i * 0x9E3779B1
		r, g, b, a := px&255, px>>8&255, px>>16&255, px>>24
		if hash(px) != (r*3+g*5+b*7+a*11)%64 {
			t.Fatalf("%08x", px)
		}
	}
}

func TestRoundTrip(t *testing.T) {
	for _, s := range [][2]int{{1, 1}, {5, 3}, {97, 60}, {1201, 1000}} {
		for name, m := range testimg.All(s[0], s[1]) {
			if s[0] > 1000 && name != "RGBA" && name != "NRGBAalpha" && name != "Paletted2" {
				continue
			}
			var b bytes.Buffer
			if err := Encode(&b, m); err != nil {
				t.Fatal(err)
			}
			got, err := Decode(bytes.NewReader(b.Bytes()))
			if err != nil {
				t.Fatalf("%s %v: %v", name, s, err)
			}
			b8 := m.Bounds()
			for y := range s[1] {
				for x := range s[0] {
					w := color.NRGBAModel.Convert(m.At(b8.Min.X+x, b8.Min.Y+y))
					g := got.At(x, y)
					if w != g && w.(color.NRGBA).A != 0 {
						t.Fatalf("%s %v (%d,%d): %v want %v", name, s, x, y, g, w)
					}
				}
			}
		}
	}
}

func TestCorpus(t *testing.T) {
	refs := map[string][]byte{}
	testimg.Corpus(t, []string{".qoi", ".png"}, []string{"qoi-benchmark"}, func(p string, data []byte) { refs[p] = data })
	for p, data := range refs {
		if len(p) > 4 && p[len(p)-4:] == ".qoi" {
			m, err := DecodeBytes(data)
			if err != nil {
				t.Errorf("%s: %v", p, err)
				continue
			}
			if ref, ok := refs[p[:len(p)-4]+".png"]; ok {
				r, err := png.DecodeBytes(ref)
				if err != nil {
					t.Fatal(err)
				}
				if err := testimg.Equal(m, r, 0); err != nil {
					t.Errorf("%s: %v", p, err)
				}
			}
		}
	}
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
		m, err := DecodeBytes(data)
		if err != nil {
			return
		}
		var b bytes.Buffer
		if err := Encode(&b, m); err != nil {
			t.Fatal(err)
		}
		m2, err := DecodeBytes(b.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		if err := testimg.Equal(m2, m, 0); err != nil {
			t.Fatal(err)
		}
	})
}
