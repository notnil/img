//go:build goexperiment.simd && amd64 && !nosimd

package jxl

import (
	"math/rand/v2"
	"slices"
	"testing"
)

// The vector kernels must give what the scalar ones give.
func TestKernels(t *testing.T) {
	if !hasAVX2 {
		t.Skip("no AVX2")
	}
	rng := rand.New(rand.NewPCG(1, 2))
	bad := map[string]int{}
	ints := func(n, top int) []int32 {
		p := make([]int32, n)
		for i := range p {
			p[i] = int32(rng.IntN(2*top+1) - top)
		}
		return p
	}
	floats := func(n int, scale float32) []float32 {
		p := make([]float32, n)
		for i := range p {
			p[i] = (rng.Float32() - 0.3) * scale
		}
		return p
	}
	for range 4000 {
		n := 1 + rng.IntN(60)
		top := []int{1, 3, 20, 300, 70000}[rng.IntN(5)]
		a := [6][]int32{}
		for i := range a {
			a[i] = ints(n, top)
		}
		b := a
		for i := range b {
			b[i] = slices.Clone(a[i])
		}
		joinRow(a[0], a[1], a[2], a[3], a[4], a[5])
		joinRowScalar(b[0], b[1], b[2], b[3], b[4], b[5])
		if !slices.Equal(a[0], b[0]) || !slices.Equal(a[1], b[1]) {
			bad["joinRow"]++
		}
		p, q := make([]uint8, 4*n), make([]uint8, 4*n)
		packInts(p, a[2], a[3], a[4])
		packIntsScalar(q, a[2], a[3], a[4])
		if !slices.Equal(p, q) {
			bad["packInts"]++
		}
		kind := rng.IntN(7)
		undoRCTRow(kind, a[0], a[1], a[2])
		undoRCTRowScalar(kind, b[0], b[1], b[2])
		if !slices.Equal(a[0], b[0]) || !slices.Equal(a[1], b[1]) || !slices.Equal(a[2], b[2]) {
			bad["undoRCTRow"]++
		}

		size := n + 2*pad
		f := [7][]float32{}
		for i := range f {
			f[i] = floats(size, 1.6)
		}
		c := &converter{gain: 1, bias: [3]float32{-0.15, -0.15, -0.15}, offset: [3]float32{-0.003, -0.003, -0.003},
			m: [9]float32{11, -9.8, -0.16, -3.2, 4.4, -0.16, -3.6, 2.7, 1.9}, transfer: TransferSRGB}
		g := [3][]float32{slices.Clone(f[0]), slices.Clone(f[1]), slices.Clone(f[2])}
		h := [3][]float32{slices.Clone(f[0]), slices.Clone(f[1]), slices.Clone(f[2])}
		packRow(p, f[0][:n], f[1][:n], f[2][:n])
		packRowScalar(q, f[0][:n], f[1][:n], f[2][:n])
		if !slices.Equal(p, q) {
			bad["packRow"]++
		}
		c.row(g[0], g[1], g[2])
		c.rowScalar(h[0], h[1], h[2])
		if !slices.Equal(g[0], h[0]) || !slices.Equal(g[1], h[1]) || !slices.Equal(g[2], h[2]) {
			bad["converter"]++
		}
		addScaled(g[0], g[1], 0.7)
		addScaledScalar(h[0], h[1], 0.7)
		if !slices.Equal(g[0], h[0]) {
			bad["addScaled"]++
		}
		smoothRow(g[0], f[0], f[1], f[2], n, 0.7, 0.05, 0.03)
		smoothRowScalar(h[0], f[0], f[1], f[2], n, 0.7, 0.05, 0.03)
		if !slices.Equal(g[0][pad:pad+n], h[0][pad:pad+n]) {
			bad["smoothRow"]++
		}
		for i := range 3 {
			for x, v := range f[i] {
				g[i][x], h[i][x] = abs(v), abs(v)
			}
		}
		toXYB(g[0], g[1], g[2])
		toXYBScalar(h[0], h[1], h[2])
		if !slices.Equal(g[0], h[0]) || !slices.Equal(g[1], h[1]) || !slices.Equal(g[2], h[2]) {
			bad["toXYB"]++
		}
		co, ys, inv := floats(64, 1), floats(64, 1), floats(64, 1)
		for i := range inv {
			inv[i] = 2 + abs(inv[i])
		}
		scale := rng.Float32() * 10
		if rateCoefs(co, ys, inv, 0.3, scale, 4) != rateCoefsScalar(co, ys, inv, 0.3, scale, 4) {
			bad["rateCoefs"]++
		}
		var qa, qb [64]int16
		cb := slices.Clone(co)
		if quantize(qa[:], co, ys, inv, 0.3, scale, &decodedBias[0]) != quantizeScalar(qb[:], cb, ys, inv, 0.3, scale, &decodedBias[0]) ||
			qa != qb || !slices.Equal(co, cb) {
			bad["quantize"]++
		}
		row := edgeRow{n: 1 + rng.IntN(maxNeighbours), cross: rng.IntN(2) == 0, mul: [8]float32(floats(8, 1))}
		planes := func() (p [3][]float32) {
			for i := range p {
				p[i] = floats(40, 1)
			}
			return
		}
		row.self = planes()
		for i := range row.n {
			row.near[i] = planes()
			k := planes()
			row.diff[i], row.above[i], row.below[i] = k[0], k[1], k[2]
		}
		sigma := []float32{-0.5, -5, -1}
		ea, eb := planes(), planes()
		row.filter(ea[:], sigma)
		row.filterScalar(eb[:], sigma, 0)
		for c := range ea {
			if !slices.Equal(ea[c][pad:pad+24], eb[c][pad:pad+24]) {
				bad["edgeRow.filter"]++
			}
		}
		pa, pb := planes(), planes()
		wide := 1 + rng.IntN(40)
		diffRow(ea[0], &pa, &pb, []float32{40, 5, 3.5}, wide)
		diffRowScalar(eb[0], &pa, &pb, []float32{40, 5, 3.5}, wide)
		if !slices.Equal(ea[0][:wide], eb[0][:wide]) {
			bad["diffRow"]++
		}
	}
	for k, n := range bad {
		t.Errorf("%s differs %d times", k, n)
	}
}
