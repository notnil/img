package heic

import (
	"os"
	"testing"
)

func BenchmarkDecode(b *testing.B) {
	p := os.Getenv("IMG_BENCH")
	if p == "" {
		b.Skip("IMG_BENCH does not name a file")
	}
	data, err := os.ReadFile(p)
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := DecodeBytes(data); err != nil {
			b.Fatal(err)
		}
	}
}
