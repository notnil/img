package avif

import (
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
