//go:build goexperiment.simd && amd64 && !nosimd

package hevc

import (
	"math"
	"simd/archsimd"
)

var hasAVX2 = archsimd.X86.AVX2()

type (
	i16 = archsimd.Int16x16
	u16 = archsimd.Uint16x16
	i32 = archsimd.Int32x8
)

func load16(p []uint16) u16 { return archsimd.LoadUint16x16Array((*[16]uint16)(p)) }

func load32(p []int32) i32 { return archsimd.LoadInt32x8Array((*[8]int32)(p)) }

// load2 loads eight samples each of two lines.
func load2(a, b []uint16) u16 {
	return archsimd.Uint16x16{}.SetLo(archsimd.LoadUint16x8Array((*[8]uint16)(a))).SetHi(archsimd.LoadUint16x8Array((*[8]uint16)(b)))
}

func store2(a, b []uint16, v u16) {
	v.GetLo().StoreArray((*[8]uint16)(a))
	v.GetHi().StoreArray((*[8]uint16)(b))
}

// store stores sixteen samples, or eight if n is eight.
func store(p []uint16, v u16, n int) {
	if n >= 16 {
		v.StoreArray((*[16]uint16)(p))
	} else {
		v.GetLo().StoreArray((*[8]uint16)(p))
	}
}

// pairs holds the odd rows of the transforms of 4 to 32 points two by two:
// pairs[lg-2][i*16+j] multiplies inputs 4i+1 and 4i+3 for output j.
var pairs = func() (t [4][8 * 16][16]int16) {
	for s := range t {
		n := 4 << s
		for i := range n / 4 {
			for j := range n / 2 {
				for l := range 8 {
					t[s][i*16+j][2*l] = int16(basis[(4*i+1)*32/n][j])
					if 4*i+3 < n {
						t[s][i*16+j][2*l+1] = int16(basis[(4*i+3)*32/n][j])
					}
				}
			}
		}
	}
	return t
}()

func inverseLanes(dst []int32, ds int, src []int32, ss, lg, last, shift int, clip bool) {
	if !hasAVX2 {
		inverseLanesScalar(dst, ds, src, ss, lg, last, shift, clip)
		return
	}
	n := 1 << lg
	low := archsimd.BroadcastInt32x8(0xffff)
	pair := func(a, b int) i16 {
		v := load32(src[a*ss:]).And(low)
		if b <= last {
			v = v.Or(load32(src[b*ss:]).ShiftAllLeft(16))
		}
		return v.AsInt16x16()
	}
	var bufs [2][16][8]int32
	e, o := &bufs[0], &bufs[1]
	{
		v := load32(src).ShiftAllLeft(6)
		w := v
		if n/2 <= last {
			h := load32(src[n/2*ss:]).ShiftAllLeft(6)
			v, w = v.Add(h), w.Sub(h)
		}
		v.StoreArray(&e[0])
		w.StoreArray(&e[1])
	}
	r, sh := archsimd.BroadcastInt32x8(1<<(shift-1)), archsimd.BroadcastUint32x8(uint32(shift))
	lo, hi := archsimd.BroadcastInt32x8(math.MinInt32), archsimd.BroadcastInt32x8(math.MaxInt32)
	if clip {
		lo, hi = archsimd.BroadcastInt32x8(-32768), archsimd.BroadcastInt32x8(32767)
	}
	for s := range min(lg-1, 4) {
		size := 4 << s
		step := n / size
		half := size / 2
		tab := &pairs[s]
		count := 0
		var in [8][16]int16
		for i := 0; i < size/4 && (4*i+1)*step <= last; i++ {
			pair((4*i+1)*step, (4*i+3)*step).StoreArray(&in[i&7])
			count++
		}
		switch {
		case count == 0:
			*o = [16][8]int32{}
		case count == 1:
			a := archsimd.LoadInt16x16Array(&in[0])
			for j := range half {
				a.DotProductPairs(archsimd.LoadInt16x16Array(&tab[j&15])).StoreArray(&o[j&15])
			}
		case count == 2:
			a, b := archsimd.LoadInt16x16Array(&in[0]), archsimd.LoadInt16x16Array(&in[1])
			for j := range half {
				j &= 15
				a.DotProductPairs(archsimd.LoadInt16x16Array(&tab[j])).Add(
					b.DotProductPairs(archsimd.LoadInt16x16Array(&tab[16+j]))).StoreArray(&o[j])
			}
		default:
			a, b := archsimd.LoadInt16x16Array(&in[0]), archsimd.LoadInt16x16Array(&in[1])
			c, d := archsimd.LoadInt16x16Array(&in[2]), archsimd.LoadInt16x16Array(&in[3])
			for j := range half {
				j &= 15
				v := a.DotProductPairs(archsimd.LoadInt16x16Array(&tab[j])).Add(
					b.DotProductPairs(archsimd.LoadInt16x16Array(&tab[16+j])))
				w := c.DotProductPairs(archsimd.LoadInt16x16Array(&tab[32+j])).Add(
					d.DotProductPairs(archsimd.LoadInt16x16Array(&tab[48+j])))
				v.Add(w).StoreArray(&o[j])
			}
			if count > 4 {
				a, b := archsimd.LoadInt16x16Array(&in[4]), archsimd.LoadInt16x16Array(&in[5])
				c, d := archsimd.LoadInt16x16Array(&in[6]), archsimd.LoadInt16x16Array(&in[7])
				for j := range half {
					j &= 15
					v := a.DotProductPairs(archsimd.LoadInt16x16Array(&tab[64+j])).Add(
						b.DotProductPairs(archsimd.LoadInt16x16Array(&tab[80+j])))
					w := c.DotProductPairs(archsimd.LoadInt16x16Array(&tab[96+j])).Add(
						d.DotProductPairs(archsimd.LoadInt16x16Array(&tab[112+j])))
					v.Add(w).Add(archsimd.LoadInt32x8Array(&o[j])).StoreArray(&o[j])
				}
			}
		}
		if size == n {
			for j := range half {
				a, b := archsimd.LoadInt32x8Array(&e[j&15]).Add(r), archsimd.LoadInt32x8Array(&o[j&15])
				a.Add(b).ShiftRight(sh).Max(lo).Min(hi).StoreArray((*[8]int32)(dst[j*ds:]))
				a.Sub(b).ShiftRight(sh).Max(lo).Min(hi).StoreArray((*[8]int32)(dst[(n-1-j)*ds:]))
			}
			break
		}
		for j := half - 1; j >= 0; j-- {
			a, b := archsimd.LoadInt32x8Array(&e[j&15]), archsimd.LoadInt32x8Array(&o[j&15])
			a.Add(b).StoreArray(&o[j&15])
			a.Sub(b).StoreArray(&o[(size-1-j)&15])
		}
		e, o = o, e
	}
	archsimd.ClearAVXUpperBits()
}

func turn8(dst *[64]int32, src []int32, stride int) {
	if !hasAVX2 {
		turn8Scalar(dst, src, stride)
		return
	}
	r0, r1, r2, r3 := load32(src), load32(src[stride:]), load32(src[2*stride:]), load32(src[3*stride:])
	r4, r5, r6, r7 := load32(src[4*stride:]), load32(src[5*stride:]), load32(src[6*stride:]), load32(src[7*stride:])
	a0, a1 := r0.InterleaveLoGrouped(r1).AsInt64x4(), r0.InterleaveHiGrouped(r1).AsInt64x4()
	a2, a3 := r2.InterleaveLoGrouped(r3).AsInt64x4(), r2.InterleaveHiGrouped(r3).AsInt64x4()
	a4, a5 := r4.InterleaveLoGrouped(r5).AsInt64x4(), r4.InterleaveHiGrouped(r5).AsInt64x4()
	a6, a7 := r6.InterleaveLoGrouped(r7).AsInt64x4(), r6.InterleaveHiGrouped(r7).AsInt64x4()
	b0, b1 := a0.InterleaveLoGrouped(a2).AsInt32x8(), a0.InterleaveHiGrouped(a2).AsInt32x8()
	b2, b3 := a1.InterleaveLoGrouped(a3).AsInt32x8(), a1.InterleaveHiGrouped(a3).AsInt32x8()
	b4, b5 := a4.InterleaveLoGrouped(a6).AsInt32x8(), a4.InterleaveHiGrouped(a6).AsInt32x8()
	b6, b7 := a5.InterleaveLoGrouped(a7).AsInt32x8(), a5.InterleaveHiGrouped(a7).AsInt32x8()
	b0.ConcatPermute128Scalars(0, 2, b4).StoreArray((*[8]int32)(dst[0:]))
	b1.ConcatPermute128Scalars(0, 2, b5).StoreArray((*[8]int32)(dst[8:]))
	b2.ConcatPermute128Scalars(0, 2, b6).StoreArray((*[8]int32)(dst[16:]))
	b3.ConcatPermute128Scalars(0, 2, b7).StoreArray((*[8]int32)(dst[24:]))
	b0.ConcatPermute128Scalars(1, 3, b4).StoreArray((*[8]int32)(dst[32:]))
	b1.ConcatPermute128Scalars(1, 3, b5).StoreArray((*[8]int32)(dst[40:]))
	b2.ConcatPermute128Scalars(1, 3, b6).StoreArray((*[8]int32)(dst[48:]))
	b3.ConcatPermute128Scalars(1, 3, b7).StoreArray((*[8]int32)(dst[56:]))
	archsimd.ClearAVXUpperBits()
}

func addLanes(dst []uint16, stride int, lanes []int32, n int, maxv int32) {
	if !hasAVX2 || maxv > 4095 {
		addLanesScalar(dst, stride, lanes, n, maxv)
		return
	}
	zero, top := archsimd.Int16x16{}, archsimd.BroadcastInt16x16(int16(maxv))
	for x := 0; x < n; x += 8 {
		c := (*[64]int32)(lanes[8*x:])
		at := func(i int) i32 { return archsimd.LoadInt32x8Array((*[8]int32)(c[8*i:])) }
		// Lines 0-3 of two columns at a time in the low half, 4-7 in the high.
		a0, a1 := at(0).SaturateToInt16ConcatGrouped(at(2)), at(1).SaturateToInt16ConcatGrouped(at(3))
		a2, a3 := at(4).SaturateToInt16ConcatGrouped(at(6)), at(5).SaturateToInt16ConcatGrouped(at(7))
		b0, b1 := a0.InterleaveLoGrouped(a1).AsInt32x8(), a0.InterleaveHiGrouped(a1).AsInt32x8()
		b2, b3 := a2.InterleaveLoGrouped(a3).AsInt32x8(), a2.InterleaveHiGrouped(a3).AsInt32x8()
		c0, c1 := b0.InterleaveLoGrouped(b1).AsInt64x4(), b0.InterleaveHiGrouped(b1).AsInt64x4()
		c2, c3 := b2.InterleaveLoGrouped(b3).AsInt64x4(), b2.InterleaveHiGrouped(b3).AsInt64x4()
		d := dst[x:]
		put := func(y int, v archsimd.Int64x4) {
			p, q := d[y*stride:], d[(y+4)*stride:]
			s := load2(p, q).BitsToInt16().AddSaturated(v.AsInt16x16()).Max(zero).Min(top)
			store2(p, q, s.ToBits())
		}
		put(0, c0.InterleaveLoGrouped(c2))
		put(1, c0.InterleaveHiGrouped(c2))
		put(2, c1.InterleaveLoGrouped(c3))
		put(3, c1.InterleaveHiGrouped(c3))
	}
	archsimd.ClearAVXUpperBits()
}

func addFlat(dst []uint16, stride, n int, v, maxv int32) {
	if !hasAVX2 || n < 8 || maxv > 4095 {
		addFlatScalar(dst, stride, n, v, maxv)
		return
	}
	a, zero, top := archsimd.BroadcastInt16x16(int16(v)), archsimd.Int16x16{}, archsimd.BroadcastInt16x16(int16(maxv))
	if n == 8 {
		for y := 0; y < 8; y += 2 {
			p, q := dst[y*stride:], dst[(y+1)*stride:]
			store2(p, q, load2(p, q).BitsToInt16().AddSaturated(a).Max(zero).Min(top).ToBits())
		}
	} else {
		for y := range n {
			row := dst[y*stride:][:n]
			for x := 0; x < n; x += 16 {
				p := row[x:]
				store(p, load16(p).BitsToInt16().AddSaturated(a).Max(zero).Min(top).ToBits(), 16)
			}
		}
	}
	archsimd.ClearAVXUpperBits()
}

// ramp counts up from one.
var ramp = [32]uint16{
	1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16,
	17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32,
}

func planar(dst []uint16, stride int, top, left *[80]uint16, lg, depth int) {
	if !hasAVX2 || lg < 3 || depth > 10 {
		planarScalar(dst, stride, top, left, lg)
		return
	}
	n := 1 << lg
	tr, bl := archsimd.BroadcastUint16x16(top[n+1]), archsimd.BroadcastUint16x16(left[n+1])
	size := archsimd.BroadcastUint16x16(uint16(n))
	// Shift with a multiplication, as shifts by a variable count are slow.
	shift := archsimd.BroadcastUint16x16(1 << (15 - lg))
	for x := 0; x < n; x += 16 {
		k := load16(ramp[x:])
		w := size.Sub(k) // weight of the left column
		t := load16(top[1+x:])
		// What does not depend on the left column changes evenly.
		sum := t.Mul(size).Add(k.Mul(tr)).Add(size)
		step := bl.Sub(t)
		for y := range n {
			sum = sum.Add(step)
			v := sum.Add(w.Mul(archsimd.BroadcastUint16x16(left[1+y]))).MulHigh(shift)
			store(dst[y*stride+x:], v, n)
		}
	}
	archsimd.ClearAVXUpperBits()
}

func slant(dst []uint16, stride int, line *[113]uint16, n, angle, depth int) {
	if !hasAVX2 || n < 8 || depth > 10 {
		slantScalar(dst, stride, line, n, angle)
		return
	}
	round := archsimd.BroadcastUint16x16(16)
	for y := range n {
		pos := (y + 1) * angle
		f := pos & 31
		src := line[33+pos>>5:]
		if f == 0 {
			for x := 0; x < n; x += 16 {
				store(dst[y*stride+x:], load16(src[x:]), n)
			}
			continue
		}
		a, b := archsimd.BroadcastUint16x16(uint16(32-f)), archsimd.BroadcastUint16x16(uint16(f))
		for x := 0; x < n; x += 16 {
			v := load16(src[x:]).Mul(a).Add(load16(src[x+1:]).Mul(b)).Add(round).ShiftAllRight(5)
			store(dst[y*stride+x:], v, n)
		}
	}
	archsimd.ClearAVXUpperBits()
}

func transpose(dst []uint16, stride int, src []uint16, n int) {
	if !hasAVX2 || n < 8 {
		transposeScalar(dst, stride, src, n)
		return
	}
	for y := 0; y < n; y += 8 {
		for x := 0; x < n; x += 8 {
			flip8(dst[y*stride+x:], stride, src[x*n+y:], n)
		}
	}
	archsimd.ClearAVXUpperBits()
}

// flip8 transposes eight rows of eight samples.
func flip8(dst []uint16, ds int, src []uint16, ss int) {
	r0, r1 := load2(src, src[4*ss:]), load2(src[ss:], src[5*ss:])
	r2, r3 := load2(src[2*ss:], src[6*ss:]), load2(src[3*ss:], src[7*ss:])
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

func saoBands(dst, src []uint16, offset *[4]int16, first, depth int) {
	x := 0
	if hasAVX2 && depth <= 12 && len(dst) >= 16 {
		var table [16]int16
		for i, v := range offset {
			table[i], table[8+i] = v, v
		}
		tab := archsimd.LoadInt16x16Array(&table).AsInt8x32()
		start, mask := archsimd.BroadcastInt16x16(int16(first)), archsimd.BroadcastInt16x16(31)
		four := archsimd.BroadcastInt16x16(4)
		mul, one := archsimd.BroadcastInt16x16(0x202), archsimd.BroadcastInt16x16(0x100)
		zero, top := archsimd.Int16x16{}, archsimd.BroadcastInt16x16(1<<depth-1)
		shift := archsimd.BroadcastUint16x16(1 << (21 - depth))
		for ; x+16 <= len(dst); x += 16 {
			v := load16(src[x:])
			k := v.MulHigh(shift).BitsToInt16().Sub(start).And(mask)
			d := tab.PermuteOrZeroGrouped(k.Mul(mul).Add(one).AsInt8x32()).AsInt16x16()
			d = d.Masked(k.Less(four))
			v.BitsToInt16().Add(d).Max(zero).Min(top).ToBits().StoreArray((*[16]uint16)(dst[x:]))
		}
		archsimd.ClearAVXUpperBits()
	}
	if x < len(dst) {
		saoBandsScalar(dst[x:], src[x:], offset, first, depth)
	}
}

func saoEdges(dst, src, a, b []uint16, offsets *[5]int16, maxv int32) {
	x := 0
	if hasAVX2 && maxv <= 4095 && len(dst) >= 16 {
		var table [16]int16
		for i, v := range offsets {
			table[i], table[8+i] = v, v
		}
		tab := archsimd.LoadInt16x16Array(&table).AsInt8x32()
		two := archsimd.BroadcastInt16x16(2)
		mul, one := archsimd.BroadcastInt16x16(0x202), archsimd.BroadcastInt16x16(0x100)
		zero, top := archsimd.Int16x16{}, archsimd.BroadcastInt16x16(int16(maxv))
		for ; x+16 <= len(dst); x += 16 {
			v := load16(src[x:]).BitsToInt16()
			p, q := load16(a[x:]).BitsToInt16(), load16(b[x:]).BitsToInt16()
			// A true comparison is minus one.
			k := two.Add(p.Greater(v).ToInt16x16()).Sub(v.Greater(p).ToInt16x16())
			k = k.Add(q.Greater(v).ToInt16x16()).Sub(v.Greater(q).ToInt16x16())
			d := tab.PermuteOrZeroGrouped(k.Mul(mul).Add(one).AsInt8x32()).AsInt16x16()
			v.Add(d).Max(zero).Min(top).ToBits().StoreArray((*[16]uint16)(dst[x:]))
		}
		archsimd.ClearAVXUpperBits()
	}
	if x < len(dst) {
		saoEdgesScalar(dst[x:], src[x:], a[x:], b[x:], offsets, maxv)
	}
}

func saoTally(t *[5]tally, src, pix, a, b []uint16) {
	n := len(src) &^ 15
	if !hasAVX2 || n == 0 {
		saoTallyScalar(t, src, pix, a, b)
		return
	}
	ones := archsimd.BroadcastInt16x16(1)
	var count, sum [4]archsimd.Int32x8
	for i := 0; i < n; i += 16 {
		v := load16(pix[i:]).BitsToInt16()
		p, q := load16(a[i:]).BitsToInt16(), load16(b[i:]).BitsToInt16()
		k := p.Greater(v).ToInt16x16().Sub(v.Greater(p).ToInt16x16())
		k = k.Add(q.Greater(v).ToInt16x16()).Sub(v.Greater(q).ToInt16x16())
		d := load16(src[i:]).BitsToInt16().Sub(v)
		for c, shape := range [4]int16{-2, -1, 1, 2} {
			m := k.Equal(archsimd.BroadcastInt16x16(shape)).ToInt16x16()
			count[c] = count[c].Sub(m.DotProductPairs(ones))
			sum[c] = sum[c].Add(d.And(m).DotProductPairs(ones))
		}
	}
	for c := range count {
		var x, y [8]int32
		count[c].StoreArray(&x)
		sum[c].StoreArray(&y)
		k := &t[c+c>>1]
		for i := range x {
			k.n += x[i]
			k.sum += y[i]
		}
	}
	archsimd.ClearAVXUpperBits()
	saoTallyScalar(t, src[n:], pix[n:], a[n:], b[n:])
}
