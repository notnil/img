package avif

import (
	"bytes"
	"fmt"
	"image"
	"strings"
	"testing"

	"github.com/notnil/img/internal/testimg"
)

func encode(t testing.TB, m image.Image, o *Options) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := Encode(&b, m, o); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestRoundTrip(t *testing.T) {
	for _, size := range [][2]int{{1, 1}, {2, 3}, {17, 9}, {65, 130}, {200, 131}} {
		for name, m := range testimg.All(size[0], size[1]) {
			for _, o := range []Options{{}, {Quality: 90, FullChroma: true, Effort: 1}, {Quality: 95, Effort: 3}, {Lossless: true}} {
				label := fmt.Sprintf("%s %v %+v", name, size, o)
				data := encode(t, m, &o)
				got, err := DecodeBytes(data)
				if err != nil {
					t.Fatalf("%s: %v", label, err)
				}
				c, err := DecodeConfig(bytes.NewReader(data))
				if err != nil || c.Width != size[0] || c.Height != size[1] {
					t.Fatalf("%s: config %+v %v", label, c, err)
				}
				if o.Lossless && !strings.Contains(name, "64") && name != "Gray16" {
					tol := 0
					if name == "RGBAalpha" {
						tol = 256 // premultiplied colour is not exact to begin with
					}
					if err := testimg.Equal(got, m, tol); err != nil {
						t.Fatalf("%s: %v", label, err)
					}
					continue
				}
				if strings.Contains(name, "alpha") || strings.Contains(name, "Paletted") || size[0] < 60 {
					continue
				}
				least := 27.0
				if o.Quality >= 90 {
					least = 32
				}
				if p := testimg.PSNR(got, m); p < least {
					t.Errorf("%s: PSNR %.1f", label, p)
				}
			}
		}
	}
}

func TestWorkers(t *testing.T) {
	m := testimg.Photo(500, 400, 1)
	want := encode(t, m, &Options{Workers: 1})
	for w := 2; w < 6; w++ {
		if !bytes.Equal(encode(t, m, &Options{Workers: w}), want) {
			t.Fatalf("%d workers give another file", w)
		}
	}
}

func FuzzDecode(f *testing.F) {
	for _, m := range testimg.All(19, 17) {
		for _, o := range []*Options{nil, {Lossless: true}, {Quality: 95, Effort: 3}} {
			f.Add(encode(f, m, o))
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if c, err := DecodeConfig(bytes.NewReader(data)); err != nil || c.Width*c.Height > 1<<20 {
			return
		}
		DecodeBytes(data)
	})
}
