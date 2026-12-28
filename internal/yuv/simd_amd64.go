//go:build goexperiment.simd && amd64 && !nosimd

package yuv

import "simd/archsimd"

var hasAVX2 = archsimd.X86.AVX2()

var joinLanes = [8]uint32{0, 1, 4, 5, 2, 3, 6, 7}

func load16(p []uint16) archsimd.Int16x16 {
	return archsimd.LoadUint16x16Array((*[16]uint16)(p)).BitsToInt16()
}

var lowBytes = [32]int8{
	0, 2, 4, 6, 8, 10, 12, 14, -1, -1, -1, -1, -1, -1, -1, -1,
	0, 2, 4, 6, 8, 10, 12, 14, -1, -1, -1, -1, -1, -1, -1, -1,
}

func narrow(dst []uint8, src []uint16, mul, add int32) {
	n := 0
	if hasAVX2 {
		low := archsimd.LoadInt8x32Array(&lowBytes)
		even := archsimd.LoadUint32x8Array(&joinLanes)
		if mul == 1<<14 && add == 0 {
			for ; n+16 <= len(dst) && n+16 <= len(src); n += 16 {
				v := load16(src[n:]).AsUint8x32().PermuteOrZeroGrouped(low)
				v.AsUint32x8().Permute(even).GetLo().AsUint8x16().StoreArray((*[16]uint8)(dst[n:]))
			}
		} else {
			k := archsimd.BroadcastInt32x8(mul | 1<<16).AsInt16x16()
			rnd := archsimd.BroadcastInt32x8(add)
			zero, top := archsimd.Int16x16{}, archsimd.BroadcastInt16x16(255)
			for ; n+16 <= len(dst) && n+16 <= len(src); n += 16 {
				v := load16(src[n:])
				a := v.InterleaveLoGrouped(zero).DotProductPairs(k).Add(rnd).ShiftAllRight(14)
				b := v.InterleaveHiGrouped(zero).DotProductPairs(k).Add(rnd).ShiftAllRight(14)
				w := a.SaturateToInt16ConcatGrouped(b).Max(zero).Min(top).AsUint8x32().PermuteOrZeroGrouped(low)
				w.AsUint32x8().Permute(even).GetLo().AsUint8x16().StoreArray((*[16]uint8)(dst[n:]))
			}
		}
		archsimd.ClearAVXUpperBits()
	}
	narrowScalar(dst[n:], src[n:], mul, add)
}

// row8 converts pixels sixteen at a time and returns how many it did.
func (c *converter) row8(dst []uint8, y, u, v []uint16) int {
	if !hasAVX2 {
		return 0
	}
	offY, offC := archsimd.BroadcastInt16x16(int16(c.offY)), archsimd.BroadcastInt16x16(int16(c.offC))
	two := func(a, b int32) archsimd.Int16x16 {
		return archsimd.BroadcastInt32x8(a&0xffff | b<<16).AsInt16x16()
	}
	kr, kb := two(c.y, c.rv), two(c.y, c.bu)
	kg := two(-c.gu, -c.gv)
	ky := two(c.y, 0)
	rnd := archsimd.BroadcastInt32x8(c.rnd)
	zero, top := archsimd.Int16x16{}, archsimd.BroadcastInt16x16(255)
	alpha := archsimd.BroadcastInt16x16(-256)
	sh := archsimd.BroadcastUint32x8(uint32(c.shift))
	i := 0
	for ; i+16 <= len(y) && i+16 <= len(u) && i+16 <= len(v); i += 16 {
		l, cb, cr := load16(y[i:]).Sub(offY), load16(u[i:]).Sub(offC), load16(v[i:]).Sub(offC)
		lr0, lr1 := l.InterleaveLoGrouped(cr), l.InterleaveHiGrouped(cr)
		lb0, lb1 := l.InterleaveLoGrouped(cb), l.InterleaveHiGrouped(cb)
		c0, c1 := cb.InterleaveLoGrouped(cr), cb.InterleaveHiGrouped(cr)
		r := lr0.DotProductPairs(kr).Add(rnd).ShiftRight(sh).
			SaturateToInt16ConcatGrouped(lr1.DotProductPairs(kr).Add(rnd).ShiftRight(sh)).Max(zero).Min(top)
		b := lb0.DotProductPairs(kb).Add(rnd).ShiftRight(sh).
			SaturateToInt16ConcatGrouped(lb1.DotProductPairs(kb).Add(rnd).ShiftRight(sh)).Max(zero).Min(top)
		g := lr0.DotProductPairs(ky).Add(c0.DotProductPairs(kg)).Add(rnd).ShiftRight(sh).
			SaturateToInt16ConcatGrouped(lr1.DotProductPairs(ky).Add(c1.DotProductPairs(kg)).Add(rnd).ShiftRight(sh)).Max(zero).Min(top)
		rg, ba := r.Or(g.ShiftAllLeft(8)), b.Or(alpha)
		p0, p1 := rg.InterleaveLoGrouped(ba), rg.InterleaveHiGrouped(ba)
		out := dst[4*i:][:64]
		p0.ConcatPermute128Scalars(0, 2, p1).AsUint8x32().StoreArray((*[32]uint8)(out))
		p0.ConcatPermute128Scalars(1, 3, p1).AsUint8x32().StoreArray((*[32]uint8)(out[32:]))
	}
	archsimd.ClearAVXUpperBits()
	return i
}

func widen(dst []uint16, src []uint8) {
	i := 0
	if hasAVX2 {
		for ; i+16 <= len(dst) && i+16 <= len(src); i += 16 {
			archsimd.LoadUint8x16Array((*[16]uint8)(src[i:])).ExtendToUint16().StoreArray((*[16]uint16)(dst[i:]))
		}
		archsimd.ClearAVXUpperBits()
	}
	widenScalar(dst[i:], src[i:])
}

func sumRows(dst, near, far []uint16) {
	i := 0
	if hasAVX2 {
		for ; i+16 <= len(dst) && i+16 <= len(near) && i+16 <= len(far); i += 16 {
			a := archsimd.LoadUint16x16Array((*[16]uint16)(near[i:]))
			b := archsimd.LoadUint16x16Array((*[16]uint16)(far[i:]))
			a.Add(a).Add(a).Add(b).StoreArray((*[16]uint16)(dst[i:]))
		}
		archsimd.ClearAVXUpperBits()
	}
	sumRowsScalar(dst[i:], near[i:], far[i:])
}

func sumRows8(dst []uint16, near, far []uint8) {
	i := 0
	if hasAVX2 {
		for ; i+16 <= len(dst) && i+16 <= len(near) && i+16 <= len(far); i += 16 {
			a := archsimd.LoadUint8x16Array((*[16]uint8)(near[i:])).ExtendToUint16()
			b := archsimd.LoadUint8x16Array((*[16]uint8)(far[i:])).ExtendToUint16()
			a.Add(a).Add(a).Add(b).StoreArray((*[16]uint16)(dst[i:]))
		}
		archsimd.ClearAVXUpperBits()
	}
	sumRowsScalar(dst[i:], near[i:], far[i:])
}

func quarter(p []uint16) {
	i := 0
	if hasAVX2 {
		two := archsimd.BroadcastUint16x16(2)
		for ; i+16 <= len(p); i += 16 {
			q := (*[16]uint16)(p[i:])
			archsimd.LoadUint16x16Array(q).Add(two).ShiftAllRight(2).StoreArray(q)
		}
		archsimd.ClearAVXUpperBits()
	}
	quarterScalar(p[i:])
}

func spread(dst, sum []uint16) {
	i := 1
	if hasAVX2 {
		eight := archsimd.BroadcastUint16x16(8)
		for ; i+16 <= len(sum) && 2*i+31 <= len(dst); i += 16 {
			a := archsimd.LoadUint16x16Array((*[16]uint16)(sum[i-1:]))
			b := archsimd.LoadUint16x16Array((*[16]uint16)(sum[i:]))
			t := a.Add(b).Add(eight)
			p := t.Add(a.Add(a)).ShiftAllRight(4)
			q := t.Add(b.Add(b)).ShiftAllRight(4)
			lo, hi := p.InterleaveLoGrouped(q), p.InterleaveHiGrouped(q)
			out := dst[2*i-1:][:32]
			lo.ConcatPermute128Scalars(0, 2, hi).StoreArray((*[16]uint16)(out))
			lo.ConcatPermute128Scalars(1, 3, hi).StoreArray((*[16]uint16)(out[16:]))
		}
		archsimd.ClearAVXUpperBits()
	}
	spreadScalar(dst, sum, i)
}
