//go:build goexperiment.simd && amd64 && !nosimd

package diff

import (
	"simd/archsimd"

	"github.com/notnil/img/internal/fdct"
)

var hasAVX2 = archsimd.X86.AVX2()

type (
	i16 = archsimd.Int16x16
	i32 = archsimd.Int32x8
)

// joinLanes puts the quadwords of two packed vectors back in order.
var joinLanes = [8]uint32{0, 1, 4, 5, 2, 3, 6, 7}

func load16(p []uint16) i16 { return archsimd.LoadUint16x16Array((*[16]uint16)(p)).BitsToInt16() }

func load8(p []uint16) i32 {
	return archsimd.LoadUint16x8Array((*[8]uint16)(p)).ExtendToUint32().BitsToInt32()
}

// Residual loads source minus prediction into columns, eight at a time, and
// returns its energy.
func Residual(res *[8]fdct.Lanes, src []uint16, ss int, pred []uint16, sp, w, h int) int64 {
	if !hasAVX2 || w < 8 {
		return residualScalar(res, src, ss, pred, sp, w, h)
	}
	total := int64(0)
	for x := 0; x < w; x += 8 {
		r := &res[x>>3&7]
		var sum i32
		for y := range h {
			d := load8(src[y*ss+x:]).Sub(load8(pred[y*sp+x:]))
			d.ConvertToFloat32().StoreArray(&r[y&63])
			sum = sum.Add(d.Mul(d))
		}
		var t [8]int32
		sum.StoreArray(&t)
		for _, v := range &t {
			total += int64(v)
		}
	}
	archsimd.ClearAVXUpperBits()
	return total
}

// SATD sums the magnitudes of the Hadamard transform of source minus
// prediction, on the scale of an orthonormal transform. The samples have up to
// ten bits.
func SATD(src []uint16, ss int, pred []uint16, sp, w, h int) int32 {
	if !hasAVX2 || min(w, h) < 8 {
		return satdScalar(src, ss, pred, sp, w, h)
	}
	sum := i32{}
	ones := archsimd.BroadcastInt16x16(1)
	for y := 0; y < h; y += 8 {
		for x := 0; x < w; x += 16 {
			p, q := src[y*ss+x:], pred[y*sp+x:]
			p, q = p[:7*ss+min(w, 16)], q[:7*sp+min(w, 16)]
			var t0, t1, t2, t3, t4, t5, t6, t7 i16
			if w == 8 {
				at := func(i int) i16 { return load8(p[i*ss:]).Sub(load8(q[i*sp:])).AsInt16x16() }
				// Pack two rows into one vector, then repeat each, so that the
				// halves do the same work.
				join := archsimd.LoadUint32x8Array(&joinLanes)
				two := func(i, j int) (i16, i16) {
					v := at(i).AsInt32x8().SaturateToInt16ConcatGrouped(at(j).AsInt32x8()).AsUint32x8().Permute(join).AsInt64x4()
					return v.ConcatPermute128Scalars(0, 0, v).AsInt16x16(), v.ConcatPermute128Scalars(1, 1, v).AsInt16x16()
				}
				t0, t1 = two(0, 1)
				t2, t3 = two(2, 3)
				t4, t5 = two(4, 5)
				t6, t7 = two(6, 7)
			} else {
				at := func(i int) i16 { return load16(p[i*ss:]).Sub(load16(q[i*sp:])) }
				t0, t1, t2, t3, t4, t5, t6, t7 = at(0), at(1), at(2), at(3), at(4), at(5), at(6), at(7)
			}
			a0, a1, a2, a3 := t0.Add(t4), t1.Add(t5), t2.Add(t6), t3.Add(t7)
			a4, a5, a6, a7 := t0.Sub(t4), t1.Sub(t5), t2.Sub(t6), t3.Sub(t7)
			b0, b1, b2, b3 := a0.Add(a2), a1.Add(a3), a0.Sub(a2), a1.Sub(a3)
			b4, b5, b6, b7 := a4.Add(a6), a5.Add(a7), a4.Sub(a6), a5.Sub(a7)
			t0, t1, t2, t3 = b0.Add(b1), b0.Sub(b1), b2.Add(b3), b2.Sub(b3)
			t4, t5, t6, t7 = b4.Add(b5), b4.Sub(b5), b6.Add(b7), b6.Sub(b7)
			// Transform along rows after transposing pairs, quarters and
			// halves. The last step is |a+b|+|a-b| = 2*max(|a|, |b|).
			c0, c1 := t0.InterleaveLoGrouped(t1), t0.InterleaveHiGrouped(t1)
			c2, c3 := t2.InterleaveLoGrouped(t3), t2.InterleaveHiGrouped(t3)
			c4, c5 := t4.InterleaveLoGrouped(t5), t4.InterleaveHiGrouped(t5)
			c6, c7 := t6.InterleaveLoGrouped(t7), t6.InterleaveHiGrouped(t7)
			for _, k := range [2][4]i16{{c0, c1, c2, c3}, {c4, c5, c6, c7}} {
				// Lo holds columns 0 to 3 of two rows, Hi columns 4 to 7.
				u0, u1 := k[0].Add(k[1]).AsInt32x8(), k[0].Sub(k[1]).AsInt32x8()
				u2, u3 := k[2].Add(k[3]).AsInt32x8(), k[2].Sub(k[3]).AsInt32x8()
				for _, g := range [2][2]i32{{u0, u2}, {u1, u3}} {
					lo, hi := g[0].InterleaveLoGrouped(g[1]).AsInt16x16(), g[0].InterleaveHiGrouped(g[1]).AsInt16x16()
					e, f := lo.Add(hi).AsInt64x4(), lo.Sub(hi).AsInt64x4()
					m0 := e.InterleaveLoGrouped(f).AsInt16x16().Abs().Max(e.InterleaveHiGrouped(f).AsInt16x16().Abs())
					sum = sum.Add(m0.DotProductPairs(ones))
				}
			}
		}
	}
	var t [8]int32
	sum.StoreArray(&t)
	archsimd.ClearAVXUpperBits()
	n := int32(0)
	for _, v := range &t {
		n += v
	}
	if w == 8 {
		n /= 2
	}
	return n / 4
}

// Sum adds up magnitudes.
func Sum(v []float32) float32 {
	if !hasAVX2 {
		return sumScalar(v)
	}
	var sum archsimd.Float32x8
	for len(v) >= 8 {
		sum = sum.Add(archsimd.LoadFloat32x8Array((*[8]float32)(v)).Abs())
		v = v[8:]
	}
	var t [8]float32
	sum.StoreArray(&t)
	archsimd.ClearAVXUpperBits()
	return foldSum(&t)
}

// Levels multiplies magnitudes by inv and rounds.
func Levels(out []int32, co []float32, inv float32) {
	if !hasAVX2 {
		levelsScalar(out, co, inv)
		return
	}
	k, half := archsimd.BroadcastFloat32x8(inv), archsimd.BroadcastFloat32x8(0.5)
	out = out[:len(co)]
	for len(co) >= 8 {
		archsimd.LoadFloat32x8Array((*[8]float32)(co)).Abs().Mul(k).Add(half).ConvertToInt32().StoreArray((*[8]int32)(out))
		co, out = co[8:], out[8:]
	}
	archsimd.ClearAVXUpperBits()
}

// SSE sums squared differences.
func SSE(a, b []uint16, sa, sb, w, h int) int64 {
	if !hasAVX2 || w&7 != 0 {
		return sseScalar(a, b, sa, sb, w, h)
	}
	total := int64(0)
	if w == 8 {
		var sum i32
		for y := range h {
			d := load8(a[y*sa:]).Sub(load8(b[y*sb:]))
			sum = sum.Add(d.Mul(d))
		}
		total = addLanes(sum)
		archsimd.ClearAVXUpperBits()
		return total
	}
	for y := range h {
		p, q := a[y*sa:][:w], b[y*sb:][:w]
		var sum i32
		for len(p) >= 16 && len(q) >= 16 {
			d := load16(p).Sub(load16(q))
			sum = sum.Add(d.DotProductPairs(d))
			p, q = p[16:], q[16:]
		}
		if len(p) >= 8 {
			d := load8(p).Sub(load8(q))
			sum = sum.Add(d.Mul(d))
		}
		total += addLanes(sum)
	}
	archsimd.ClearAVXUpperBits()
	return total
}

func addLanes(v i32) (total int64) {
	var t [8]int32
	v.StoreArray(&t)
	for _, v := range &t {
		total += int64(uint32(v))
	}
	return
}
