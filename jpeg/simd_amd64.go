//go:build goexperiment.simd && amd64 && !nosimd

package jpeg

import (
	"simd/archsimd"
	"unsafe"
)

var hasAVX2 = archsimd.X86.AVX2()

// The transforms below keep every value in 256-bit registers. The compiler
// spills 128-bit vectors with legacy SSE moves, which stall for a hundred
// cycles or more while the upper halves of the registers are in use.

var (
	narrow     = [32]int8{0, 2, 4, 6, 8, 10, 12, 14, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, 0, 2, 4, 6, 8, 10, 12, 14}
	swapMiddle = [8]uint32{0, 1, 4, 5, 2, 3, 6, 7}
	interleave = [32]int8{0, 1, 8, 9, 2, 3, 10, 11, 4, 5, 12, 13, 6, 7, 14, 15, 0, 1, 8, 9, 2, 3, 10, 11, 4, 5, 12, 13, 6, 7, 14, 15}
)

// pairs interleaves the two 128-bit halves of v.
func pairs(v archsimd.Int16x16, ord archsimd.Uint32x8, il archsimd.Int8x32) archsimd.Int16x16 {
	return v.AsUint32x8().Permute(ord).AsUint8x32().PermuteOrZeroGrouped(il).AsInt16x16()
}

func rows(a, b []int16) archsimd.Int16x16 {
	var v archsimd.Int16x16
	return v.SetLo(archsimd.LoadInt16x8Array((*[8]int16)(a))).SetHi(archsimd.LoadInt16x8Array((*[8]int16)(b)))
}

// idct computes libjpeg's accurate inverse DCT of the dequantized block b and
// stores the clamped samples.
func idct(dst []byte, stride int, b *[64]int16) {
	if !hasAVX2 {
		idctScalar(dst, stride, b)
		return
	}
	_ = dst[7*stride+7]
	if stride < 0 {
		panic("jpeg: negative stride")
	}
	ord, il := archsimd.LoadUint32x8Array(&swapMiddle), archsimd.LoadInt8x32Array(&interleave)
	w0 := rows(b[0:], b[32:])
	w1 := rows(b[8:], b[40:])
	w2 := rows(b[16:], b[48:])
	w3 := rows(b[24:], b[56:])
	arnd := archsimd.BroadcastInt32x8(1 << 10)

	// Even part.
	ap26 := pairs(w2, ord, il)
	ae2 := ap26.DotProductPairs(archsimd.BroadcastInt32x8(-701492911).AsInt16x16())
	ae3 := ap26.DotProductPairs(archsimd.BroadcastInt32x8(290531791).AsInt16x16())
	ap04 := pairs(w0, ord, il)
	ae0 := ap04.DotProductPairs(archsimd.BroadcastInt32x8(536879104).AsInt16x16()).Add(arnd)
	ae1 := ap04.DotProductPairs(archsimd.BroadcastInt32x8(-536862720).AsInt16x16()).Add(arnd)
	ax0, ax3 := ae0.Add(ae3), ae0.Sub(ae3)
	ax1, ax2 := ae1.Add(ae2), ae1.Sub(ae2)
	// Odd part.
	as73 := w3.Add(w3.ConcatPermute128Scalars(1, 0, w3))
	as51 := w1.Add(w1.ConcatPermute128Scalars(1, 0, w1))
	azz := as73.InterleaveLoGrouped(as51).ConcatPermute128Scalars(0, 3, as73.InterleaveHiGrouped(as51))
	az3 := azz.DotProductPairs(archsimd.BroadcastInt32x8(631367388).AsInt16x16())
	az4 := azz.DotProductPairs(archsimd.BroadcastInt32x8(421864865).AsInt16x16())
	ap71 := pairs(w3.ConcatPermute128Scalars(1, 2, w1), ord, il)
	ap53 := pairs(w1.ConcatPermute128Scalars(1, 2, w3), ord, il)
	ao0 := ap71.DotProductPairs(archsimd.BroadcastInt32x8(-483136319).AsInt16x16()).Add(az3)
	ao3 := ap71.DotProductPairs(archsimd.BroadcastInt32x8(322888499).AsInt16x16()).Add(az4)
	ao1 := ap53.DotProductPairs(archsimd.BroadcastInt32x8(-1375866960).AsInt16x16()).Add(az4)
	ao2 := ap53.DotProductPairs(archsimd.BroadcastInt32x8(273788413).AsInt16x16()).Add(az3)
	aA := ax0.Add(ao3).ShiftAllRight(11).SaturateToInt16ConcatGrouped(ax1.Add(ao2).ShiftAllRight(11))
	aB := ax2.Add(ao1).ShiftAllRight(11).SaturateToInt16ConcatGrouped(ax3.Add(ao0).ShiftAllRight(11))
	aC := ax3.Sub(ao0).ShiftAllRight(11).SaturateToInt16ConcatGrouped(ax2.Sub(ao1).ShiftAllRight(11))
	aD := ax1.Sub(ao2).ShiftAllRight(11).SaturateToInt16ConcatGrouped(ax0.Sub(ao3).ShiftAllRight(11))

	at0, at1 := aA.InterleaveLoGrouped(aB), aA.InterleaveHiGrouped(aB)
	at2, at3 := aC.InterleaveLoGrouped(aD), aC.InterleaveHiGrouped(aD)
	au0, au1 := at0.InterleaveLoGrouped(at1).AsInt64x4(), at0.InterleaveHiGrouped(at1).AsInt64x4()
	av0, av1 := at2.InterleaveLoGrouped(at3).AsInt64x4(), at2.InterleaveHiGrouped(at3).AsInt64x4()
	aw0, aw1 := au0.InterleaveLoGrouped(av0).AsInt16x16(), au0.InterleaveHiGrouped(av0).AsInt16x16()
	aw2, aw3 := au1.InterleaveLoGrouped(av1).AsInt16x16(), au1.InterleaveHiGrouped(av1).AsInt16x16()

	// Rounding, plus the level shift of 128.
	brnd := archsimd.BroadcastInt32x8(1<<17 + 128<<18)

	// Even part.
	bp26 := pairs(aw2, ord, il)
	be2 := bp26.DotProductPairs(archsimd.BroadcastInt32x8(-701492911).AsInt16x16())
	be3 := bp26.DotProductPairs(archsimd.BroadcastInt32x8(290531791).AsInt16x16())
	bp04 := pairs(aw0, ord, il)
	be0 := bp04.DotProductPairs(archsimd.BroadcastInt32x8(536879104).AsInt16x16()).Add(brnd)
	be1 := bp04.DotProductPairs(archsimd.BroadcastInt32x8(-536862720).AsInt16x16()).Add(brnd)
	bx0, bx3 := be0.Add(be3), be0.Sub(be3)
	bx1, bx2 := be1.Add(be2), be1.Sub(be2)
	// Odd part.
	bs73 := aw3.Add(aw3.ConcatPermute128Scalars(1, 0, aw3))
	bs51 := aw1.Add(aw1.ConcatPermute128Scalars(1, 0, aw1))
	bzz := bs73.InterleaveLoGrouped(bs51).ConcatPermute128Scalars(0, 3, bs73.InterleaveHiGrouped(bs51))
	bz3 := bzz.DotProductPairs(archsimd.BroadcastInt32x8(631367388).AsInt16x16())
	bz4 := bzz.DotProductPairs(archsimd.BroadcastInt32x8(421864865).AsInt16x16())
	bp71 := pairs(aw3.ConcatPermute128Scalars(1, 2, aw1), ord, il)
	bp53 := pairs(aw1.ConcatPermute128Scalars(1, 2, aw3), ord, il)
	bo0 := bp71.DotProductPairs(archsimd.BroadcastInt32x8(-483136319).AsInt16x16()).Add(bz3)
	bo3 := bp71.DotProductPairs(archsimd.BroadcastInt32x8(322888499).AsInt16x16()).Add(bz4)
	bo1 := bp53.DotProductPairs(archsimd.BroadcastInt32x8(-1375866960).AsInt16x16()).Add(bz4)
	bo2 := bp53.DotProductPairs(archsimd.BroadcastInt32x8(273788413).AsInt16x16()).Add(bz3)
	bA := bx0.Add(bo3).ShiftAllRight(18).SaturateToInt16ConcatGrouped(bx1.Add(bo2).ShiftAllRight(18))
	bB := bx2.Add(bo1).ShiftAllRight(18).SaturateToInt16ConcatGrouped(bx3.Add(bo0).ShiftAllRight(18))
	bC := bx3.Sub(bo0).ShiftAllRight(18).SaturateToInt16ConcatGrouped(bx2.Sub(bo1).ShiftAllRight(18))
	bD := bx1.Sub(bo2).ShiftAllRight(18).SaturateToInt16ConcatGrouped(bx0.Sub(bo3).ShiftAllRight(18))

	bt0, bt1 := bA.InterleaveLoGrouped(bB), bA.InterleaveHiGrouped(bB)
	bt2, bt3 := bC.InterleaveLoGrouped(bD), bC.InterleaveHiGrouped(bD)
	bu0, bu1 := bt0.InterleaveLoGrouped(bt1).AsInt64x4(), bt0.InterleaveHiGrouped(bt1).AsInt64x4()
	bv0, bv1 := bt2.InterleaveLoGrouped(bt3).AsInt64x4(), bt2.InterleaveHiGrouped(bt3).AsInt64x4()
	bw0, bw1 := bu0.InterleaveLoGrouped(bv0).AsInt16x16(), bu0.InterleaveHiGrouped(bv0).AsInt16x16()
	bw2, bw3 := bu1.InterleaveLoGrouped(bv1).AsInt16x16(), bu1.InterleaveHiGrouped(bv1).AsInt16x16()

	var zero archsimd.Int16x16
	top := archsimd.BroadcastInt16x16(255)
	sh := archsimd.LoadInt8x32Array(&narrow)
	p := unsafe.Pointer(unsafe.SliceData(dst))
	store2(p, stride, 0, 4, bw0.Max(zero).Min(top), sh)
	store2(p, stride, 1, 5, bw1.Max(zero).Min(top), sh)
	store2(p, stride, 2, 6, bw2.Max(zero).Min(top), sh)
	store2(p, stride, 3, 7, bw3.Max(zero).Min(top), sh)
	archsimd.ClearAVXUpperBits()
}

// store2 writes the two rows held by v as bytes.
func store2(p unsafe.Pointer, stride, i, j int, v archsimd.Int16x16, sh archsimd.Int8x32) {
	x := v.AsUint8x32().PermuteOrZeroGrouped(sh)
	*(*uint64)(unsafe.Add(p, i*stride)) = x.GetLo().AsUint64x2().GetElem(0)
	*(*uint64)(unsafe.Add(p, j*stride)) = x.GetHi().AsUint64x2().GetElem(1)
}

// fdct computes libjpeg's accurate forward DCT, scaled up by eight, of eight
// rows of samples and quantizes the result with q.
func fdct(out *[64]int16, src []byte, stride int, q *quantizer) {
	if !hasAVX2 {
		fdctScalar(out, src, stride, q)
		return
	}
	_ = src[7*stride+7]
	if stride < 0 {
		panic("jpeg: negative stride")
	}
	p := unsafe.Pointer(unsafe.SliceData(src))
	ord, il := archsimd.LoadUint32x8Array(&swapMiddle), archsimd.LoadInt8x32Array(&interleave)
	bias := archsimd.BroadcastInt16x16(128)
	xA := load2(p, 0, stride, bias, ord)
	xB := load2(p, 2*stride, stride, bias, ord)
	xC := load2(p, 4*stride, stride, bias, ord)
	xD := load2(p, 6*stride, stride, bias, ord)

	xt0, xt1 := xA.InterleaveLoGrouped(xB), xA.InterleaveHiGrouped(xB)
	xt2, xt3 := xC.InterleaveLoGrouped(xD), xC.InterleaveHiGrouped(xD)
	xu0, xu1 := xt0.InterleaveLoGrouped(xt1).AsInt64x4(), xt0.InterleaveHiGrouped(xt1).AsInt64x4()
	xv0, xv1 := xt2.InterleaveLoGrouped(xt3).AsInt64x4(), xt2.InterleaveHiGrouped(xt3).AsInt64x4()
	xw0, xw1 := xu0.InterleaveLoGrouped(xv0).AsInt16x16(), xu0.InterleaveHiGrouped(xv0).AsInt16x16()
	xw2, xw3 := xu1.InterleaveLoGrouped(xv1).AsInt16x16(), xu1.InterleaveHiGrouped(xv1).AsInt16x16()

	arnd := archsimd.BroadcastInt32x8(1 << 10)

	ar3 := xw3.ConcatPermute128Scalars(1, 0, xw3)
	ar2 := xw2.ConcatPermute128Scalars(1, 0, xw2)
	aS0, aD0 := xw0.Add(ar3), xw0.Sub(ar3) // [s07|s34], [d07|-d34]
	aS1, aD1 := xw1.Add(ar2), xw1.Sub(ar2) // [s16|s25], [d16|-d25]
	aq0 := aS0.ConcatPermute128Scalars(1, 0, aS0)
	aq1 := aS1.ConcatPermute128Scalars(1, 0, aS1)
	as0, as3 := aS0.Add(aq0), aS0.Sub(aq0) // the low lanes matter
	as1, as2 := aS1.Add(aq1), aS1.Sub(aq1)
	ap01 := as0.InterleaveLoGrouped(as1).ConcatPermute128Scalars(0, 2, as0.InterleaveHiGrouped(as1))
	ay0 := ap01.DotProductPairs(archsimd.BroadcastInt32x8(262148).AsInt16x16())
	ay4 := ap01.DotProductPairs(archsimd.BroadcastInt32x8(-262140).AsInt16x16())
	ap23 := as2.InterleaveLoGrouped(as3).ConcatPermute128Scalars(0, 2, as2.InterleaveHiGrouped(as3))
	ay2 := ap23.DotProductPairs(archsimd.BroadcastInt32x8(701436241).AsInt16x16()).Add(arnd).ShiftAllRight(11)
	ay6 := ap23.DotProductPairs(archsimd.BroadcastInt32x8(290575920).AsInt16x16()).Add(arnd).ShiftAllRight(11)
	aE0 := aD0.ConcatPermute128Scalars(1, 0, aD0) // [-d34|d07]
	azz := pairs(aD1.Sub(aE0), ord, il)           // d16+d34, -(d25+d07)
	az3 := azz.DotProductPairs(archsimd.BroadcastInt32x8(-631249188).AsInt16x16()).Add(arnd)
	az4 := azz.DotProductPairs(archsimd.BroadcastInt32x8(-421845599).AsInt16x16()).Add(arnd)
	ap47 := pairs(aE0, ord, il)
	ap56 := pairs(aD1.ConcatPermute128Scalars(1, 0, aD1), ord, il)
	ay7 := ap47.DotProductPairs(archsimd.BroadcastInt32x8(-483192001).AsInt16x16()).Add(az3).ShiftAllRight(11)
	ay1 := ap47.DotProductPairs(archsimd.BroadcastInt32x8(322837709).AsInt16x16()).Add(az4).ShiftAllRight(11)
	ay5 := ap56.DotProductPairs(archsimd.BroadcastInt32x8(-1375924144).AsInt16x16()).Add(az4).ShiftAllRight(11)
	ay3 := ap56.DotProductPairs(archsimd.BroadcastInt32x8(273764867).AsInt16x16()).Add(az3).ShiftAllRight(11)
	aA := ay0.SaturateToInt16ConcatGrouped(ay1)
	aB := ay2.SaturateToInt16ConcatGrouped(ay3)
	aC := ay4.SaturateToInt16ConcatGrouped(ay5)
	aD := ay6.SaturateToInt16ConcatGrouped(ay7)

	at0, at1 := aA.InterleaveLoGrouped(aB), aA.InterleaveHiGrouped(aB)
	at2, at3 := aC.InterleaveLoGrouped(aD), aC.InterleaveHiGrouped(aD)
	au0, au1 := at0.InterleaveLoGrouped(at1).AsInt64x4(), at0.InterleaveHiGrouped(at1).AsInt64x4()
	av0, av1 := at2.InterleaveLoGrouped(at3).AsInt64x4(), at2.InterleaveHiGrouped(at3).AsInt64x4()
	aw0, aw1 := au0.InterleaveLoGrouped(av0).AsInt16x16(), au0.InterleaveHiGrouped(av0).AsInt16x16()
	aw2, aw3 := au1.InterleaveLoGrouped(av1).AsInt16x16(), au1.InterleaveHiGrouped(av1).AsInt16x16()

	brnd, btwo := archsimd.BroadcastInt32x8(1<<14), archsimd.BroadcastInt32x8(2)

	br3 := aw3.ConcatPermute128Scalars(1, 0, aw3)
	br2 := aw2.ConcatPermute128Scalars(1, 0, aw2)
	bS0, bD0 := aw0.Add(br3), aw0.Sub(br3) // [s07|s34], [d07|-d34]
	bS1, bD1 := aw1.Add(br2), aw1.Sub(br2) // [s16|s25], [d16|-d25]
	bq0 := bS0.ConcatPermute128Scalars(1, 0, bS0)
	bq1 := bS1.ConcatPermute128Scalars(1, 0, bS1)
	bs0, bs3 := bS0.Add(bq0), bS0.Sub(bq0) // the low lanes matter
	bs1, bs2 := bS1.Add(bq1), bS1.Sub(bq1)
	bp01 := bs0.InterleaveLoGrouped(bs1).ConcatPermute128Scalars(0, 2, bs0.InterleaveHiGrouped(bs1))
	by0 := bp01.DotProductPairs(archsimd.BroadcastInt32x8(65537).AsInt16x16()).Add(btwo).ShiftAllRight(2)
	by4 := bp01.DotProductPairs(archsimd.BroadcastInt32x8(-65535).AsInt16x16()).Add(btwo).ShiftAllRight(2)
	bp23 := bs2.InterleaveLoGrouped(bs3).ConcatPermute128Scalars(0, 2, bs2.InterleaveHiGrouped(bs3))
	by2 := bp23.DotProductPairs(archsimd.BroadcastInt32x8(701436241).AsInt16x16()).Add(brnd).ShiftAllRight(15)
	by6 := bp23.DotProductPairs(archsimd.BroadcastInt32x8(290575920).AsInt16x16()).Add(brnd).ShiftAllRight(15)
	bE0 := bD0.ConcatPermute128Scalars(1, 0, bD0) // [-d34|d07]
	bzz := pairs(bD1.Sub(bE0), ord, il)           // d16+d34, -(d25+d07)
	bz3 := bzz.DotProductPairs(archsimd.BroadcastInt32x8(-631249188).AsInt16x16()).Add(brnd)
	bz4 := bzz.DotProductPairs(archsimd.BroadcastInt32x8(-421845599).AsInt16x16()).Add(brnd)
	bp47 := pairs(bE0, ord, il)
	bp56 := pairs(bD1.ConcatPermute128Scalars(1, 0, bD1), ord, il)
	by7 := bp47.DotProductPairs(archsimd.BroadcastInt32x8(-483192001).AsInt16x16()).Add(bz3).ShiftAllRight(15)
	by1 := bp47.DotProductPairs(archsimd.BroadcastInt32x8(322837709).AsInt16x16()).Add(bz4).ShiftAllRight(15)
	by5 := bp56.DotProductPairs(archsimd.BroadcastInt32x8(-1375924144).AsInt16x16()).Add(bz4).ShiftAllRight(15)
	by3 := bp56.DotProductPairs(archsimd.BroadcastInt32x8(273764867).AsInt16x16()).Add(bz3).ShiftAllRight(15)
	bA := by0.SaturateToInt16ConcatGrouped(by1)
	bB := by2.SaturateToInt16ConcatGrouped(by3)
	bC := by4.SaturateToInt16ConcatGrouped(by5)
	bD := by6.SaturateToInt16ConcatGrouped(by7)

	quant16(out, q, 0, bA, ord)
	quant16(out, q, 16, bB, ord)
	quant16(out, q, 32, bC, ord)
	quant16(out, q, 48, bD, ord)
	archsimd.ClearAVXUpperBits()
}

// load2 reads two rows of samples as [a.lo b.lo | a.hi b.hi], the layout the
// transpose expects.
func load2(p unsafe.Pointer, off, stride int, bias archsimd.Int16x16, ord archsimd.Uint32x8) archsimd.Int16x16 {
	var v archsimd.Uint64x2
	v = v.SetElem(0, *(*uint64)(unsafe.Add(p, off))).SetElem(1, *(*uint64)(unsafe.Add(p, off+stride)))
	return v.AsUint8x16().ExtendToUint16().AsInt16x16().Sub(bias).AsUint32x8().Permute(ord).AsInt16x16()
}

func quant16(out *[64]int16, q *quantizer, i int, v archsimd.Int16x16, ord archsimd.Uint32x8) {
	v = v.AsUint32x8().Permute(ord).AsInt16x16()
	corr := archsimd.LoadUint16x16Array((*[16]uint16)(q.corr[i:]))
	recip := archsimd.LoadUint16x16Array((*[16]uint16)(q.recip[i:]))
	scale := archsimd.LoadUint16x16Array((*[16]uint16)(q.scale[i:]))
	a := v.Abs().AsUint16x16().Add(corr).MulHigh(recip).MulHigh(scale).AsInt16x16()
	a.MulSign(v).StoreArray((*[16]int16)(out[i:]))
}

// nonzero returns a mask of the nonzero coefficients.
func nonzero(b *[64]int16) uint64 {
	if !hasAVX2 {
		return nonzeroScalar(b)
	}
	var zero archsimd.Int8x32
	x := archsimd.LoadInt16x16Array((*[16]int16)(b[0:]))
	y := archsimd.LoadInt16x16Array((*[16]int16)(b[16:]))
	z := archsimd.LoadInt16x16Array((*[16]int16)(b[32:]))
	w := archsimd.LoadInt16x16Array((*[16]int16)(b[48:]))
	lo := saturate8(x, y).Equal(zero).ToBits()
	hi := saturate8(z, w).Equal(zero).ToBits()
	archsimd.ClearAVXUpperBits()
	return ^(uint64(lo) | uint64(hi)<<32)
}

// saturate8 maps nonzero 16-bit values to nonzero bytes, in order.
func saturate8(a, b archsimd.Int16x16) archsimd.Int8x32 {
	one := archsimd.BroadcastInt16x16(1)
	a, b = a.Abs().AsUint16x16().Min(one.AsUint16x16()).AsInt16x16(), b.Abs().AsUint16x16().Min(one.AsUint16x16()).AsInt16x16()
	// [a.lo b.lo | a.hi b.hi] in bytes, then reorder the quadwords.
	v := a.Or(b.ShiftAllLeft(8)).AsInt8x32().AsUint8x32()
	sh := archsimd.LoadInt8x32Array(&unweave)
	return v.PermuteOrZeroGrouped(sh).AsUint32x8().Permute(archsimd.LoadUint32x8Array(&swapMiddle)).AsInt8x32()
}

var unweave = [32]int8{0, 2, 4, 6, 8, 10, 12, 14, 1, 3, 5, 7, 9, 11, 13, 15, 0, 2, 4, 6, 8, 10, 12, 14, 1, 3, 5, 7, 9, 11, 13, 15}

var (
	pickRG = [32]int8{0, -1, 1, -1, 4, -1, 5, -1, 8, -1, 9, -1, 12, -1, 13, -1, 0, -1, 1, -1, 4, -1, 5, -1, 8, -1, 9, -1, 12, -1, 13, -1}
	pickBG = [32]int8{2, -1, 1, -1, 6, -1, 5, -1, 10, -1, 9, -1, 14, -1, 13, -1, 2, -1, 1, -1, 6, -1, 5, -1, 10, -1, 9, -1, 14, -1, 13, -1}
	take0  = [32]int8{0, 4, 8, 12, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, 0, 4, 8, 12, -1, -1, -1, -1, -1, -1, -1, -1}
)

// convertRow converts n RGBA pixels to YCbCr.
func convertRow(y, cb, cr, src []byte, n int) {
	i := 0
	if hasAVX2 && n >= 8 {
		y, cb, cr, src := y[:n], cb[:n], cr[:n], src[:4*n]
		rg, bg, t0 := archsimd.LoadInt8x32Array(&pickRG), archsimd.LoadInt8x32Array(&pickBG), archsimd.LoadInt8x32Array(&take0)
		kY1, kY2 := archsimd.BroadcastInt32x8(1447447691).AsInt16x16(), archsimd.BroadcastInt32x8(1073749295).AsInt16x16()
		// Blue is weighted by 32768, out of int16 range, so halve and double.
		kB, kR := archsimd.BroadcastInt32x8(-1422666547).AsInt16x16(), archsimd.BroadcastInt32x8(-1798182097).AsInt16x16()
		half := archsimd.BroadcastInt32x8(32768)
		off := archsimd.BroadcastInt32x8(128<<16 + 32767)
		red := archsimd.BroadcastInt32x8(255)
		for ; i+8 <= n; i += 8 {
			x := archsimd.LoadUint8x32Array((*[32]uint8)(src[4*i:]))
			a := x.PermuteOrZeroGrouped(rg).AsInt16x16()
			b := x.PermuteOrZeroGrouped(bg).AsInt16x16()
			yy := a.DotProductPairs(kY1).Add(b.DotProductPairs(kY2)).Add(half).ShiftAllRight(16)
			blue := b.AsInt32x8().And(red).ShiftAllLeft(15)
			rr := a.AsInt32x8().And(red).ShiftAllLeft(15)
			u := a.DotProductPairs(kB).Add(blue).Add(off).ShiftAllRight(16)
			v := b.DotProductPairs(kR).Add(rr).Add(off).ShiftAllRight(16)
			put8(y[i:], yy, t0)
			put8(cb[i:], u, t0)
			put8(cr[i:], v, t0)
		}
		archsimd.ClearAVXUpperBits()
	}
	convertRowScalar(y[i:], cb[i:], cr[i:], src[4*i:], n-i)
}

func put8(dst []byte, v archsimd.Int32x8, sh archsimd.Int8x32) {
	x := v.AsUint8x32().PermuteOrZeroGrouped(sh)
	*(*uint64)(unsafe.Pointer((*[8]byte)(dst))) = x.GetLo().Or(x.GetHi()).AsUint64x2().GetElem(0)
}

var evenBytes = [32]int8{0, 2, 4, 6, 8, 10, 12, 14, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, 0, 2, 4, 6, 8, 10, 12, 14}

// halve2x2 averages 2x2 squares of two rows into n samples.
func halve2x2(dst, a, b []byte, n int) {
	i := 0
	if hasAVX2 {
		ones := archsimd.BroadcastInt8x32(1)
		two := archsimd.BroadcastInt16x16(2)
		sh := archsimd.LoadInt8x32Array(&evenBytes)
		for ; i+16 <= n; i += 16 {
			x := archsimd.LoadUint8x32Array((*[32]uint8)(a[2*i:])).DotProductPairsSaturated(ones)
			y := archsimd.LoadUint8x32Array((*[32]uint8)(b[2*i:])).DotProductPairsSaturated(ones)
			v := x.Add(y).Add(two).ShiftAllRight(2).AsUint8x32().PermuteOrZeroGrouped(sh)
			v.GetLo().Or(v.GetHi()).StoreArray((*[16]uint8)(dst[i:]))
		}
		archsimd.ClearAVXUpperBits()
	}
	for ; i < n; i++ {
		dst[i] = byte((int(a[2*i]) + int(a[2*i+1]) + int(b[2*i]) + int(b[2*i+1]) + 2) >> 2)
	}
}
