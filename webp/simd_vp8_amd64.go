//go:build goexperiment.simd && amd64 && !nosimd

package webp

import (
	"encoding/binary"
	"simd/archsimd"
	"unsafe"
)

type i16 = archsimd.Int16x16

func bytesAt(p []uint8, o int) *[16]uint8 { return (*[16]uint8)(p[o:]) }

// widen loads 16 bytes as 16-bit lanes.
func widen(p *[16]uint8) i16 {
	return archsimd.LoadUint8x16Array(p).ExtendToUint16().BitsToInt16()
}

var (
	packLo   = laneMask(0, 2, 4, 6, 8, 10, 12, 14, -1, -1, -1, -1, -1, -1, -1, -1)
	packHi   = laneMask(-1, -1, -1, -1, -1, -1, -1, -1, 0, 2, 4, 6, 8, 10, 12, 14)
	spreadLo = laneMask(0, -1, 1, -1, 2, -1, 3, -1, 4, -1, 5, -1, 6, -1, 7, -1)
	spreadHi = laneMask(8, -1, 9, -1, 10, -1, 11, -1, 12, -1, 13, -1, 14, -1, 15, -1)
	pairs    = laneMask(0, 8, 1, 9, 2, 10, 3, 11, 4, 12, 5, 13, 6, 14, 7, 15)
	middle   = [8]uint32{0, 1, 4, 5, 2, 3, 6, 7}
)

// laneMask repeats a byte shuffle for both halves of a register.
func laneMask(m ...int8) (t [32]int8) {
	copy(t[:], m)
	copy(t[16:], m)
	return t
}

func mask(p *[32]int8) archsimd.Int8x32 { return archsimd.LoadInt8x32Array(p) }

// store2 stores the low bytes of a and b.
func store2(a, b i16, p, q *[16]uint8) {
	v := a.ToBits().ReshapeToUint8s().PermuteOrZeroGrouped(mask(&packLo)).Or(b.ToBits().ReshapeToUint8s().PermuteOrZeroGrouped(mask(&packHi)))
	v = v.ReshapeToUint32s().Permute(archsimd.LoadUint32x8Array(&middle)).ReshapeToUint8s()
	v.GetLo().StoreArray(p)
	v.GetHi().StoreArray(q)
}

func clampU8(v i16) i16 {
	return v.Max(archsimd.Int16x16{}).Min(archsimd.BroadcastInt16x16(255))
}

func trueMotion(b *workspace, n int) {
	if !hasAVX2 {
		trueMotionScalar(b, n)
		return
	}
	top := widen(bytesAt(b[:], 1)).Sub(archsimd.BroadcastInt16x16(int16(b[0])))
	for j := 0; j < n; j += 2 {
		o := origin + j*bps
		r0 := clampU8(top.Add(archsimd.BroadcastInt16x16(int16(b[o-1]))))
		r1 := clampU8(top.Add(archsimd.BroadcastInt16x16(int16(b[o+bps-1]))))
		store2(r0, r1, bytesAt(b[:], o), bytesAt(b[:], o+bps))
	}
	archsimd.ClearAVXUpperBits()
}

// transpose4 transposes the 4x4 matrix in each quarter of its arguments.
func transpose4(a, b, c, d i16) (i16, i16, i16, i16) {
	t0, t1 := a.InterleaveLoGrouped(b).AsInt32x8(), a.InterleaveHiGrouped(b).AsInt32x8()
	t2, t3 := c.InterleaveLoGrouped(d).AsInt32x8(), c.InterleaveHiGrouped(d).AsInt32x8()
	u0, u1 := t0.InterleaveLoGrouped(t2).AsInt64x4(), t0.InterleaveHiGrouped(t2).AsInt64x4()
	u2, u3 := t1.InterleaveLoGrouped(t3).AsInt64x4(), t1.InterleaveHiGrouped(t3).AsInt64x4()
	return u0.InterleaveLoGrouped(u2).AsInt16x16(), u0.InterleaveHiGrouped(u2).AsInt16x16(),
		u1.InterleaveLoGrouped(u3).AsInt16x16(), u1.InterleaveHiGrouped(u3).AsInt16x16()
}

func dctPass(c0, c1, c2, c3 i16) (i16, i16, i16, i16) {
	kc, ks := archsimd.BroadcastInt16x16(85627-65536), archsimd.BroadcastInt16x16(35468-65536)
	a, d := c0.Add(c2), c0.Sub(c2)
	sin1, cos3 := c1.MulHigh(ks).Add(c1), c3.MulHigh(kc).Add(c3)
	cos1, sin3 := c1.MulHigh(kc).Add(c1), c3.MulHigh(ks).Add(c3)
	e, f := sin1.Sub(cos3), cos1.Add(sin3)
	return a.Add(f), d.Add(e), d.Sub(e), a.Sub(f)
}

func inverseStrip(b *workspace, o int, c *[stripLen]int16) {
	if !hasAVX2 {
		inverseStripScalar(b, o, c)
		return
	}
	row := func(i int) i16 { return archsimd.LoadInt16x16Array((*[16]int16)(c[16*i:])) }
	r0, r1, r2, r3 := dctPass(row(0), row(1), row(2), row(3))
	r0, r1, r2, r3 = transpose4(r0, r1, r2, r3)
	r0, r1, r2, r3 = dctPass(r0.Add(archsimd.BroadcastInt16x16(4)), r1, r2, r3)
	r0, r1, r2, r3 = transpose4(r0, r1, r2, r3)
	p0, p1, p2, p3 := bytesAt(b[:], o), bytesAt(b[:], o+bps), bytesAt(b[:], o+2*bps), bytesAt(b[:], o+3*bps)
	r0 = clampU8(r0.ShiftAllRight(3).Add(widen(p0)))
	r1 = clampU8(r1.ShiftAllRight(3).Add(widen(p1)))
	r2 = clampU8(r2.ShiftAllRight(3).Add(widen(p2)))
	r3 = clampU8(r3.ShiftAllRight(3).Add(widen(p3)))
	store2(r0, r1, p0, p1)
	store2(r2, r3, p2, p3)
	archsimd.ClearAVXUpperBits()
}

// edge holds 16 pixels on each of the eight lines around an edge.
type edge struct{ p3, p2, p1, p0, q0, q1, q2, q3 i16 }

func diff(a, b i16) i16 { return a.Sub(b).Abs() }

func clampTo(v i16, lo, hi int16) i16 {
	return v.Max(archsimd.BroadcastInt16x16(lo)).Min(archsimd.BroadcastInt16x16(hi))
}

// apply filters the edge. It reports false when no pixel changes.
func (e *edge) apply(f filterParam, strong bool) bool {
	limit := int16(f.limit)
	if strong {
		limit += 4
	}
	p3, p2, p1, p0 := e.p3, e.p2, e.p1, e.p0
	q0, q1, q2, q3 := e.q0, e.q1, e.q2, e.q3
	dp, dq := diff(p1, p0), diff(q1, q0)
	near := dp.Max(dq)
	flat := near.Max(diff(p3, p2)).Max(diff(p2, p1)).Max(diff(q3, q2)).Max(diff(q2, q1))
	step := diff(p0, q0).ShiftAllLeft(2).Add(diff(p1, q1))
	// All-ones where the pixel must be left alone.
	off := flat.Greater(archsimd.BroadcastInt16x16(int16(f.ilimit))).ToInt16x16().
		Or(step.Greater(archsimd.BroadcastInt16x16(2*limit + 1)).ToInt16x16())
	// The 16-bit mask has no ToBits without AVX-512.
	if off.AsInt32x8().Equal(archsimd.BroadcastInt32x8(-1)).ToBits() == 0xFF {
		return false
	}
	hev := near.Greater(archsimd.BroadcastInt16x16(int16(f.hev))).ToInt16x16()
	d := q0.Sub(p0)
	d = d.Add(d).Add(d)
	outer := clampTo(p1.Sub(q1), -128, 127)
	if strong {
		// Where the variance is high only p0 and q0 move.
		a := d.Add(outer)
		h := off.Not().And(hev)
		a1 := clampTo(a.Add(archsimd.BroadcastInt16x16(4)).ShiftAllRight(3), -16, 15).And(h)
		a2 := clampTo(a.Add(archsimd.BroadcastInt16x16(3)).ShiftAllRight(3), -16, 15).And(h)
		w := clampTo(a, -128, 127).AndNot(off.Or(hev))
		nine := w.ShiftAllLeft(3).Add(w)
		r := archsimd.BroadcastInt16x16(63)
		w3 := nine.Add(r).ShiftAllRight(7)
		w2 := nine.Add(nine).Add(r).ShiftAllRight(7)
		w1 := nine.Add(nine).Add(nine).Add(r).ShiftAllRight(7)
		e.p2, e.q2 = clampU8(p2.Add(w3)), clampU8(q2.Sub(w3))
		e.p1, e.q1 = clampU8(p1.Add(w2)), clampU8(q1.Sub(w2))
		e.p0, e.q0 = clampU8(p0.Add(w1).Add(a2)), clampU8(q0.Sub(w1).Sub(a1))
		return true
	}
	a := d.Add(outer.And(hev))
	a1 := clampTo(a.Add(archsimd.BroadcastInt16x16(4)).ShiftAllRight(3), -16, 15).AndNot(off)
	a2 := clampTo(a.Add(archsimd.BroadcastInt16x16(3)).ShiftAllRight(3), -16, 15).AndNot(off)
	a3 := a1.Add(archsimd.BroadcastInt16x16(1)).ShiftAllRight(1).AndNot(hev)
	e.p1, e.q1 = clampU8(p1.Add(a3)), clampU8(q1.Sub(a3))
	e.p0, e.q0 = clampU8(p0.Add(a2)), clampU8(q0.Sub(a1))
	return true
}

func filterH(a, b []uint8, stride int, f filterParam, strong bool) {
	if !hasAVX2 {
		filterHScalar(a, b, stride, f, strong)
		return
	}
	var e edge
	joined := unsafe.Pointer(&a[8]) == unsafe.Pointer(&b[0])
	if joined {
		e.p3, e.p2, e.p1, e.p0 = widen(bytesAt(a, 0)), widen(bytesAt(a, stride)), widen(bytesAt(a, 2*stride)), widen(bytesAt(a, 3*stride))
		e.q0, e.q1, e.q2, e.q3 = widen(bytesAt(a, 4*stride)), widen(bytesAt(a, 5*stride)), widen(bytesAt(a, 6*stride)), widen(bytesAt(a, 7*stride))
		if e.apply(f, strong) {
			store2(e.p1, e.p0, bytesAt(a, 2*stride), bytesAt(a, 3*stride))
			store2(e.q0, e.q1, bytesAt(a, 4*stride), bytesAt(a, 5*stride))
			if strong {
				store2(e.p2, e.q2, bytesAt(a, stride), bytesAt(a, 6*stride))
			}
		}
		archsimd.ClearAVXUpperBits()
		return
	}
	var t [8][16]uint8
	for i := range t {
		*(*[8]uint8)(t[i][:]) = *(*[8]uint8)(a[i*stride:])
		*(*[8]uint8)(t[i][8:]) = *(*[8]uint8)(b[i*stride:])
	}
	e.p3, e.p2, e.p1, e.p0 = widen(&t[0]), widen(&t[1]), widen(&t[2]), widen(&t[3])
	e.q0, e.q1, e.q2, e.q3 = widen(&t[4]), widen(&t[5]), widen(&t[6]), widen(&t[7])
	changed := e.apply(f, strong)
	if changed {
		store2(e.p2, e.p1, &t[1], &t[2])
		store2(e.p0, e.q0, &t[3], &t[4])
		store2(e.q1, e.q2, &t[5], &t[6])
	}
	archsimd.ClearAVXUpperBits()
	if changed {
		for i := 1; i < 7; i++ {
			*(*[8]uint8)(a[i*stride:]) = *(*[8]uint8)(t[i][:])
			*(*[8]uint8)(b[i*stride:]) = *(*[8]uint8)(t[i][8:])
		}
	}
}

func filterV(a, b []uint8, stride int, f filterParam, strong bool) {
	if !hasAVX2 {
		filterVScalar(a, b, stride, f, strong)
		return
	}
	// Gather the rows so that rows 0 to 7 of a and of b end up in the two
	// halves of each register.
	var rows [16]uint64
	for i := range 4 {
		rows[4*i] = binary.LittleEndian.Uint64(a[2*i*stride:])
		rows[4*i+1] = binary.LittleEndian.Uint64(a[(2*i+1)*stride:])
		rows[4*i+2] = binary.LittleEndian.Uint64(b[2*i*stride:])
		rows[4*i+3] = binary.LittleEndian.Uint64(b[(2*i+1)*stride:])
	}
	// Merge rows pairwise until each 64-bit group is a column.
	load := func(i int) archsimd.Uint16x16 {
		return archsimd.LoadUint64x4Array((*[4]uint64)(rows[4*i:])).ReshapeToUint8s().PermuteOrZeroGrouped(mask(&pairs)).ReshapeToUint16s()
	}
	r0, r1, r2, r3 := load(0), load(1), load(2), load(3)
	s0, s1 := r0.InterleaveLoGrouped(r1).ReshapeToUint32s(), r0.InterleaveHiGrouped(r1).ReshapeToUint32s()
	s2, s3 := r2.InterleaveLoGrouped(r3).ReshapeToUint32s(), r2.InterleaveHiGrouped(r3).ReshapeToUint32s()
	c01, c23 := s0.InterleaveLoGrouped(s2).ReshapeToUint8s(), s0.InterleaveHiGrouped(s2).ReshapeToUint8s()
	c45, c67 := s1.InterleaveLoGrouped(s3).ReshapeToUint8s(), s1.InterleaveHiGrouped(s3).ReshapeToUint8s()
	lo, hi := mask(&spreadLo), mask(&spreadHi)
	var e edge
	e.p3, e.p2 = c01.PermuteOrZeroGrouped(lo).AsInt16x16(), c01.PermuteOrZeroGrouped(hi).AsInt16x16()
	e.p1, e.p0 = c23.PermuteOrZeroGrouped(lo).AsInt16x16(), c23.PermuteOrZeroGrouped(hi).AsInt16x16()
	e.q0, e.q1 = c45.PermuteOrZeroGrouped(lo).AsInt16x16(), c45.PermuteOrZeroGrouped(hi).AsInt16x16()
	e.q2, e.q3 = c67.PermuteOrZeroGrouped(lo).AsInt16x16(), c67.PermuteOrZeroGrouped(hi).AsInt16x16()
	if !e.apply(f, strong) {
		archsimd.ClearAVXUpperBits()
		return
	}
	// Bytes of two columns interleaved: the high one moves to the odd bytes.
	join := func(x, y i16) archsimd.Uint16x16 { return x.Or(y.ShiftAllLeft(8)).ToBits() }
	k0, k1, k2, k3 := join(e.p3, e.p2), join(e.p1, e.p0), join(e.q0, e.q1), join(e.q2, e.q3)
	m0, m1 := k0.InterleaveLoGrouped(k1).ReshapeToUint32s(), k0.InterleaveHiGrouped(k1).ReshapeToUint32s()
	m2, m3 := k2.InterleaveLoGrouped(k3).ReshapeToUint32s(), k2.InterleaveHiGrouped(k3).ReshapeToUint32s()
	m0.InterleaveLoGrouped(m2).ReshapeToUint64s().StoreArray((*[4]uint64)(rows[0:]))
	m0.InterleaveHiGrouped(m2).ReshapeToUint64s().StoreArray((*[4]uint64)(rows[4:]))
	m1.InterleaveLoGrouped(m3).ReshapeToUint64s().StoreArray((*[4]uint64)(rows[8:]))
	m1.InterleaveHiGrouped(m3).ReshapeToUint64s().StoreArray((*[4]uint64)(rows[12:]))
	archsimd.ClearAVXUpperBits()
	for i := range 4 {
		binary.LittleEndian.PutUint64(a[2*i*stride:], rows[4*i])
		binary.LittleEndian.PutUint64(a[(2*i+1)*stride:], rows[4*i+1])
		binary.LittleEndian.PutUint64(b[2*i*stride:], rows[4*i+2])
		binary.LittleEndian.PutUint64(b[(2*i+1)*stride:], rows[4*i+3])
	}
}

func expandLuma(p []uint8) {
	i := 0
	if hasAVX2 {
		low := archsimd.BroadcastUint16x16(16)
		k := archsimd.BroadcastUint16x16(38155)
		r := archsimd.BroadcastUint16x16(64)
		f := func(q *[16]uint8) i16 {
			v := archsimd.LoadUint8x16Array(q).ExtendToUint16().SubSaturated(low)
			return v.ShiftAllLeft(8).MulHigh(k).Add(r).ShiftAllRight(7).Min(archsimd.BroadcastUint16x16(255)).BitsToInt16()
		}
		for ; i+32 <= len(p); i += 32 {
			a, b := bytesAt(p, i), bytesAt(p, i+16)
			store2(f(a), f(b), a, b)
		}
		archsimd.ClearAVXUpperBits()
	}
	expandLumaScalar(p[i:])
}

func expandChroma(p []uint8) {
	i := 0
	if hasAVX2 {
		mid := archsimd.BroadcastInt16x16(128)
		k := archsimd.BroadcastInt16x16(18651)
		r := archsimd.BroadcastInt16x16(32)
		f := func(q *[16]uint8) i16 {
			return clampU8(widen(q).Sub(mid).ShiftAllLeft(8).MulHigh(k).Add(r).ShiftAllRight(6).Add(mid))
		}
		for ; i+32 <= len(p); i += 32 {
			a, b := bytesAt(p, i), bytesAt(p, i+16)
			store2(f(a), f(b), a, b)
		}
		archsimd.ClearAVXUpperBits()
	}
	expandChromaScalar(p[i:])
}

func lumaRow(dst, p []uint8) { lumaRowScalar(dst, p) }

func forwardStrip(src []uint8, b *workspace, o int, out *[stripLen]int16) {
	forwardStripScalar(src, b, o, out)
}
