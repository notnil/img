package pix

import (
	"bytes"
	"math/rand"
	"testing"
)

func TestKernels(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for n := range 100 {
		s3, s4 := make([]byte, 3*n), make([]byte, 4*n)
		r.Read(s3)
		r.Read(s4)
		for _, swap := range []bool{false, true} {
			a, b := make([]byte, 4*n), make([]byte, 4*n)
			Expand(a, s3, swap)
			expandScalar(b, s3, swap)
			if !bytes.Equal(a, b) {
				t.Fatal("expand", n)
			}
			a, b = make([]byte, 3*n), make([]byte, 3*n)
			Squeeze(a, s4, swap)
			squeezeScalar(b, s4, swap)
			if !bytes.Equal(a, b) {
				t.Fatal("squeeze", n)
			}
		}
		a, b := make([]byte, 4*n), make([]byte, 4*n)
		SwapRB(a, s4)
		swapScalar(b, s4)
		if !bytes.Equal(a, b) {
			t.Fatal("swap", n)
		}
	}
}

func BenchmarkSqueeze(b *testing.B) {
	src, dst := make([]byte, 4<<16), make([]byte, 3<<16)
	b.SetBytes(4 << 16)
	for b.Loop() {
		Squeeze(dst, src, false)
	}
}

func BenchmarkOpaque(b *testing.B) {
	src := make([]byte, 4<<16)
	SetOpaque(src)
	b.SetBytes(4 << 16)
	for b.Loop() {
		if !Opaque(src, 1<<16) {
			b.Fatal("not opaque")
		}
	}
}

func TestOpaque(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	for n := range 100 {
		p := make([]byte, 4*n)
		r.Read(p)
		SetOpaque(p)
		if !Opaque(p, n) || !opaqueScalar(p) {
			t.Fatal("opaque pixels", n)
		}
		for i := range n {
			p[4*i+3] = byte(r.Intn(255))
			if Opaque(p, n) || opaqueScalar(p) {
				t.Fatalf("pixel %d of %d is not opaque", i, n)
			}
			p[4*i+3] = 255
		}
	}
}
