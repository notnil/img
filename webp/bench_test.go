package webp

import (
	"bytes"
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

func BenchmarkEncodeLossless(b *testing.B) {
	data, err := os.ReadFile(os.Getenv("IMG_BENCH_FILE"))
	if err != nil {
		b.Skip("IMG_BENCH_FILE is not set")
	}
	m, err := DecodeBytes(data)
	if err != nil {
		b.Fatal(err)
	}
	var buf bytes.Buffer
	b.ReportAllocs()
	for b.Loop() {
		buf.Reset()
		if err := Encode(&buf, m, &Options{Lossless: true}); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(buf.Len()), "size")
}

func BenchmarkEncodeLossy(b *testing.B) {
	data, err := os.ReadFile(os.Getenv("IMG_BENCH_FILE"))
	if err != nil {
		b.Skip("IMG_BENCH_FILE is not set")
	}
	m, err := DecodeBytes(data)
	if err != nil {
		b.Fatal(err)
	}
	var buf bytes.Buffer
	b.ReportAllocs()
	for b.Loop() {
		buf.Reset()
		if err := Encode(&buf, m, nil); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(buf.Len()), "size")
}
