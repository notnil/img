package png

import (
	"bytes"
	"os"
	"testing"

	"github.com/notnil/img/internal/testimg"
)

func benchInput(b *testing.B) []byte {
	if f := os.Getenv("IMG_BENCH_FILE"); f != "" {
		data, err := os.ReadFile(f)
		if err != nil {
			b.Fatal(err)
		}
		return data
	}
	var buf bytes.Buffer
	Encode(&buf, testimg.Photo(1500, 1000, 1), nil)
	return buf.Bytes()
}

func BenchmarkDecode(b *testing.B) {
	data := benchInput(b)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := DecodeBytes(data); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEncode(b *testing.B) {
	m, err := DecodeBytes(benchInput(b))
	if err != nil {
		b.Fatal(err)
	}
	for _, l := range []struct {
		name string
		l    Level
	}{{"Fast", Fast}, {"Default", Default}, {"Best", Best}} {
		b.Run(l.name, func(b *testing.B) {
			b.ReportAllocs()
			var buf bytes.Buffer
			for b.Loop() {
				buf.Reset()
				Encode(&buf, m, &Options{Level: l.l})
			}
		})
	}
}
