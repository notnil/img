package tiff

import (
	"bytes"
	"image"
	"image/color"
	"testing"

	"github.com/notnil/img/internal/testimg"
)

var allOptions = []*Options{
	nil,
	{Compression: LZW}, {Compression: LZW, Predictor: true},
	{Compression: Deflate}, {Compression: Deflate, Predictor: true, Level: 1},
	{Compression: PackBits},
}

func TestRoundTrip(t *testing.T) {
	for _, s := range [][2]int{{1, 1}, {5, 3}, {97, 60}, {801, 500}} {
		for name, m := range testimg.All(s[0], s[1]) {
			for _, o := range allOptions {
				var b bytes.Buffer
				if err := Encode(&b, m, o); err != nil {
					t.Fatal(err)
				}
				got, err := Decode(&b)
				if err != nil {
					t.Fatalf("%s %v %+v: %v", name, s, o, err)
				}
				// Premultiplying a low alpha costs up to one level of 257.
				tol := 0
				switch m.(type) {
				case *image.RGBA, *image.RGBA64, *image.NRGBA, *image.NRGBA64, *image.Gray, *image.Gray16, *image.CMYK, *image.Paletted:
				default:
					tol = 0x101
				}
				if err := testimg.Equal(m, got, tol); err != nil {
					t.Fatalf("%s %v %+v: %v", name, s, o, err)
				}
			}
		}
	}
}

func TestGroup4(t *testing.T) {
	m := image.NewGray(image.Rect(0, 0, 333, 200))
	for y := range 200 {
		for x := range 333 {
			if (x-150)*(x-150)+(y-90)*(y-90) < 80*80 || x%50 < 3 {
				m.Pix[y*m.Stride+x] = 255
			}
		}
	}
	var b bytes.Buffer
	if err := Encode(&b, m, &Options{Compression: Group4}); err != nil {
		t.Fatal(err)
	}
	got, err := Decode(&b)
	if err != nil {
		t.Fatal(err)
	}
	if err := testimg.Equal(m, got, 0); err != nil {
		t.Fatal(err)
	}
}

// The files here use features we reject on purpose.
func TestCorpus(t *testing.T) {
	testimg.Corpus(t, []string{".tif", ".tiff"}, []string{"tiff-conformance"}, func(p string, data []byte) {
		c, err := DecodeConfig(bytes.NewReader(data))
		if err != nil || c.Width*c.Height > 1<<26 {
			return
		}
		m, err := DecodeBytes(data)
		if err != nil {
			return
		}
		if m.Bounds().Dx() != c.Width || m.Bounds().Dy() != c.Height {
			t.Errorf("%s: config disagrees with image", p)
		}
		DecodeAll(bytes.NewReader(data))
	})
}

func FuzzDecode(f *testing.F) {
	for _, m := range testimg.All(9, 7) {
		for _, o := range append(allOptions, &Options{Compression: Group4}) {
			var b bytes.Buffer
			Encode(&b, m, o)
			f.Add(b.Bytes())
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if c, err := DecodeConfig(bytes.NewReader(data)); err != nil || c.Width*c.Height > 1<<20 {
			return
		}
		DecodeBytes(data)
	})
}

// YCbCr pixels may have more samples than three, which once read past the end
// of a row.
func TestYCbCrExtraSamples(t *testing.T) {
	m := image.NewNRGBA(image.Rect(0, 0, 33, 9))
	for i := range m.Pix {
		m.Pix[i] = 128
	}
	var b bytes.Buffer
	if err := Encode(&b, m, &Options{Compression: Uncompressed}); err != nil {
		t.Fatal(err)
	}
	rgb := []byte{6, 1, 3, 0, 1, 0, 0, 0, 2, 0} // photometric interpretation 2
	if bytes.Count(b.Bytes(), rgb) != 1 {
		t.Fatal("the photometric tag is not where it should be")
	}
	data := bytes.Replace(b.Bytes(), rgb, []byte{6, 1, 3, 0, 1, 0, 0, 0, 6, 0}, 1)
	got, err := DecodeBytes(data)
	if err != nil {
		t.Fatal(err)
	}
	if c := color.RGBAModel.Convert(got.At(32, 8)); c != (color.RGBA{128, 128, 128, 255}) {
		t.Errorf("last pixel is %v", c)
	}
}
