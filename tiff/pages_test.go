package tiff

import (
	"bytes"
	"image/color"
	"os"
	"testing"
)

// pages.tif holds three LZW pages of different kinds and sizes that libtiff
// wrote.
func TestPages(t *testing.T) {
	data, err := os.ReadFile("testdata/pages.tif")
	if err != nil {
		t.Fatal(err)
	}
	pages, err := DecodeAll(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		w, h int
		at   func(x, y int) color.RGBA
	}{
		{27, 20, func(x, y int) color.RGBA {
			return color.RGBA{uint8(x * 9), uint8(y * 12), uint8((x + y) * 5), 255}
		}},
		{27, 20, func(x, y int) color.RGBA {
			v := uint8(x * y)
			return color.RGBA{v, v, v, 255}
		}},
		{19, 11, func(x, y int) color.RGBA {
			return color.RGBA{255 - uint8(x*9), 255 - uint8(y*12), 255 - uint8((x+y)*5), 255}
		}},
	}
	if len(pages) != len(want) {
		t.Fatalf("%d pages, want %d", len(pages), len(want))
	}
	for i, m := range pages {
		b := m.Bounds()
		if b.Dx() != want[i].w || b.Dy() != want[i].h {
			t.Fatalf("page %d has bounds %v", i, b)
		}
		for y := range b.Dy() {
			for x := range b.Dx() {
				if got := color.RGBAModel.Convert(m.At(x, y)); got != want[i].at(x, y) {
					t.Fatalf("page %d at (%d, %d): got %v, want %v", i, x, y, got, want[i].at(x, y))
				}
			}
		}
	}
}
