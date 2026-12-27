//go:build goexperiment.simd && amd64 && !nosimd

package jpeg

import (
	"simd/archsimd"
	"unsafe"
)

var hasAVX2 = archsimd.X86.AVX2()

// join interleaves two vectors of eight values into one of eight pairs.
func join(a, b archsimd.Int16x8) archsimd.Int16x16 {
	var v archsimd.Int16x16
	return v.SetLo(a.InterleaveLo(b)).SetHi(a.InterleaveHi(b))
}

var narrow = [32]int8{0, 2, 4, 6, 8, 10, 12, 14, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, 0, 2, 4, 6, 8, 10, 12, 14}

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
	r0 := archsimd.LoadInt16x8Array((*[8]int16)(b[0:]))
	r1 := archsimd.LoadInt16x8Array((*[8]int16)(b[8:]))
	r2 := archsimd.LoadInt16x8Array((*[8]int16)(b[16:]))
	r3 := archsimd.LoadInt16x8Array((*[8]int16)(b[24:]))
	r4 := archsimd.LoadInt16x8Array((*[8]int16)(b[32:]))
	r5 := archsimd.LoadInt16x8Array((*[8]int16)(b[40:]))
	r6 := archsimd.LoadInt16x8Array((*[8]int16)(b[48:]))
	r7 := archsimd.LoadInt16x8Array((*[8]int16)(b[56:]))
	arnd := archsimd.BroadcastInt32x8(1 << 10)

	// Even part.
	ap26 := join(r2, r6)
	ae2 := ap26.DotProductPairs(archsimd.BroadcastInt32x8(-701492911).AsInt16x16())
	ae3 := ap26.DotProductPairs(archsimd.BroadcastInt32x8(290531791).AsInt16x16())
	ap04 := join(r0, r4)
	ae0 := ap04.DotProductPairs(archsimd.BroadcastInt32x8(536879104).AsInt16x16()).Add(arnd)
	ae1 := ap04.DotProductPairs(archsimd.BroadcastInt32x8(-536862720).AsInt16x16()).Add(arnd)
	ax0, ax3 := ae0.Add(ae3), ae0.Sub(ae3)
	ax1, ax2 := ae1.Add(ae2), ae1.Sub(ae2)
	// Odd part.
	azz := join(r7.Add(r3), r5.Add(r1))
	az3 := azz.DotProductPairs(archsimd.BroadcastInt32x8(631367388).AsInt16x16())
	az4 := azz.DotProductPairs(archsimd.BroadcastInt32x8(421864865).AsInt16x16())
	ap71 := join(r7, r1)
	ap53 := join(r5, r3)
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

	r0, r4 = aw0.GetLo(), aw0.GetHi()
	r1, r5 = aw1.GetLo(), aw1.GetHi()
	r2, r6 = aw2.GetLo(), aw2.GetHi()
	r3, r7 = aw3.GetLo(), aw3.GetHi()
	// Rounding, plus the level shift of 128.
	brnd := archsimd.BroadcastInt32x8(1<<17 + 128<<18)

	// Even part.
	bp26 := join(r2, r6)
	be2 := bp26.DotProductPairs(archsimd.BroadcastInt32x8(-701492911).AsInt16x16())
	be3 := bp26.DotProductPairs(archsimd.BroadcastInt32x8(290531791).AsInt16x16())
	bp04 := join(r0, r4)
	be0 := bp04.DotProductPairs(archsimd.BroadcastInt32x8(536879104).AsInt16x16()).Add(brnd)
	be1 := bp04.DotProductPairs(archsimd.BroadcastInt32x8(-536862720).AsInt16x16()).Add(brnd)
	bx0, bx3 := be0.Add(be3), be0.Sub(be3)
	bx1, bx2 := be1.Add(be2), be1.Sub(be2)
	// Odd part.
	bzz := join(r7.Add(r3), r5.Add(r1))
	bz3 := bzz.DotProductPairs(archsimd.BroadcastInt32x8(631367388).AsInt16x16())
	bz4 := bzz.DotProductPairs(archsimd.BroadcastInt32x8(421864865).AsInt16x16())
	bp71 := join(r7, r1)
	bp53 := join(r5, r3)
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
	bias := archsimd.BroadcastInt16x8(128)
	// Rows 0|4, 1|5, 2|6 and 3|7, 8 bits wide, ready for the transpose.
	m0 := load8(p, 0, bias)
	m1 := load8(p, stride, bias)
	m2 := load8(p, 2*stride, bias)
	m3 := load8(p, 3*stride, bias)
	m4 := load8(p, 4*stride, bias)
	m5 := load8(p, 5*stride, bias)
	m6 := load8(p, 6*stride, bias)
	m7 := load8(p, 7*stride, bias)
	// Same layout as the packed output of the transform passes.
	xA, xB, xC, xD := halves(m0, m1), halves(m2, m3), halves(m4, m5), halves(m6, m7)

	xt0, xt1 := xA.InterleaveLoGrouped(xB), xA.InterleaveHiGrouped(xB)
	xt2, xt3 := xC.InterleaveLoGrouped(xD), xC.InterleaveHiGrouped(xD)
	xu0, xu1 := xt0.InterleaveLoGrouped(xt1).AsInt64x4(), xt0.InterleaveHiGrouped(xt1).AsInt64x4()
	xv0, xv1 := xt2.InterleaveLoGrouped(xt3).AsInt64x4(), xt2.InterleaveHiGrouped(xt3).AsInt64x4()
	xw0, xw1 := xu0.InterleaveLoGrouped(xv0).AsInt16x16(), xu0.InterleaveHiGrouped(xv0).AsInt16x16()
	xw2, xw3 := xu1.InterleaveLoGrouped(xv1).AsInt16x16(), xu1.InterleaveHiGrouped(xv1).AsInt16x16()

	arnd := archsimd.BroadcastInt32x8(1 << 10)
	c0, c4 := xw0.GetLo(), xw0.GetHi()
	c1, c5 := xw1.GetLo(), xw1.GetHi()
	c2, c6 := xw2.GetLo(), xw2.GetHi()
	c3, c7 := xw3.GetLo(), xw3.GetHi()

	as07, ad07 := c0.Add(c7), c0.Sub(c7)
	as16, ad16 := c1.Add(c6), c1.Sub(c6)
	as25, ad25 := c2.Add(c5), c2.Sub(c5)
	as34, ad34 := c3.Add(c4), c3.Sub(c4)
	as0, as3 := as07.Add(as34), as07.Sub(as34)
	as1, as2 := as16.Add(as25), as16.Sub(as25)
	ay0 := as0.Add(as1).ShiftAllLeft(2)
	ay4 := as0.Sub(as1).ShiftAllLeft(2)
	ap := join(as2, as3)
	ay2 := ap.DotProductPairs(archsimd.BroadcastInt32x8(701436241).AsInt16x16()).Add(arnd).ShiftAllRight(11)
	ay6 := ap.DotProductPairs(archsimd.BroadcastInt32x8(290575920).AsInt16x16()).Add(arnd).ShiftAllRight(11)
	// d34, d25, d16, d07 are libjpeg's tmp4 to tmp7.
	azz := join(ad34.Add(ad16), ad25.Add(ad07))
	az3 := azz.DotProductPairs(archsimd.BroadcastInt32x8(631367388).AsInt16x16()).Add(arnd)
	az4 := azz.DotProductPairs(archsimd.BroadcastInt32x8(421864865).AsInt16x16()).Add(arnd)
	ap47 := join(ad34, ad07)
	ap56 := join(ad25, ad16)
	ay7 := ap47.DotProductPairs(archsimd.BroadcastInt32x8(-483136319).AsInt16x16()).Add(az3).ShiftAllRight(11)
	ay1 := ap47.DotProductPairs(archsimd.BroadcastInt32x8(322888499).AsInt16x16()).Add(az4).ShiftAllRight(11)
	ay5 := ap56.DotProductPairs(archsimd.BroadcastInt32x8(-1375866960).AsInt16x16()).Add(az4).ShiftAllRight(11)
	ay3 := ap56.DotProductPairs(archsimd.BroadcastInt32x8(273788413).AsInt16x16()).Add(az3).ShiftAllRight(11)

	aA := widen(ay0).SaturateToInt16ConcatGrouped(ay1)
	aB := ay2.SaturateToInt16ConcatGrouped(ay3)
	aC := widen(ay4).SaturateToInt16ConcatGrouped(ay5)
	aD := ay6.SaturateToInt16ConcatGrouped(ay7)

	at0, at1 := aA.InterleaveLoGrouped(aB), aA.InterleaveHiGrouped(aB)
	at2, at3 := aC.InterleaveLoGrouped(aD), aC.InterleaveHiGrouped(aD)
	au0, au1 := at0.InterleaveLoGrouped(at1).AsInt64x4(), at0.InterleaveHiGrouped(at1).AsInt64x4()
	av0, av1 := at2.InterleaveLoGrouped(at3).AsInt64x4(), at2.InterleaveHiGrouped(at3).AsInt64x4()
	aw0, aw1 := au0.InterleaveLoGrouped(av0).AsInt16x16(), au0.InterleaveHiGrouped(av0).AsInt16x16()
	aw2, aw3 := au1.InterleaveLoGrouped(av1).AsInt16x16(), au1.InterleaveHiGrouped(av1).AsInt16x16()

	brnd := archsimd.BroadcastInt32x8(1 << 14)
	btwo := archsimd.BroadcastInt16x8(2)
	c0, c4 = aw0.GetLo(), aw0.GetHi()
	c1, c5 = aw1.GetLo(), aw1.GetHi()
	c2, c6 = aw2.GetLo(), aw2.GetHi()
	c3, c7 = aw3.GetLo(), aw3.GetHi()

	bs07, bd07 := c0.Add(c7), c0.Sub(c7)
	bs16, bd16 := c1.Add(c6), c1.Sub(c6)
	bs25, bd25 := c2.Add(c5), c2.Sub(c5)
	bs34, bd34 := c3.Add(c4), c3.Sub(c4)
	bs0, bs3 := bs07.Add(bs34), bs07.Sub(bs34)
	bs1, bs2 := bs16.Add(bs25), bs16.Sub(bs25)
	by0 := bs0.Add(bs1).Add(btwo).ShiftAllRight(2)
	by4 := bs0.Sub(bs1).Add(btwo).ShiftAllRight(2)
	bp := join(bs2, bs3)
	by2 := bp.DotProductPairs(archsimd.BroadcastInt32x8(701436241).AsInt16x16()).Add(brnd).ShiftAllRight(15)
	by6 := bp.DotProductPairs(archsimd.BroadcastInt32x8(290575920).AsInt16x16()).Add(brnd).ShiftAllRight(15)
	// d34, d25, d16, d07 are libjpeg's tmp4 to tmp7.
	bzz := join(bd34.Add(bd16), bd25.Add(bd07))
	bz3 := bzz.DotProductPairs(archsimd.BroadcastInt32x8(631367388).AsInt16x16()).Add(brnd)
	bz4 := bzz.DotProductPairs(archsimd.BroadcastInt32x8(421864865).AsInt16x16()).Add(brnd)
	bp47 := join(bd34, bd07)
	bp56 := join(bd25, bd16)
	by7 := bp47.DotProductPairs(archsimd.BroadcastInt32x8(-483136319).AsInt16x16()).Add(bz3).ShiftAllRight(15)
	by1 := bp47.DotProductPairs(archsimd.BroadcastInt32x8(322888499).AsInt16x16()).Add(bz4).ShiftAllRight(15)
	by5 := bp56.DotProductPairs(archsimd.BroadcastInt32x8(-1375866960).AsInt16x16()).Add(bz4).ShiftAllRight(15)
	by3 := bp56.DotProductPairs(archsimd.BroadcastInt32x8(273788413).AsInt16x16()).Add(bz3).ShiftAllRight(15)

	quant8(out, q, 0, by0)
	quant8(out, q, 8, narrow32(by1))
	quant8(out, q, 16, narrow32(by2))
	quant8(out, q, 24, narrow32(by3))
	quant8(out, q, 32, by4)
	quant8(out, q, 40, narrow32(by5))
	quant8(out, q, 48, narrow32(by6))
	quant8(out, q, 56, narrow32(by7))
	archsimd.ClearAVXUpperBits()
}

func load8(p unsafe.Pointer, off int, bias archsimd.Int16x8) archsimd.Int16x8 {
	var v archsimd.Uint64x2
	v = v.SetElem(0, *(*uint64)(unsafe.Add(p, off)))
	return v.AsUint8x16().ExtendLo8ToUint16().AsInt16x8().Sub(bias)
}

// halves returns [a.lo b.lo | a.hi b.hi].
func halves(a, b archsimd.Int16x8) archsimd.Int16x16 {
	var v archsimd.Int64x4
	x, y := a.AsInt64x2(), b.AsInt64x2()
	return v.SetLo(x.InterleaveLo(y)).SetHi(x.InterleaveHi(y)).AsInt16x16()
}

func widen(a archsimd.Int16x8) archsimd.Int32x8 { return a.ExtendToInt32() }

func narrow32(a archsimd.Int32x8) archsimd.Int16x8 {
	return a.GetLo().SaturateToInt16Concat(a.GetHi())
}

func quant8(out *[64]int16, q *quantizer, i int, v archsimd.Int16x8) {
	o := (*[8]int16)(out[i:])
	corr := archsimd.LoadUint16x8Array((*[8]uint16)(q.corr[i:]))
	recip := archsimd.LoadUint16x8Array((*[8]uint16)(q.recip[i:]))
	scale := archsimd.LoadUint16x8Array((*[8]uint16)(q.scale[i:]))
	a := v.Abs().AsUint16x8().Add(corr).MulHigh(recip).MulHigh(scale).AsInt16x8()
	a.MulSign(v).StoreArray(o)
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
	return v.PermuteOrZeroGrouped(sh).AsUint32x8().Permute(archsimd.LoadUint32x8Array(&quadOrder)).AsInt8x32()
}

var unweave = [32]int8{0, 2, 4, 6, 8, 10, 12, 14, 1, 3, 5, 7, 9, 11, 13, 15, 0, 2, 4, 6, 8, 10, 12, 14, 1, 3, 5, 7, 9, 11, 13, 15}
var quadOrder = [8]uint32{0, 1, 4, 5, 2, 3, 6, 7}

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
