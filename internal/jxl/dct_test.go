package jxl

import (
	"math"
	"math/rand/v2"
	"testing"
)

// basis is the value at place x of the orthonormal cosine k of n.
func basis(n, k, x int) float64 {
	if k == 0 {
		return math.Sqrt(1 / float64(n))
	}
	return math.Sqrt(2/float64(n)) * math.Cos(math.Pi/float64(n)*(float64(x)+0.5)*float64(k))
}

func TestInverse(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	s := &dctScratch{mid: make([]float32, 1<<16)}
	for kind, sh := range shapes {
		if sh.order == 1 {
			continue
		}
		lw, lh := uint(sh.lw), uint(sh.lh)
		w, h := 8<<lw, 8<<lh
		co := make([]float32, w*h)
		want := make([]float64, w*h)
		for range 12 {
			kx, ky := r.IntN(w), r.IntN(h)
			v := r.Float64()*20 - 10
			if w > h {
				co[ky*w+kx] = float32(v)
			} else {
				co[kx*h+ky] = float32(v)
			}
			for y := range h {
				for x := range w {
					want[y*w+x] += v * basis(w, kx, x) * basis(h, ky, y)
				}
			}
		}
		out := make([]float32, (w+3)*h)
		s.blockToPixels(co, lw, lh, out, w+3)
		if kind == dct8x8 {
			for i := range co {
				co[i] = 0
			}
			co[3*8+1] = 1
			s.block8(co, out, w+3)
			for i := range want {
				want[i] = basis(8, 3, i&7) * basis(8, 1, i>>3)
			}
		}
		worst := 0.0
		for i, v := range want {
			worst = max(worst, math.Abs(v-float64(out[i/w*(w+3)+i%w])))
		}
		if worst > 1e-4 {
			t.Errorf("transform %d: off by %g", kind, worst)
		}
	}
}
