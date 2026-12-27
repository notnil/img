//go:build goexperiment.simd && amd64 && !nosimd

package av1

import (
	"fmt"
	"maps"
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
	depths := []int{8, 10, 12}
	smooth := func(n, maxv, step int) []uint16 {
		p := make([]uint16, n)
		v := rng.IntN(maxv + 1)
		for i := range p {
			v = min(max(v+rng.IntN(2*step+1)-step, 0), maxv)
			p[i] = uint16(v)
		}
		return p
	}
	bad := map[string]int{}
	check := func(name string, a, b []uint16) {
		if !slices.Equal(a, b) {
			bad[name]++
		}
	}
	const st = 80
	for range 4000 {
		depth := depths[rng.IntN(3)]
		maxv := 1<<depth - 1
		step := []int{1, 2, 8, 40, maxv}[rng.IntN(5)]
		pix := smooth(st*80, maxv, step)
		p, q := slices.Clone(pix), slices.Clone(pix)

		// Predictors.
		var e edgeBuf
		copy(e[:], smooth(len(e), maxv, step))
		w, h := 4<<rng.IntN(5), 4<<rng.IntN(5)
		for _, f := range []struct {
			name string
			a, b func([]uint16, int, *edgeBuf, int, int)
		}{
			{"smooth", predSmooth, predSmoothScalar}, {"smoothV", predSmoothV, predSmoothVScalar},
			{"smoothH", predSmoothH, predSmoothHScalar}, {"paeth", predPaeth, predPaethScalar},
		} {
			copy(p, pix)
			copy(q, pix)
			f.a(p, st, &e, w, h)
			f.b(q, st, &e, w, h)
			check(fmt.Sprint(f.name, w), p, q)
		}
		{
			up := rng.IntN(2)
			top := smooth(160+16, maxv, step)
			base, last, frac := rng.IntN(100), 60+rng.IntN(60), uint32(rng.IntN(32)*2)
			a, b := make([]uint16, w), make([]uint16, w)
			slantRow(a, top, base, last, frac, up)
			slantRowScalar(b, top, base, last, frac, up)
			check(fmt.Sprint("slant", up), a, b)
			copy(p, pix)
			copy(q, pix)
			transpose16(p, st, top, 0, 4, 4)
			transpose16Scalar(q, st, top, 0, 4, 4)
			transpose16(p, st, pix, 72, w, h)
			transpose16Scalar(q, st, pix, 72, w, h)
			check("transpose", p, q)
		}

		// Deblocking.
		l := limitsOf(rng.IntN(64), rng.IntN(8), depth)
		for _, taps := range []int{4, 6, 8, 14} {
			n := 4 * (1 + rng.IntN(12))
			copy(p, pix)
			copy(q, pix)
			filterRows(p, 20*st+8, st, n, taps, &l)
			filterRowsScalar(q, 20*st+8, st, n, taps, &l)
			check(fmt.Sprint("rows", taps), p, q)
			copy(p, pix)
			copy(q, pix)
			filterCols(p, 20*st+16, st, n, taps, &l)
			filterColsScalar(q, 20*st+16, st, n, taps, &l)
			check(fmt.Sprint("cols", taps), p, q)
		}

		// CDEF.
		{
			var tmp cdefBlock
			copy(tmp[:], smooth(len(tmp), maxv, step))
			for i := range tmp {
				y, x := i/cdefStride, i%cdefStride
				if rng.IntN(3) == 0 && (y < 2 || y >= 10 || x < 4 || x >= 12) {
					tmp[i] = cdefLarge
				}
			}
			c := randomCdef(rng, depth)
			w, h := 4<<rng.IntN(2), 4<<rng.IntN(2)
			copy(p, pix)
			copy(q, pix)
			cdefFilter(p, st, &tmp, w, h, &c)
			cdefFilterScalar(q, st, &tmp, w, h, &c)
			check("cdef", p, q)
			d0, v0 := cdefDirection(pix, st, uint(depth))
			d1, v1 := cdefDirectionScalar(pix, st, uint(depth))
			if d0 != d1 || v0 != v1 {
				bad["direction"]++
			}
		}

		// Transforms.
		var v0, v1 lanes
		amp := int32(1) << (4 + rng.IntN(12))
		for i := range v0 {
			for j := range v0[i] {
				v0[i][j] = rng.Int32N(2*amp) - amp
			}
		}
		for kind := range 4 {
			for lg := 2; lg <= 6; lg++ {
				if kind == kindIdentity && lg > 5 || kind != kindDCT && kind != kindIdentity && lg > 4 {
					continue
				}
				for _, low := range []bool{false, true} {
					a, b := v0, v0
					if low {
						if lg < 4 || kind != kindDCT {
							continue
						}
						for i := 8; i < 64; i++ {
							a[i], b[i] = [8]int32{}, [8]int32{}
						}
					}
					inverse(&a, kind, lg, 8, low, 1<<(depth+7)-1)
					inverseScalar(&b, kind, lg, 8, low, 1<<(depth+7)-1)
					if !slices.Equal(a[:1<<lg], b[:1<<lg]) {
						bad[fmt.Sprint("inverse", kind, lg, low)]++
					}
				}
			}
		}
		sh := uint8(rng.IntN(3))
		turn8((*[8][8]int32)(v0[:]), (*[8][8]int32)(v1[:]), 1<<sh>>1, sh, 32767)
		var v2 lanes
		turn8Scalar((*[8][8]int32)(v0[:]), (*[8][8]int32)(v2[:]), 1<<sh>>1, sh, 32767)
		if v1 != v2 {
			bad["turn8"]++
		}
		var res [8]lanes
		for i := range res {
			res[i] = v0
			res[i][i] = [8]int32{1 << 20, -1 << 20, 5}
		}
		copy(p, pix)
		copy(q, pix)
		addResidue(p, st, w, h, &res, int32(maxv))
		addResidueScalar(q, st, w, h, &res, int32(maxv))
		check(fmt.Sprint("residue", w), p, q)
		addFlat(p, st, w, h, v0[0][0]>>4, int32(maxv))
		addFlatScalar(q, st, w, h, v0[0][0]>>4, int32(maxv))
		check(fmt.Sprint("flat", w), p, q)

		// Encoder kernels.
		{
			var a, b fwdScratch
			top := smooth(len(pix), maxv, step)
			e0, e1 := loadResidual(&a.res, pix, top, st, w, h), loadResidualScalar(&b.res, pix, top, st, w, h)
			if e0 != e1 || a.res != b.res {
				bad["residual load"]++
			}
			if depth == 8 && satd(pix, top, st, w, h) != satdScalar(pix, top, st, w, h) {
				bad[fmt.Sprint("satd", w, "x", h)]++
			}
			if sse(pix, top, st, st, w, h) != sseScalar(pix, top, st, st, w, h) {
				bad["sse"]++
			}
			lg := 2 + rng.IntN(3)
			sine(&a.res[0], lg, 8)
			sineScalar(&b.res[0], lg, 8)
			if a.res != b.res {
				bad["sine"]++
			}
		}

		// Loop restoration.
		kernelsRestore(rng, depth, smooth, check)
	}
	for _, k := range slices.Sorted(maps.Keys(bad)) {
		t.Errorf("%s: %d cases differ", k, bad[k])
	}
}

func randomCdef(rng *rand.Rand, depth int) cdefParams {
	c := cdefParams{dir: rng.IntN(8), priTap: [2]int32{4, 2}}
	damping := 3 + rng.IntN(4)
	if pri := rng.IntN(16); pri != 0 {
		if pri&1 != 0 {
			c.priTap = [2]int32{3, 3}
		}
		c.pri = int32(pri) << (depth - 8)
		c.priShift = uint8(max(0, damping+depth-8-log2(uint32(c.pri))))
	}
	if sec := []int{0, 1, 2, 4}[rng.IntN(4)]; sec != 0 {
		c.sec = int32(sec) << (depth - 8)
		c.secShift = uint8(damping + depth - 8 - log2(uint32(c.sec)))
	}
	return c
}

func kernelsRestore(rng *rand.Rand, depth int, smooth func(n, maxv, step int) []uint16, check func(string, []uint16, []uint16)) {
	maxv := 1<<depth - 1
	step := []int{1, 8, 40, maxv}[rng.IntN(4)]
	w := 1 + rng.IntN(100)
	f := [4]int32{int32(rng.IntN(16) - 5), int32(rng.IntN(32) - 23), int32(rng.IntN(64) - 17)}
	f[3] = 128 - 2*(f[0]+f[1]+f[2])
	shift := uint8(3)
	if depth == 12 {
		shift = 5
	}
	a, b := make([]uint16, w), make([]uint16, w)
	src := smooth(w+6, maxv, step)
	round, limit := int32(1)<<(depth+6)+1<<(shift-1), int32(1)<<(depth+8-int(shift))-1
	wienerH(a, src, &f, round, limit, shift)
	wienerHScalar(b, src, &f, round, limit, shift)
	check("wienerH", a, b)
	mid := smooth(7*lrStride, int(limit), step)
	shift = 14 - shift
	round = 1<<(shift-1) - 1<<(depth+int(shift)-1)
	wienerV(a, mid, &f, round, int32(maxv), shift)
	wienerVScalar(b, mid, &f, round, int32(maxv), shift)
	check("wienerV", a, b)

	const st = 120
	src = smooth(st*8, maxv, step)
	r := 1 + rng.IntN(2)
	var p, q [2][3][lrStride]int32
	var sum [2][lrStride]int32
	differ := func(name string, a, b []int32) {
		if !slices.Equal(a, b) {
			check(name, []uint16{0}, []uint16{1})
		}
	}
	for i := range 3 {
		at := src[rng.IntN(st):]
		k := sgrParams[rng.IntN(len(sgrParams))][2-r]
		sgrStats(p[0][i][:w+2], p[1][i][:w+2], at, st, r, uint32(k), uint8(depth-8), &sum)
		sgrStatsScalar(q[0][i][:w+2], q[1][i][:w+2], at, st, r, uint32(k), uint8(depth-8), &sum)
		differ("sgrStats a", p[0][i][:w+2], q[0][i][:w+2])
		differ("sgrStats b", p[1][i][:w+2], q[1][i][:w+2])
	}
	var t [6][]int32
	for i := range t {
		t[i] = make([]int32, w)
	}
	sgrEven(t[0], src, q[0][0][:], q[0][1][:], q[1][0][:], q[1][1][:])
	sgrEvenScalar(t[1], src, q[0][0][:], q[0][1][:], q[1][0][:], q[1][1][:])
	differ("sgrEven", t[0], t[1])
	sgrOdd(t[2], src, q[0][0][:], q[1][0][:])
	sgrOddScalar(t[3], src, q[0][0][:], q[1][0][:])
	differ("sgrOdd", t[2], t[3])
	sgrFull(t[4], src, q[0][0][:], q[0][1][:], q[0][2][:], q[1][0][:], q[1][1][:], q[1][2][:])
	sgrFullScalar(t[5], src, q[0][0][:], q[0][1][:], q[0][2][:], q[1][0][:], q[1][1][:], q[1][2][:])
	differ("sgrFull", t[4], t[5])
	w0 := int32(rng.IntN(128) - 96)
	w1 := int32(rng.IntN(128) - 32)
	sgrMix(a, src, t[1], t[5], w0, w1, int32(maxv))
	sgrMixScalar(b, src, t[1], t[5], w0, w1, int32(maxv))
	check("sgrMix", a, b)
}
