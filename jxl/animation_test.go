package jxl

import (
	"bytes"
	"image"
	"image/color"
	"os"
	"testing"
)

// frames.jxl holds three pictures that libjxl wrote without loss.
func TestAnimation(t *testing.T) {
	data, err := os.ReadFile("testdata/frames.jxl")
	if err != nil {
		t.Fatal(err)
	}
	a, err := DecodeAll(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Image) != 3 || len(a.Delay) != 3 {
		t.Fatalf("%d images and %d delays, want 3", len(a.Image), len(a.Delay))
	}
	first := func(x, y int) color.RGBA {
		return color.RGBA{uint8(x * 9), uint8(y * 12), uint8((x + y) * 5), 255}
	}
	want := []func(x, y int) color.RGBA{
		first,
		func(x, y int) color.RGBA {
			c := first(x, y)
			return color.RGBA{255 - c.R, 255 - c.G, 255 - c.B, 255}
		},
		func(x, y int) color.RGBA { return first((x+27-5)%27, y) },
	}
	for i, m := range a.Image {
		if m.Bounds() != image.Rect(0, 0, 27, 20) {
			t.Fatalf("frame %d has bounds %v", i, m.Bounds())
		}
		for y := range 20 {
			for x := range 27 {
				if got := color.RGBAModel.Convert(m.At(x, y)); got != want[i](x, y) {
					t.Fatalf("frame %d at (%d, %d): got %v, want %v", i, x, y, got, want[i](x, y))
				}
			}
		}
	}
	m, err := DecodeBytes(data)
	if err != nil {
		t.Fatal(err)
	}
	if got := color.RGBAModel.Convert(m.At(3, 4)); got != first(3, 4) {
		t.Fatalf("Decode does not return the first frame: %v", got)
	}
}
