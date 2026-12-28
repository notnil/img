package heic

import (
	"image/png"
	"io"
	"os"
	"testing"
)

func BenchmarkDecode(b *testing.B) {
	data, err := os.ReadFile(os.Getenv("IMG_BENCH_FILE"))
	if err != nil {
		b.Skip("IMG_BENCH_FILE is not set")
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := DecodeBytes(data); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEncode(b *testing.B) {
	f, err := os.Open(os.Getenv("IMG_BENCH_PNG"))
	if err != nil {
		b.Skip("IMG_BENCH_PNG is not set")
	}
	defer f.Close()
	m, err := png.Decode(f)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := Encode(io.Discard, m, nil); err != nil {
			b.Fatal(err)
		}
	}
}
