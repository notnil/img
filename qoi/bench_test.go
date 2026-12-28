package qoi

import (
	"testing"

	"github.com/notnil/img/internal/testimg"
)

func BenchmarkDecode(b *testing.B) { testimg.BenchDecode(b, Encode, DecodeBytes) }

func BenchmarkEncode(b *testing.B) { testimg.BenchEncode(b, Encode) }
