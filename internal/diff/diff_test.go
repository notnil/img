package diff

import (
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/notnil/img/internal/fdct"
)

// The vector kernels must give what the scalar ones give.
func TestKernels(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	const st = 80
	for range 2000 {
		depth := 8 + 2*rng.IntN(2)
		p, q := make([]uint16, st*64), make([]uint16, st*64)
		amp := 1 << (1 + rng.IntN(depth))
		for i := range p {
			p[i], q[i] = uint16(rng.IntN(amp)), uint16(rng.IntN(amp))
		}
		w, h := 4<<rng.IntN(5), 4<<rng.IntN(5)
		var a, b [8]fdct.Lanes
		if Residual(&a, p, st, q, w, w, h) != residualScalar(&b, p, st, q, w, w, h) || a != b {
			t.Fatalf("residual %dx%d differs", w, h)
		}
		if a, b := SATD(p, st, q, w, w, h), satdScalar(p, st, q, w, w, h); a != b {
			t.Fatalf("satd %dx%d is %d, want %d", w, h, a, b)
		}
		if SSE(p, q, st, w, w, h) != sseScalar(p, q, st, w, w, h) {
			t.Fatalf("sse %dx%d differs", w, h)
		}
		co := make([]float32, 8*(1+rng.IntN(8)))
		for i := range co {
			co[i] = (rng.Float32() - 0.5) * float32(amp)
		}
		if Sum(co) != sumScalar(co) {
			t.Fatal("sum differs")
		}
		u, v := make([]int32, len(co)), make([]int32, len(co))
		Levels(u, co, 0.37)
		levelsScalar(v, co, 0.37)
		if !slices.Equal(u, v) {
			t.Fatal("levels differ")
		}
	}
}
