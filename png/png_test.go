package png

import (
	"bytes"
	"image"
	"image/color"
	stdpng "image/png"
	"math/rand"
	"reflect"
	"testing"

	"github.com/notnil/img/internal/testimg"
)

func TestRoundTrip(t *testing.T) {
	for _, size := range [][2]int{{1, 1}, {7, 3}, {33, 40}, {200, 61}, {701, 499}} {
		for name, m := range testimg.All(size[0], size[1]) {
			for _, l := range []Level{Default, Fast, Best, Store} {
				if size[0] > 500 && l == Best {
					continue
				}
				var b bytes.Buffer
				if err := Encode(&b, m, &Options{Level: l}); err != nil {
					t.Fatal(name, err)
				}
				enc := b.Bytes()
				ref, err := stdpng.Decode(bytes.NewReader(enc))
				if err != nil {
					t.Fatalf("%s %v level %d: stdlib: %v", name, size, l, err)
				}
				// Go's own unpremultiply may round differently by one step.
				if err := testimg.Equal(ref, m, 0x101); err != nil {
					t.Fatalf("%s %v level %d: %v", name, size, l, err)
				}
				got, err := DecodeBytes(enc)
				if err != nil {
					t.Fatalf("%s %v level %d: %v", name, size, l, err)
				}
				if !reflect.DeepEqual(got, ref) {
					t.Fatalf("%s %v level %d: %T differs from stdlib %T: %v", name, size, l, got, ref, testimg.Equal(got, ref, 0))
				}
				cfg, err := DecodeConfig(bytes.NewReader(enc))
				if err != nil || cfg.Width != size[0] || cfg.Height != size[1] || !reflect.DeepEqual(cfg.ColorModel, ref.ColorModel()) {
					t.Fatalf("%s: config %+v %v", name, cfg, err)
				}
			}
		}
	}
}

func TestWorkersDoNotChangeOutput(t *testing.T) {
	m := testimg.Photo(900, 700, 3)
	var a, b bytes.Buffer
	Encode(&a, m, &Options{Workers: 1})
	Encode(&b, m, &Options{Workers: 7})
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatal("output depends on Workers")
	}
}

func TestKernels(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for iter := range 4000 {
		px := 1 + r.Intn(90)
		mk := func(n int) []byte {
			b := make([]byte, n)
			switch iter % 3 {
			case 0:
				r.Read(b)
			case 1:
				for i := range b {
					b[i] = byte(r.Intn(4)) - 2
				}
			default:
				for i := range b {
					b[i] = byte(100 + r.Intn(12))
				}
			}
			return b
		}
		for ft := byte(0); ft <= ftPaeth; ft++ {
			for _, bpp := range []int{1, 2, 3, 4, 6, 8} {
				cur, prev := mk(px*bpp), mk(px*bpp)
				a, b := make([]byte, px*bpp), make([]byte, px*bpp)
				sa := filterRow(ft, a, cur, prev, bpp)
				sb := filterScalar(ft, b, cur, prev, bpp, 0)
				if sa != sb || !bytes.Equal(a, b) {
					t.Fatalf("filter %d bpp %d n %d: sums %d %d", ft, bpp, px, sa, sb)
				}
				unfilter(ft, a, a, prev, bpp)
				if !bytes.Equal(a, cur) {
					t.Fatalf("unfilter %d bpp %d n %d", ft, bpp, px)
				}
			}
			src, prev := mk(3*px), mk(4*px)
			a, b := make([]byte, 4*px), make([]byte, 4*px)
			unfilterRGB(ft, a, src, prev)
			unfilterRGBScalar(ft, b, src, prev)
			if !bytes.Equal(a, b) {
				t.Fatalf("unfilterRGB %d n %d", ft, px)
			}
		}
		src := mk(4 * px)
		a, b := make([]byte, 3*px), make([]byte, 3*px)
		packRGB(a, src)
		packRGBScalar(b, src)
		if !bytes.Equal(a, b) {
			t.Fatal("packRGB")
		}
	}
}

func compareStd(t testing.TB, name string, data []byte) {
	ref, refErr := stdpng.Decode(bytes.NewReader(data))
	got, err := DecodeBytes(data)
	if (err == nil) != (refErr == nil) {
		t.Errorf("%s: err %v, stdlib %v", name, err, refErr)
		return
	}
	if err != nil {
		return
	}
	if reflect.TypeOf(got) != reflect.TypeOf(ref) {
		t.Errorf("%s: %T, stdlib %T", name, got, ref)
	}
	if err := testimg.Equal(got, ref, 0); err != nil {
		t.Errorf("%s: %v", name, err)
	}
}

func TestCorpus(t *testing.T) {
	testimg.Corpus(t, nil, []string{"pngsuite", "png-conformance", "png-idot", "image-rs/test-images/png", "zune/fuzz-corpus/png", "gb82-sc"}, func(p string, data []byte) {
		if len(data) > 8 && string(data[:8]) == signature {
			compareStd(t, p, data)
		}
	})
}

func FuzzDecode(f *testing.F) {
	for _, m := range testimg.All(9, 7) {
		var b bytes.Buffer
		Encode(&b, m, nil)
		f.Add(b.Bytes())
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if c, err := stdpng.DecodeConfig(bytes.NewReader(data)); err != nil || c.Width*c.Height > 1<<20 {
			DecodeConfig(bytes.NewReader(data))
			return
		}
		compareStd(t, "input", data)
	})
}

var _ = color.Black
var _ image.Image
