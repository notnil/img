package hevc

import (
	"math/rand/v2"
	"slices"
	"testing"
)

// TestKernels compares the vector code with the scalar versions.
func TestKernels(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	samples := func(n, depth int) []uint16 {
		p := make([]uint16, n)
		mask := 1<<depth - 1
		base, spread := rng.IntN(mask+1), 1+rng.IntN(mask)
		for i := range p {
			p[i] = uint16(min(max(base+rng.IntN(spread)-spread/2, 0), mask))
		}
		return p
	}
	same := func(name string, a, b []uint16) {
		t.Helper()
		if !slices.Equal(a, b) {
			t.Fatalf("%s differs", name)
		}
	}
	for range 3000 {
		depth := 8 + rng.IntN(9)
		maxv := int32(1)<<depth - 1
		lg := 2 + rng.IntN(4)
		n := 1 << lg

		// The transform, with some of the lines empty.
		last := rng.IntN(n)
		src, a, b := make([]int32, 32*8), make([]int32, 32*8), make([]int32, 32*8)
		for i := range (last + 1) * 8 {
			src[i] = int32(rng.IntN(1<<16) - 1<<15)
			if rng.IntN(3) > 0 {
				src[i] = int32(rng.IntN(200) - 100)
			}
		}
		shift := 4 + rng.IntN(9)
		clip := rng.IntN(2) == 0
		inverseLanes(a, 8, src, 8, lg, last, shift, clip)
		inverseLanesScalar(b, 8, src, 8, lg, last, shift, clip)
		if !slices.Equal(a, b) {
			t.Fatalf("inverseLanes(%d, %d) differs", lg, last)
		}
		turn8((*[64]int32)(a), src, 9)
		turn8Scalar((*[64]int32)(b), src, 9)
		if !slices.Equal(a, b) {
			t.Fatal("turn8 differs")
		}

		p := samples(33*40, depth)
		q := slices.Clone(p)
		if n >= 8 {
			addLanes(p, 33, b, n, maxv)
			addLanesScalar(q, 33, b, n, maxv)
			same("addLanes", p, q)
		}
		v := int32(rng.IntN(2000) - 1000)
		addFlat(p, 33, n, v, maxv)
		addFlatScalar(q, 33, n, v, maxv)
		same("addFlat", p, q)

		top, left := (*[80]uint16)(samples(80, depth)), (*[80]uint16)(samples(80, depth))
		planar(p, 33, top, left, lg, depth)
		planarScalar(q, 33, top, left, lg)
		same("planar", p, q)
		line := (*[113]uint16)(samples(113, depth))
		angle := angles[rng.IntN(len(angles))]
		slant(p, 33, line, n, angle, depth)
		slantScalar(q, 33, line, n, angle)
		same("slant", p, q)
		s := samples(32*32, depth)
		transpose(p, 33, s, n)
		transposeScalar(q, 33, s, n)
		same("transpose", p, q)

		w := 1 + rng.IntN(64)
		most := 1<<(min(depth, 10)-5) - 1
		off := [4]int16{}
		for i := range off {
			off[i] = int16(rng.IntN(2*most+1) - most)
		}
		first := rng.IntN(32)
		saoBands(p[:w], s, &off, first, depth)
		saoBandsScalar(q[:w], s, &off, first, depth)
		same("saoBands", p, q)
		five := [5]int16{off[0], off[1], 0, off[2], off[3]}
		copy(s[100:], s[:30])
		saoEdges(p[:w], s[100:], s, s[200:], &five, maxv)
		saoEdgesScalar(q[:w], s[100:], s, s[200:], &five, maxv)
		same("saoEdges", p, q)
		if depth <= 10 {
			var x, y [5]tally
			saoTally(&x, s[300:300+w], s[100:], s, s[200:])
			saoTallyScalar(&y, s[300:300+w], s[100:], s, s[200:])
			x[2], y[2] = tally{}, tally{} // of no use
			if x != y {
				t.Fatalf("saoTally: %v, want %v", x, y)
			}
		}
	}
}
