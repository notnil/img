package jxl

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"testing"

	"github.com/notnil/img/internal/testimg"
)

func encode(t testing.TB, m image.Image, o *Options) []byte {
	var b bytes.Buffer
	if err := Encode(&b, m, o); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func images(w, h int) map[string]image.Image {
	all := testimg.All(w, h)
	all["photo"] = testimg.Photo(w, h, 1)
	flat := image.NewNRGBA(image.Rect(0, 0, w, h))
	few := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			few.Set(x, y, color.RGBA{uint8(x / 7 * 30), uint8(y / 5 % 2 * 200), 7, 255})
		}
	}
	all["flat"], all["few"] = flat, few
	return all
}

func TestLossless(t *testing.T) {
	for _, size := range [][2]int{{1, 1}, {3, 2}, {8, 8}, {40, 31}, {256, 256}, {257, 100}, {600, 270}} {
		for name, m := range images(size[0], size[1]) {
			for effort := 1; effort <= 3; effort++ {
				if size[0] == 600 && (effort > 2 || name != "photo" && name != "few") {
					continue
				}
				t.Run(fmt.Sprintf("%s/%dx%d/%d", name, size[0], size[1], effort), func(t *testing.T) {
					t.Parallel()
					b := encode(t, m, &Options{Lossless: true, Effort: effort})
					got, err := DecodeBytes(b)
					if err != nil {
						t.Fatal(err)
					}
					want := m
					switch m.(type) {
					case *image.Gray, *image.Gray16, *image.NRGBA64:
					default:
						// Files do not have premultiplied colors.
						var n draw.Image = image.NewNRGBA(m.Bounds())
						if _, ok := m.(*image.RGBA64); ok {
							n = image.NewNRGBA64(m.Bounds())
						}
						for y := m.Bounds().Min.Y; y < m.Bounds().Max.Y; y++ {
							for x := m.Bounds().Min.X; x < m.Bounds().Max.X; x++ {
								n.Set(x, y, m.At(x, y))
							}
						}
						want = n
					}
					if err := testimg.Equal(got, want, 0); err != nil {
						t.Fatal(err)
					}
				})
			}
		}
	}
}

func TestWorkers(t *testing.T) {
	m := testimg.Photo(700, 600, 3)
	for _, o := range []Options{{Lossless: true}, {Lossless: true, Effort: 1}, {}, {Quality: 40, Effort: 3}} {
		o.Workers = 1
		a := encode(t, m, &o)
		o.Workers = 7
		if !bytes.Equal(a, encode(t, m, &o)) {
			t.Errorf("%+v: output depends on the number of workers", o)
		}
	}
}

func TestLossy(t *testing.T) {
	for _, size := range [][2]int{{1, 1}, {8, 8}, {40, 31}, {256, 256}, {257, 100}, {600, 270}} {
		for name, m := range images(size[0], size[1]) {
			for _, q := range []int{10, 90, 100} {
				t.Run(fmt.Sprintf("%s/%dx%d/%d", name, size[0], size[1], q), func(t *testing.T) {
					t.Parallel()
					got, err := DecodeBytes(encode(t, m, &Options{Quality: q}))
					if err != nil {
						t.Fatal(err)
					}
					if p := testimg.PSNR(got, m); p < map[int]float64{10: 15, 90: 25, 100: 33}[q] {
						t.Errorf("PSNR %.1f", p)
					}
				})
			}
		}
	}
}
