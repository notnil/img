package testimg

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"os"
	"testing"
)

// BenchImage returns the image to benchmark encoders with: the PNG file named
// by $IMG_BENCH_PNG, or else a synthetic photo.
func BenchImage(b *testing.B) image.Image {
	name := os.Getenv("IMG_BENCH_PNG")
	if name == "" {
		return Photo(1500, 1000, 1)
	}
	f, err := os.Open(name)
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()
	m, err := png.Decode(f)
	if err != nil {
		b.Fatal(err)
	}
	return m
}

// BenchEncode measures encode and reports the size of the file it makes.
func BenchEncode(b *testing.B, encode func(io.Writer, image.Image) error) {
	m := BenchImage(b)
	var buf bytes.Buffer
	b.ReportAllocs()
	for b.Loop() {
		buf.Reset()
		if err := encode(&buf, m); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(buf.Len()), "size")
}

// BenchDecode measures decode with the file named by $IMG_BENCH_FILE, or else
// with what encode makes of BenchImage.
func BenchDecode(b *testing.B, encode func(io.Writer, image.Image) error, decode func([]byte) (image.Image, error)) {
	var data []byte
	if name := os.Getenv("IMG_BENCH_FILE"); name != "" {
		var err error
		if data, err = os.ReadFile(name); err != nil {
			b.Fatal(err)
		}
	} else {
		var buf bytes.Buffer
		if err := encode(&buf, BenchImage(b)); err != nil {
			b.Fatal(err)
		}
		data = buf.Bytes()
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := decode(data); err != nil {
			b.Fatal(err)
		}
	}
}
