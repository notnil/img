package gif

import (
	"bytes"
	"image"
	"image/color"
	stdgif "image/gif"
	"path/filepath"
	"testing"

	"github.com/notnil/img/internal/testimg"
)

func few(w, h, n int) *image.NRGBA {
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range w * h {
		c := i / 7 % n
		m.Pix[4*i], m.Pix[4*i+1], m.Pix[4*i+2], m.Pix[4*i+3] = byte(c*3), byte(c), byte(255-c), 255
		if c == 1 {
			copy(m.Pix[4*i:], []byte{0, 0, 0, 0})
		}
	}
	return m
}

func TestLossless(t *testing.T) {
	for _, n := range []int{1, 2, 3, 5, 17, 255, 256} {
		for _, s := range [][2]int{{1, 1}, {64, 33}, {900, 700}} {
			m := few(s[0], s[1], n)
			var b bytes.Buffer
			if err := Encode(&b, m, nil); err != nil {
				t.Fatal(err)
			}
			enc := b.Bytes()
			got, err := DecodeBytes(enc)
			if err != nil {
				t.Fatal(err)
			}
			if err := testimg.Equal(m, got, 0); err != nil {
				t.Fatalf("%d colours %v: %v", n, s, err)
			}
			std, err := stdgif.Decode(bytes.NewReader(enc))
			if err != nil {
				t.Fatalf("%d colours %v: stdlib: %v", n, s, err)
			}
			if err := testimg.Equal(m, std, 0); err != nil {
				t.Fatalf("%d colours %v: stdlib: %v", n, s, err)
			}
		}
	}
}

func TestQuantize(t *testing.T) {
	m := testimg.Photo(900, 700, 3)
	for _, o := range []*Options{nil, {Dither: true}, {NumColors: 16}, {NumColors: 1}} {
		var a, b bytes.Buffer
		if err := Encode(&a, m, o); err != nil {
			t.Fatal(err)
		}
		one := Options{Workers: 1}
		if o != nil {
			one = *o
			one.Workers = 1
		}
		if err := Encode(&b, m, &one); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a.Bytes(), b.Bytes()) {
			t.Errorf("%+v: output depends on the number of workers", o)
		}
		got, err := Decode(&a)
		if err != nil {
			t.Fatal(err)
		}
		if p := testimg.PSNR(m, got); o == nil && p < 32 {
			t.Errorf("PSNR %.1f", p)
		}
	}
	for name, m := range testimg.All(31, 17) {
		var b bytes.Buffer
		if err := Encode(&b, m, nil); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := Decode(&b); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestAnimation(t *testing.T) {
	g := &GIF{LoopCount: 3, Config: image.Config{Width: 40, Height: 30}}
	for i := range 4 {
		p := image.NewPaletted(image.Rect(i, i, 20+i, 10+i), color.Palette{color.RGBA{A: 255}, color.RGBA{R: uint8(i), A: 255}, color.RGBA{}})
		for j := range p.Pix {
			p.Pix[j] = byte((i + j) % 3)
		}
		g.Image, g.Delay, g.Disposal = append(g.Image, p), append(g.Delay, i), append(g.Disposal, DisposalBackground)
	}
	var b bytes.Buffer
	if err := EncodeAll(&b, g); err != nil {
		t.Fatal(err)
	}
	enc := b.Bytes()
	ours, err := DecodeAll(bytes.NewReader(enc))
	if err != nil {
		t.Fatal(err)
	}
	std, err := stdgif.DecodeAll(bytes.NewReader(enc))
	if err != nil {
		t.Fatal(err)
	}
	same(t, "animation", ours, (*GIF)(std))
	for i := range g.Image {
		if err := testimg.Equal(g.Image[i], ours.Image[i], 0); err != nil || ours.Image[i].Rect != g.Image[i].Rect {
			t.Fatal(i, err)
		}
	}
}

func same(t *testing.T, name string, a, b *GIF) {
	t.Helper()
	if len(a.Image) != len(b.Image) || a.LoopCount != b.LoopCount || a.Config.Width != b.Config.Width || a.BackgroundIndex != b.BackgroundIndex {
		t.Errorf("%s: %d frames loop %d background %d, stdlib %d, %d, %d", name, len(a.Image), a.LoopCount, a.BackgroundIndex, len(b.Image), b.LoopCount, b.BackgroundIndex)
		return
	}
	for i := range a.Image {
		x, y := a.Image[i], b.Image[i]
		if x.Rect != y.Rect || !bytes.Equal(x.Pix, y.Pix) || a.Delay[i] != b.Delay[i] || a.Disposal[i] != b.Disposal[i] {
			t.Errorf("%s: frame %d differs from stdlib", name, i)
			return
		}
		if err := testimg.Equal(x, y, 0); err != nil {
			t.Errorf("%s: frame %d: %v", name, i, err)
			return
		}
	}
}

func TestCorpus(t *testing.T) {
	testimg.Corpus(t, []string{".gif"}, []string{"gif-conformance", "image-rs/test-images/gif", "zune"}, func(p string, data []byte) {
		ours, err := DecodeAll(bytes.NewReader(data))
		std, stdErr := stdgif.DecodeAll(bytes.NewReader(data))
		switch {
		case err != nil && stdErr == nil:
			t.Errorf("%s: %v", p, err)
		case err == nil && stdErr != nil:
			t.Logf("%s: only ours; stdlib: %v", filepath.Base(p), stdErr)
		case err == nil:
			same(t, p, ours, (*GIF)(std))
		}
	})
}

func FuzzDecode(f *testing.F) {
	var b bytes.Buffer
	Encode(&b, few(20, 13, 9), nil)
	f.Add(b.Bytes())
	f.Fuzz(func(t *testing.T, data []byte) {
		if c, err := DecodeConfig(bytes.NewReader(data)); err != nil || c.Width*c.Height > 1<<20 {
			return
		}
		ours, err := DecodeAll(bytes.NewReader(data))
		if err != nil {
			return
		}
		if std, err := stdgif.DecodeAll(bytes.NewReader(data)); err == nil {
			same(t, "fuzz", ours, (*GIF)(std))
		}
	})
}
