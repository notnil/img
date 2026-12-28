//go:build goexperiment.simd && amd64 && !nosimd

package av1

import "simd/archsimd"

var hasAVX2 = archsimd.X86.AVX2()

type (
	i16 = archsimd.Int16x16
	i32 = archsimd.Int32x8
	u32 = archsimd.Uint32x8
)

// joinLanes puts the quadwords of two packed vectors back in order.
var joinLanes = [8]uint32{0, 1, 4, 5, 2, 3, 6, 7}

func load16(p []uint16) i16 { return archsimd.LoadUint16x16Array((*[16]uint16)(p)).BitsToInt16() }

func store16(p []uint16, v i16) { v.ToBits().StoreArray((*[16]uint16)(p)) }

func load8(p []uint16) i32 {
	return archsimd.LoadUint16x8Array((*[8]uint16)(p)).ExtendToUint32().BitsToInt32()
}

func store4(p []uint16, v archsimd.Uint16x8) {
	d := (*[4]uint16)(p)
	x := v.ReshapeToUint64s().GetElem(0)
	d[0], d[1], d[2], d[3] = uint16(x), uint16(x>>16), uint16(x>>32), uint16(x>>48)
}

// storeN stores the first w samples of v, for w of 4, 8 or at least 16.
func storeN(p []uint16, v i16, w int) {
	switch {
	case w >= 16:
		store16(p, v)
	case w >= 8:
		v.GetLo().ToBits().StoreArray((*[8]uint16)(p))
	default:
		store4(p, v.GetLo().ToBits())
	}
}

func inverse(v *lanes, kind, lg, n int, low bool, limit int32) {
	if !hasAVX2 {
		inverseScalar(v, kind, lg, n, low, limit)
		return
	}
	size := 1 << lg
	if kind == kindIdentity {
		mul, round := archsimd.BroadcastInt32x8(1697), archsimd.BroadcastInt32x8(2048)
		half := archsimd.BroadcastInt32x8(1024)
		for i := range v[:size&127] {
			x := archsimd.LoadInt32x8Array(&v[i])
			switch lg {
			case 2:
				x = x.Add(x.Mul(mul).Add(round).ShiftAllRight(12))
			case 3:
				x = x.Add(x)
			case 4:
				x = x.Add(x).Add(x.Mul(mul).Add(half).ShiftAllRight(11))
			default:
				x = x.ShiftAllLeft(2)
			}
			x.StoreArray(&v[i])
		}
		archsimd.ClearAVXUpperBits()
		return
	}
	lo, hi := archsimd.BroadcastInt32x8(^limit), archsimd.BroadcastInt32x8(limit)
	if kind != kindDCT {
		switch lg {
		case 2:
			iadst4Vec(v)
		case 3:
			iadst8Vec(v, lo, hi)
		default:
			iadst16Vec(v, lo, hi)
		}
		if kind == kindFlip {
			for i := range size / 2 {
				a, b := archsimd.LoadInt32x8Array(&v[i&63]), archsimd.LoadInt32x8Array(&v[(size-1-i)&63])
				b.StoreArray(&v[i&63])
				a.StoreArray(&v[(size-1-i)&63])
			}
		}
		archsimd.ClearAVXUpperBits()
		return
	}
	switch lg {
	case 2:
		idct4Vec(v, lo, hi)
	case 3:
		idct8Vec(v, lo, hi)
	case 4:
		if low {
			idct16lowVec(v, lo, hi)
		} else {
			idct16Vec(v, lo, hi)
		}
	case 5:
		if low {
			idct32lowVec(v, lo, hi)
		} else {
			idct32Vec(v, lo, hi)
		}
	default:
		if low {
			idct64lowVec(v, lo, hi)
		} else {
			idct64Vec(v, lo, hi)
		}
	}
	archsimd.ClearAVXUpperBits()
}

func iadst4Vec(v *lanes) {
	a, b := archsimd.LoadInt32x8Array(&v[0]), archsimd.LoadInt32x8Array(&v[1])
	c, d := archsimd.LoadInt32x8Array(&v[2]), archsimd.LoadInt32x8Array(&v[3])
	k1321, k3803 := archsimd.BroadcastInt32x8(1321), archsimd.BroadcastInt32x8(3803-4096)
	k2482, k3344 := archsimd.BroadcastInt32x8(2482-4096), archsimd.BroadcastInt32x8(3344-4096)
	r := archsimd.BroadcastInt32x8(2048)
	bk := b.Mul(k3344)
	o0 := a.Mul(k1321).Add(c.Mul(k3803)).Add(d.Mul(k2482)).Add(bk).Add(r).ShiftAllRight(12).Add(c).Add(d).Add(b)
	o1 := a.Mul(k2482).Sub(c.Mul(k1321)).Sub(d.Mul(k3803)).Add(bk).Add(r).ShiftAllRight(12).Add(a).Sub(d).Add(b)
	o2 := a.Sub(c).Add(d).Mul(archsimd.BroadcastInt32x8(209)).Add(archsimd.BroadcastInt32x8(128)).ShiftAllRight(8)
	o3 := a.Mul(k3803).Add(c.Mul(k2482)).Sub(d.Mul(k1321)).Sub(bk).Add(r).ShiftAllRight(12).Add(a).Add(c).Sub(b)
	o0.StoreArray(&v[0])
	o1.StoreArray(&v[1])
	o2.StoreArray(&v[2])
	o3.StoreArray(&v[3])
}

func turn8(in, out *[8][8]int32, round int32, shift uint8, limit int32) {
	if !hasAVX2 {
		turn8Scalar(in, out, round, shift, limit)
		return
	}
	rnd, sh := archsimd.BroadcastInt32x8(round), archsimd.BroadcastUint32x8(uint32(shift))
	lo, hi := archsimd.BroadcastInt32x8(^limit), archsimd.BroadcastInt32x8(limit)
	at := func(i int) i32 {
		return archsimd.LoadInt32x8Array(&in[i]).Add(rnd).ShiftRight(sh).Max(lo).Min(hi)
	}
	r0, r1, r2, r3 := at(0), at(1), at(2), at(3)
	r4, r5, r6, r7 := at(4), at(5), at(6), at(7)
	a0, a1 := r0.InterleaveLoGrouped(r1).AsInt64x4(), r0.InterleaveHiGrouped(r1).AsInt64x4()
	a2, a3 := r2.InterleaveLoGrouped(r3).AsInt64x4(), r2.InterleaveHiGrouped(r3).AsInt64x4()
	a4, a5 := r4.InterleaveLoGrouped(r5).AsInt64x4(), r4.InterleaveHiGrouped(r5).AsInt64x4()
	a6, a7 := r6.InterleaveLoGrouped(r7).AsInt64x4(), r6.InterleaveHiGrouped(r7).AsInt64x4()
	b0, b1 := a0.InterleaveLoGrouped(a2).AsInt32x8(), a0.InterleaveHiGrouped(a2).AsInt32x8()
	b2, b3 := a1.InterleaveLoGrouped(a3).AsInt32x8(), a1.InterleaveHiGrouped(a3).AsInt32x8()
	b4, b5 := a4.InterleaveLoGrouped(a6).AsInt32x8(), a4.InterleaveHiGrouped(a6).AsInt32x8()
	b6, b7 := a5.InterleaveLoGrouped(a7).AsInt32x8(), a5.InterleaveHiGrouped(a7).AsInt32x8()
	b0.ConcatPermute128Scalars(0, 2, b4).StoreArray(&out[0])
	b1.ConcatPermute128Scalars(0, 2, b5).StoreArray(&out[1])
	b2.ConcatPermute128Scalars(0, 2, b6).StoreArray(&out[2])
	b3.ConcatPermute128Scalars(0, 2, b7).StoreArray(&out[3])
	b0.ConcatPermute128Scalars(1, 3, b4).StoreArray(&out[4])
	b1.ConcatPermute128Scalars(1, 3, b5).StoreArray(&out[5])
	b2.ConcatPermute128Scalars(1, 3, b6).StoreArray(&out[6])
	b3.ConcatPermute128Scalars(1, 3, b7).StoreArray(&out[7])
	archsimd.ClearAVXUpperBits()
}

func addResidue(dst []uint16, st, w, h int, c *[8]lanes, maxv int32) {
	if !hasAVX2 {
		addResidueScalar(dst, st, w, h, c, maxv)
		return
	}
	join := archsimd.LoadUint32x8Array(&joinLanes)
	eight, top := archsimd.BroadcastInt32x8(8), archsimd.BroadcastInt16x16(int16(maxv))
	zero := archsimd.Int16x16{}
	if w < 16 {
		v := &c[0]
		for y := range h {
			r := archsimd.LoadInt32x8Array(&v[y&63]).Add(eight).ShiftAllRight(4)
			p := r.SaturateToInt16ConcatGrouped(r).AsUint32x8().Permute(join).AsInt16x16()
			row := dst[y*st:]
			if w == 4 {
				q := archsimd.LoadUint16x8Array((*[8]uint16)(row)).BitsToInt16()
				q = q.AddSaturated(p.GetLo()).Max(zero.GetLo()).Min(top.GetLo())
				store4(row, q.ToBits())
				continue
			}
			q := archsimd.LoadUint16x8Array((*[8]uint16)(row)).BitsToInt16()
			q.AddSaturated(p.GetLo()).Max(zero.GetLo()).Min(top.GetLo()).ToBits().StoreArray((*[8]uint16)(row))
		}
		archsimd.ClearAVXUpperBits()
		return
	}
	for x := 0; x < w; x += 16 {
		a, b := &c[x>>3&7], &c[(x>>3+1)&7]
		for y := range h {
			r0 := archsimd.LoadInt32x8Array(&a[y&63]).Add(eight).ShiftAllRight(4)
			r1 := archsimd.LoadInt32x8Array(&b[y&63]).Add(eight).ShiftAllRight(4)
			r := r0.SaturateToInt16ConcatGrouped(r1).AsUint32x8().Permute(join).AsInt16x16()
			row := dst[y*st+x:]
			store16(row, load16(row).AddSaturated(r).Max(zero).Min(top))
		}
	}
	archsimd.ClearAVXUpperBits()
}

func addFlat(dst []uint16, st, w, h int, v, maxv int32) {
	if !hasAVX2 {
		addFlatScalar(dst, st, w, h, v, maxv)
		return
	}
	add := archsimd.BroadcastInt16x16(int16(min(max(v, -32768), 32767)))
	top, zero := archsimd.BroadcastInt16x16(int16(maxv)), archsimd.Int16x16{}
	for y := range h {
		if w < 16 {
			row := dst[y*st:]
			q := archsimd.LoadUint16x8Array((*[8]uint16)(row)).BitsToInt16()
			q = q.AddSaturated(add.GetLo()).Max(zero.GetLo()).Min(top.GetLo())
			if w == 4 {
				store4(row, q.ToBits())
			} else {
				q.ToBits().StoreArray((*[8]uint16)(row))
			}
			continue
		}
		row := dst[y*st:][:w]
		for ; len(row) >= 16; row = row[16:] {
			store16(row, load16(row).AddSaturated(add).Max(zero).Min(top))
		}
	}
	archsimd.ClearAVXUpperBits()
}

// weigh returns the sum of two samples times their weights for 16 positions,
// as two vectors in the order that packing undoes.
func weigh(a, b, k i16) (i32, i32) {
	return a.InterleaveLoGrouped(b).DotProductPairs(k), a.InterleaveHiGrouped(b).DotProductPairs(k)
}

func pair(a, b int32) i16 {
	return archsimd.BroadcastInt32x8(a&0xffff | b<<16).AsInt16x16()
}

func loadWeights(p []uint8) i16 {
	return archsimd.LoadUint8x16Array((*[16]uint8)(p)).ExtendToUint16().BitsToInt16()
}

func predSmooth(dst []uint16, st int, e *edgeBuf, w, h int) {
	if !hasAVX2 || w < 8 {
		predSmoothScalar(dst, st, e, w, h)
		return
	}
	wv := smWeights[h : 2*h]
	right, bottom := int32(e[edgeMid+w]), int32(e[edgeMid-h])
	full := archsimd.BroadcastInt16x16(256)
	for x := 0; x < w; x += 16 {
		// v*top + u*left + (256-u)*right + the terms of the row
		var u i16
		if w == 8 {
			u = archsimd.LoadUint8x16Array((*[16]uint8)(smWeights[8:])).ExtendToUint16().BitsToInt16()
		} else {
			u = loadWeights(smWeights[w+x:])
		}
		top := load16(e[edgeMid+1+x:])
		inv := full.Sub(u)
		rgt := archsimd.BroadcastInt16x16(int16(right))
		s0 := inv.InterleaveLoGrouped(archsimd.Int16x16{}).DotProductPairs(rgt)
		s1 := inv.InterleaveHiGrouped(archsimd.Int16x16{}).DotProductPairs(rgt)
		t0, t1 := top.InterleaveLoGrouped(u), top.InterleaveHiGrouped(u)
		for y, v := range wv {
			k := pair(int32(v), int32(e[edgeMid-1-y]))
			base := archsimd.BroadcastInt32x8((256-int32(v))*bottom + 256)
			a := t0.DotProductPairs(k).Add(s0).Add(base).ShiftAllRight(9)
			b := t1.DotProductPairs(k).Add(s1).Add(base).ShiftAllRight(9)
			storeN(dst[y*st+x:], a.SaturateToInt16ConcatGrouped(b), w)
		}
	}
	archsimd.ClearAVXUpperBits()
}

func predSmoothV(dst []uint16, st int, e *edgeBuf, w, h int) {
	if !hasAVX2 || w < 8 {
		predSmoothVScalar(dst, st, e, w, h)
		return
	}
	bottom := archsimd.BroadcastInt16x16(int16(e[edgeMid-h]))
	round := archsimd.BroadcastInt32x8(128)
	for x := 0; x < w; x += 16 {
		top := load16(e[edgeMid+1+x:])
		t0, t1 := top.InterleaveLoGrouped(bottom), top.InterleaveHiGrouped(bottom)
		for y, v := range smWeights[h : 2*h] {
			k := pair(int32(v), 256-int32(v))
			a := t0.DotProductPairs(k).Add(round).ShiftAllRight(8)
			b := t1.DotProductPairs(k).Add(round).ShiftAllRight(8)
			storeN(dst[y*st+x:], a.SaturateToInt16ConcatGrouped(b), w)
		}
	}
	archsimd.ClearAVXUpperBits()
}

func predSmoothH(dst []uint16, st int, e *edgeBuf, w, h int) {
	if !hasAVX2 || w < 8 {
		predSmoothHScalar(dst, st, e, w, h)
		return
	}
	right := int32(e[edgeMid+w])
	full, round := archsimd.BroadcastInt16x16(256), archsimd.BroadcastInt32x8(128)
	for x := 0; x < w; x += 16 {
		u := loadWeights(smWeights[w+x:])
		inv := full.Sub(u)
		t0, t1 := u.InterleaveLoGrouped(inv), u.InterleaveHiGrouped(inv)
		for y := range h {
			k := pair(int32(e[edgeMid-1-y]), right)
			a := t0.DotProductPairs(k).Add(round).ShiftAllRight(8)
			b := t1.DotProductPairs(k).Add(round).ShiftAllRight(8)
			storeN(dst[y*st+x:], a.SaturateToInt16ConcatGrouped(b), w)
		}
	}
	archsimd.ClearAVXUpperBits()
}

func predPaeth(dst []uint16, st int, e *edgeBuf, w, h int) {
	if !hasAVX2 {
		predPaethScalar(dst, st, e, w, h)
		return
	}
	tl := archsimd.BroadcastInt16x16(int16(e[edgeMid]))
	for x := 0; x < w; x += 16 {
		t := load16(e[edgeMid+1+x:])
		dt := t.Sub(tl)
		dl := dt.Abs() // distance of the estimate from the left sample
		for y := range h {
			l := archsimd.BroadcastInt16x16(int16(e[edgeMid-1-y]))
			d := l.Sub(tl)
			da, dc := d.Abs(), dt.Add(d).Abs()
			// Left unless something is closer, then top unless the corner is.
			v := tl.IfElse(da.Greater(dc), t)
			v = v.IfElse(dl.Greater(da.Min(dc)), l)
			storeN(dst[y*st+x:], v, w)
		}
	}
	archsimd.ClearAVXUpperBits()
}

func slantRow(row, top []uint16, base, last int, frac uint32, up int) {
	n := 0
	if base < last {
		n = min(len(row), (last-base+up)>>up)
	}
	if !hasAVX2 || n < 8 {
		slantRowScalar(row, top, base, last, frac, up)
		return
	}
	k := pair(int32(64-frac), int32(frac))
	round := archsimd.BroadcastInt32x8(32)
	s := top[base:]
	x := 0
	if up == 0 {
		for ; x+16 <= n && x+17 <= len(s); x += 16 {
			a, b := weigh(load16(s[x:]), load16(s[x+1:]), k)
			a, b = a.Add(round).ShiftAllRight(6), b.Add(round).ShiftAllRight(6)
			store16(row[x:], a.SaturateToInt16ConcatGrouped(b))
		}
		if x+8 <= n {
			a := load8(s[x:]).AsInt16x16()
			b := load8(s[x+1:]).ShiftAllLeft(16).AsInt16x16()
			v := a.Or(b).DotProductPairs(k).Add(round).ShiftAllRight(6)
			v = v.SaturateToInt16ConcatGrouped(v).AsUint32x8().Permute(archsimd.LoadUint32x8Array(&joinLanes)).AsInt32x8()
			v.GetLo().AsInt16x8().ToBits().StoreArray((*[8]uint16)(row[x:]))
			x += 8
		}
	} else if 2*n+8 <= len(s) {
		for ; x+8 <= n; x += 8 {
			v := load16(s[2*x:]).DotProductPairs(k).Add(round).ShiftAllRight(6)
			v = v.SaturateToInt16ConcatGrouped(v).AsUint32x8().Permute(archsimd.LoadUint32x8Array(&joinLanes)).AsInt32x8()
			v.GetLo().AsInt16x8().ToBits().StoreArray((*[8]uint16)(row[x:]))
		}
	}
	archsimd.ClearAVXUpperBits()
	if x < len(row) {
		slantRowScalar(row[x:], top, base+x<<up, last, frac, up)
	}
}

func transpose16(dst []uint16, st int, src []uint16, ss, w, h int) {
	if !hasAVX2 || w < 8 || h < 8 {
		transpose16Scalar(dst, st, src, ss, w, h)
		return
	}
	for y := 0; y < h; y += 8 {
		for x := 0; x < w; x += 8 {
			flip8(dst[y*st+x:], st, src[x*ss+y:], ss)
		}
	}
	archsimd.ClearAVXUpperBits()
}

// flip8 transposes eight rows of eight samples.
func flip8(dst []uint16, ds int, src []uint16, ss int) {
	at := func(i int) i16 { // rows i and i+4
		return archsimd.Int16x16{}.SetLo(archsimd.LoadUint16x8Array((*[8]uint16)(src[i*ss:])).BitsToInt16()).
			SetHi(archsimd.LoadUint16x8Array((*[8]uint16)(src[(i+4)*ss:])).BitsToInt16())
	}
	r0, r1, r2, r3 := at(0), at(1), at(2), at(3)
	a0, a1 := r0.InterleaveLoGrouped(r1).AsInt32x8(), r0.InterleaveHiGrouped(r1).AsInt32x8()
	a2, a3 := r2.InterleaveLoGrouped(r3).AsInt32x8(), r2.InterleaveHiGrouped(r3).AsInt32x8()
	// Each holds columns two by two for rows 0-3 and 4-7.
	b0, b1 := a0.InterleaveLoGrouped(a2).AsInt64x4(), a0.InterleaveHiGrouped(a2).AsInt64x4()
	b2, b3 := a1.InterleaveLoGrouped(a3).AsInt64x4(), a1.InterleaveHiGrouped(a3).AsInt64x4()
	put := func(i int, v archsimd.Int64x4) {
		lo, hi := v.ConcatPermute128Scalars(0, 2, v), v.ConcatPermute128Scalars(1, 3, v)
		c, d := lo.InterleaveLoGrouped(hi), lo.InterleaveHiGrouped(hi)
		c.GetLo().AsInt16x8().ToBits().StoreArray((*[8]uint16)(dst[i*ds:]))
		d.GetLo().AsInt16x8().ToBits().StoreArray((*[8]uint16)(dst[(i+1)*ds:]))
	}
	put(0, b0)
	put(2, b1)
	put(4, b2)
	put(6, b3)
}
