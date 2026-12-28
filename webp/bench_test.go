package webp

import (
	"image"
	"io"
	"testing"

	"github.com/notnil/img/internal/testimg"
)

func encodeDefault(w io.Writer, m image.Image) error { return Encode(w, m, nil) }

func BenchmarkDecode(b *testing.B) { testimg.BenchDecode(b, encodeDefault, DecodeBytes) }

func BenchmarkEncode(b *testing.B) { testimg.BenchEncode(b, encodeDefault) }

func encodeLossless(w io.Writer, m image.Image) error {
	return Encode(w, m, &Options{Lossless: true})
}

func BenchmarkDecodeLossless(b *testing.B) { testimg.BenchDecode(b, encodeLossless, DecodeBytes) }

func BenchmarkEncodeLossless(b *testing.B) { testimg.BenchEncode(b, encodeLossless) }
