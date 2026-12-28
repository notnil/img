//go:build goexperiment.simd && amd64 && !nosimd

package av1

import "simd/archsimd"

// edgeLanes filters the samples across an edge for sixteen lines at once.
// v[6] and v[7] are the samples next to the edge.
func edgeLanes(v *[14]i16, taps int, l *limits) {
	wide := func(x int32) i16 { return archsimd.BroadcastInt16x16(int16(x)) }
	p1, p0, q0, q1 := v[5], v[6], v[7], v[8]
	near := p1.Sub(p0).Abs().Max(q1.Sub(q0).Abs())
	i := wide(l.i)
	step := p0.Sub(q0).Abs()
	stop := near.Greater(i).ToInt16x16().Or(
		step.Add(step).Add(p1.Sub(q1).Abs().ToBits().ShiftAllRight(1).AsInt16x16()).Greater(wide(l.e)).ToInt16x16())
	hev := near.Greater(wide(l.h))
	flat, flat2 := archsimd.Int16x16{}, archsimd.Int16x16{}
	var p2, q2, p3, q3 i16
	if taps > 4 {
		p2, q2 = v[4], v[9]
		far := p2.Sub(p1).Abs().Max(q2.Sub(q1).Abs())
		spread := near.Max(p2.Sub(p0).Abs()).Max(q2.Sub(q0).Abs())
		if taps > 6 {
			p3, q3 = v[3], v[10]
			far = far.Max(p3.Sub(p2).Abs()).Max(q3.Sub(q2).Abs())
			spread = spread.Max(p3.Sub(p0).Abs()).Max(q3.Sub(q0).Abs())
		}
		stop = stop.Or(far.Greater(i).ToInt16x16())
		flat = wide(l.flat + 1).Greater(spread).ToInt16x16()
	}
	if stop.Equal(archsimd.BroadcastInt16x16(-1)).ToInt16x16().Not().IsZero() {
		return
	}

	// The narrow filter.
	half := (l.maxv + 1) >> 1
	lo, hi := wide(-half), wide(half-1)
	f := p1.Sub(q1).Max(lo).Min(hi).Masked(hev)
	d := q0.Sub(p0)
	f = d.Add(d).Add(d).Add(f).Max(lo).Min(hi)
	f1 := f.Add(wide(4)).Min(hi).ShiftAllRight(3)
	f2 := f.Add(wide(3)).Min(hi).ShiftAllRight(3)
	zero, top := archsimd.Int16x16{}, wide(l.maxv)
	n0, m0 := p0.Add(f2).Max(zero).Min(top), q0.Sub(f1).Max(zero).Min(top)
	f = f1.Add(wide(1)).ShiftAllRight(1)
	f = f.Sub(f.Masked(hev))
	n1, m1 := p1.Add(f).Max(zero).Min(top), q1.Sub(f).Max(zero).Min(top)

	flat = flat.AndNot(stop)
	if taps == 4 || flat.IsZero() {
		v[5], v[6] = blend(stop, p1, n1), blend(stop, p0, n0)
		v[7], v[8] = blend(stop, q0, m0), blend(stop, q1, m1)
		return
	}
	n1, n0 = blend(stop, p1, n1), blend(stop, p0, n0)
	m0, m1 = blend(stop, q0, m0), blend(stop, q1, m1)
	four := wide(4)
	if taps == 6 {
		s := p2.Add(p2).Add(p2).Add(p1).Add(p1).Add(p0).Add(p0).Add(q0).Add(four)
		v[5] = blend(flat, shr(s, 3), n1)
		s = s.Sub(p2).Sub(p2).Add(q0).Add(q1)
		v[6] = blend(flat, shr(s, 3), n0)
		s = s.Sub(p2).Sub(p1).Add(q1).Add(q2)
		v[7] = blend(flat, shr(s, 3), m0)
		s = s.Sub(p1).Sub(p0).Add(q2).Add(q2)
		v[8] = blend(flat, shr(s, 3), m1)
		return
	}
	n2, m2 := p2, q2
	{
		s := p3.Add(p3).Add(p3).Add(p2).Add(p2).Add(p1).Add(p0).Add(q0).Add(four)
		n2 = blend(flat, shr(s, 3), n2)
		s = s.Sub(p3).Sub(p2).Add(p1).Add(q1)
		n1 = blend(flat, shr(s, 3), n1)
		s = s.Sub(p3).Sub(p1).Add(p0).Add(q2)
		n0 = blend(flat, shr(s, 3), n0)
		s = s.Sub(p3).Sub(p0).Add(q0).Add(q3)
		m0 = blend(flat, shr(s, 3), m0)
		s = s.Sub(p2).Sub(q0).Add(q1).Add(q3)
		m1 = blend(flat, shr(s, 3), m1)
		s = s.Sub(p1).Sub(q1).Add(q2).Add(q3)
		m2 = blend(flat, shr(s, 3), m2)
	}
	if taps == 14 {
		p4, p5, p6, q4, q5, q6 := v[2], v[1], v[0], v[11], v[12], v[13]
		spread := p4.Sub(p0).Abs().Max(p5.Sub(p0).Abs()).Max(p6.Sub(p0).Abs())
		spread = spread.Max(q4.Sub(q0).Abs()).Max(q5.Sub(q0).Abs()).Max(q6.Sub(q0).Abs())
		flat2 = wide(l.flat + 1).Greater(spread).ToInt16x16().And(flat)
		if !flat2.IsZero() {
			// Sums reach 16 times the largest sample, so they are unsigned.
			s := p6.ShiftAllLeft(3).Sub(p6).Add(p5).Add(p5).Add(p4).Add(p4).
				Add(p3).Add(p2).Add(p1).Add(p0).Add(q0).Add(wide(8))
			v[1] = blend(flat2, shr(s, 4), p5)
			s = s.Sub(p6).Sub(p6).Add(p3).Add(q1)
			v[2] = blend(flat2, shr(s, 4), p4)
			s = s.Sub(p6).Sub(p5).Add(p2).Add(q2)
			v[3] = blend(flat2, shr(s, 4), p3)
			s = s.Sub(p6).Sub(p4).Add(p1).Add(q3)
			n2 = blend(flat2, shr(s, 4), n2)
			s = s.Sub(p6).Sub(p3).Add(p0).Add(q4)
			n1 = blend(flat2, shr(s, 4), n1)
			s = s.Sub(p6).Sub(p2).Add(q0).Add(q5)
			n0 = blend(flat2, shr(s, 4), n0)
			s = s.Sub(p6).Sub(p1).Add(q1).Add(q6)
			m0 = blend(flat2, shr(s, 4), m0)
			s = s.Sub(p5).Sub(p0).Add(q2).Add(q6)
			m1 = blend(flat2, shr(s, 4), m1)
			s = s.Sub(p4).Sub(q0).Add(q3).Add(q6)
			m2 = blend(flat2, shr(s, 4), m2)
			s = s.Sub(p3).Sub(q1).Add(q4).Add(q6)
			v[10] = blend(flat2, shr(s, 4), q3)
			s = s.Sub(p2).Sub(q2).Add(q5).Add(q6)
			v[11] = blend(flat2, shr(s, 4), q4)
			s = s.Sub(p1).Sub(q3).Add(q6).Add(q6)
			v[12] = blend(flat2, shr(s, 4), q5)
		}
	}
	v[4], v[5], v[6] = n2, n1, n0
	v[7], v[8], v[9] = m0, m1, m2
}

// blend picks a where m is all ones and b where it is zero.
func blend(m, a, b i16) i16 { return a.IfElse(m.Equal(archsimd.BroadcastInt16x16(-1)), b) }

func shr(v i16, n uint64) i16 { return v.ToBits().ShiftAllRight(n).AsInt16x16() }

func filterRows(pix []uint16, o, st, n, taps int, l *limits) {
	if !hasAVX2 {
		filterRowsScalar(pix, o, st, n, taps, l)
		return
	}
	reach := reachOf(taps)
	var v [14]i16
	for n >= 8 {
		w := 8
		if n >= 16 {
			w = 16
			for i := -reach; i < reach; i++ {
				v[7+i] = load16(pix[o+i*st:])
			}
		} else {
			for i := -reach; i < reach; i++ {
				v[7+i] = archsimd.LoadUint16x8Array((*[8]uint16)(pix[o+i*st:])).ExtendToUint32().AsInt16x16()
			}
			for i := -reach; i < reach; i++ {
				// Pack so that the unused lanes repeat the used ones.
				x := v[7+i].AsInt32x8()
				v[7+i] = x.SaturateToUint16ConcatGrouped(x).AsUint32x8().
					Permute(archsimd.LoadUint32x8Array(&joinLanes)).AsInt16x16()
			}
		}
		edgeLanes(&v, taps, l)
		keep := max(reach-1, 2)
		for i := -keep; i < keep; i++ {
			storeN(pix[o+i*st:], v[7+i], w)
		}
		o += w
		n -= w
	}
	archsimd.ClearAVXUpperBits()
	if n > 0 {
		filterRowsScalar(pix, o, st, n, taps, l)
	}
}

func reachOf(taps int) int {
	switch taps {
	case 4:
		return 2
	case 6:
		return 3
	case 8:
		return 4
	}
	return 7
}

// filterCols filters n lines, of 4 to 16, across a vertical edge.
func filterCols(pix []uint16, o, st, n, taps int, l *limits) {
	if !hasAVX2 || n < 8 {
		filterColsScalar(pix, o, st, n, taps, l)
		return
	}
	var v [14]i16
	t := (*[8]i16)(v[3:])
	reach := reachOf(taps)
	for n >= 8 {
		m := 8
		if n >= 16 {
			m = 16
		}
		if reach <= 4 {
			// Rows of eight samples, lines i and i+8 together.
			for i := range 8 {
				// If there are only eight lines they are loaded twice. A choice
				// between vectors of 128 bits would have the compiler move them
				// in a way that stalls.
				a := (*[8]uint16)(pix[o+i*st-4:])
				b := (*[8]uint16)(pix[o+(i+m-8)*st-4:])
				t[i] = i16{}.SetLo(archsimd.LoadUint16x8Array(a).BitsToInt16()).SetHi(archsimd.LoadUint16x8Array(b).BitsToInt16())
			}
			flipLanes8(t)
			edgeLanes(&v, taps, l)
			flipLanes8(t)
			for i := range 8 {
				t[i].GetLo().ToBits().StoreArray((*[8]uint16)(pix[o+i*st-4:]))
				if m == 16 {
					t[i].GetHi().ToBits().StoreArray((*[8]uint16)(pix[o+(i+8)*st-4:]))
				}
			}
		} else {
			var a, b [8]i16
			for i := range 8 {
				a[i] = load16(pix[o+i*st-8:])
				b[i] = a[i]
				if m == 16 {
					b[i] = load16(pix[o+(i+8)*st-8:])
				}
			}
			flipLanes8(&a)
			flipLanes8(&b)
			for i := range 7 {
				v[i] = a[i+1].ConcatPermute128Scalars(0, 2, b[i+1])
				v[i+7] = a[i].ConcatPermute128Scalars(1, 3, b[i])
			}
			p7, q7 := a[0].ConcatPermute128Scalars(0, 2, b[0]), a[7].ConcatPermute128Scalars(1, 3, b[7])
			edgeLanes(&v, taps, l)
			a[0], b[0] = p7.ConcatPermute128Scalars(0, 2, v[7]), p7.ConcatPermute128Scalars(1, 3, v[7])
			a[7], b[7] = v[6].ConcatPermute128Scalars(0, 2, q7), v[6].ConcatPermute128Scalars(1, 3, q7)
			for i := 1; i < 7; i++ {
				a[i] = v[i-1].ConcatPermute128Scalars(0, 2, v[i+7])
				b[i] = v[i-1].ConcatPermute128Scalars(1, 3, v[i+7])
			}
			flipLanes8(&a)
			flipLanes8(&b)
			for i := range 8 {
				store16(pix[o+i*st-8:], a[i])
				if m == 16 {
					store16(pix[o+(i+8)*st-8:], b[i])
				}
			}
		}
		o += m * st
		n -= m
	}
	archsimd.ClearAVXUpperBits()
	if n > 0 {
		filterColsScalar(pix, o, st, n, taps, l)
	}
}

// flipLanes8 transposes the 8x8 samples in each half of eight vectors.
func flipLanes8(v *[8]i16) {
	a0, a1 := v[0].InterleaveLoGrouped(v[1]).AsInt32x8(), v[0].InterleaveHiGrouped(v[1]).AsInt32x8()
	a2, a3 := v[2].InterleaveLoGrouped(v[3]).AsInt32x8(), v[2].InterleaveHiGrouped(v[3]).AsInt32x8()
	a4, a5 := v[4].InterleaveLoGrouped(v[5]).AsInt32x8(), v[4].InterleaveHiGrouped(v[5]).AsInt32x8()
	a6, a7 := v[6].InterleaveLoGrouped(v[7]).AsInt32x8(), v[6].InterleaveHiGrouped(v[7]).AsInt32x8()
	b0, b1 := a0.InterleaveLoGrouped(a2).AsInt64x4(), a0.InterleaveHiGrouped(a2).AsInt64x4()
	b2, b3 := a1.InterleaveLoGrouped(a3).AsInt64x4(), a1.InterleaveHiGrouped(a3).AsInt64x4()
	b4, b5 := a4.InterleaveLoGrouped(a6).AsInt64x4(), a4.InterleaveHiGrouped(a6).AsInt64x4()
	b6, b7 := a5.InterleaveLoGrouped(a7).AsInt64x4(), a5.InterleaveHiGrouped(a7).AsInt64x4()
	v[0], v[1] = b0.InterleaveLoGrouped(b4).AsInt16x16(), b0.InterleaveHiGrouped(b4).AsInt16x16()
	v[2], v[3] = b1.InterleaveLoGrouped(b5).AsInt16x16(), b1.InterleaveHiGrouped(b5).AsInt16x16()
	v[4], v[5] = b2.InterleaveLoGrouped(b6).AsInt16x16(), b2.InterleaveHiGrouped(b6).AsInt16x16()
	v[6], v[7] = b3.InterleaveLoGrouped(b7).AsInt16x16(), b3.InterleaveHiGrouped(b7).AsInt16x16()
}

func cdefFilter(dst []uint16, st int, tmp *cdefBlock, w, h int, c *cdefParams) {
	if !hasAVX2 {
		cdefFilterScalar(dst, st, tmp, w, h, c)
		return
	}
	large := archsimd.BroadcastInt16x16(cdefLarge)
	pri, sec := archsimd.BroadcastInt16x16(int16(c.pri)).ToBits(), archsimd.BroadcastInt16x16(int16(c.sec)).ToBits()
	ps, ss := archsimd.BroadcastUint16x16(1<<(15-c.priShift&15)), archsimd.BroadcastUint16x16(1<<(15-c.secShift&15))
	zero, eight := i16{}, archsimd.BroadcastInt16x16(8)
	for y := 0; y < h; y += 2 {
		o := cdefOrigin + y*cdefStride
		at := func(o int) i16 {
			return i16{}.SetLo(archsimd.LoadUint16x8Array((*[8]uint16)(tmp[o:])).BitsToInt16()).
				SetHi(archsimd.LoadUint16x8Array((*[8]uint16)(tmp[o+cdefStride:])).BitsToInt16())
		}
		px := at(o)
		sum, lo, hi := zero, px, px
		for k := range 2 {
			if c.pri != 0 {
				off := cdefOffsets[c.dir+2][k]
				a, b := at(o+off), at(o-off)
				t := constrain(a, px, pri, ps).Add(constrain(b, px, pri, ps))
				sum = sum.Add(t.Mul(archsimd.BroadcastInt16x16(int16(c.priTap[k]))))
				lo = lo.Min(a).Min(b)
				hi = hi.Max(a.IfElse(a.Less(large), px)).Max(b.IfElse(b.Less(large), px))
			}
			if c.sec != 0 {
				o0, o1 := cdefOffsets[c.dir+4][k], cdefOffsets[c.dir][k]
				a, b, d, e := at(o+o0), at(o-o0), at(o+o1), at(o-o1)
				t := constrain(a, px, sec, ss).Add(constrain(b, px, sec, ss)).
					Add(constrain(d, px, sec, ss)).Add(constrain(e, px, sec, ss))
				if k == 0 {
					t = t.Add(t)
				}
				sum = sum.Add(t)
				lo = lo.Min(a).Min(b).Min(d).Min(e)
				hi = hi.Max(a.IfElse(a.Less(large), px)).Max(b.IfElse(b.Less(large), px)).
					Max(d.IfElse(d.Less(large), px)).Max(e.IfElse(e.Less(large), px))
			}
		}
		v := px.Add(sum.Add(eight).Add(sum.ShiftAllRight(15)).ShiftAllRight(4)).Max(lo).Min(hi).ToBits()
		r0, r1 := dst[y*st:], dst[(y+1)*st:]
		if w == 8 {
			v.GetLo().StoreArray((*[8]uint16)(r0))
			v.GetHi().StoreArray((*[8]uint16)(r1))
		} else {
			store4(r0, v.GetLo())
			store4(r1, v.GetHi())
		}
	}
	archsimd.ClearAVXUpperBits()
}

// constrain limits the difference between a neighbour and a sample. It shifts by
// n with a multiplication by 1<<(15-n), as shifts by a variable count are slow.
func constrain(v, px i16, strength, shift archsimd.Uint16x16) i16 {
	d := v.Sub(px)
	a := d.Abs().ToBits()
	a = a.Min(strength.SubSaturated(a.Add(a).MulHigh(shift)))
	return a.AsInt16x16().MulSign(d)
}

func cdefDirection(img []uint16, st int, depth uint) (int, uint32) {
	return cdefDirectionScalar(img, st, depth)
}

func wienerH(dst, src []uint16, f *[4]int32, round, limit int32, shift uint8) {
	x := 0
	if hasAVX2 {
		k0, k1 := pair(f[0], f[1]), pair(f[2], f[3])
		rnd, top := archsimd.BroadcastInt32x8(round), archsimd.BroadcastInt16x16(int16(limit))
		sh := archsimd.BroadcastUint32x8(uint32(shift))
		for ; x+16 <= len(dst) && x+22 <= len(src); x += 16 {
			s06 := load16(src[x:]).Add(load16(src[x+6:]))
			s15 := load16(src[x+1:]).Add(load16(src[x+5:]))
			s24 := load16(src[x+2:]).Add(load16(src[x+4:]))
			s3 := load16(src[x+3:])
			a0, a1 := weigh(s06, s15, k0)
			b0, b1 := weigh(s24, s3, k1)
			a0, a1 = a0.Add(b0).Add(rnd).ShiftRight(sh), a1.Add(b1).Add(rnd).ShiftRight(sh)
			store16(dst[x:], a0.SaturateToUint16ConcatGrouped(a1).Min(top.ToBits()).AsInt16x16())
		}
		archsimd.ClearAVXUpperBits()
	}
	if x < len(dst) {
		wienerHScalar(dst[x:], src[x:], f, round, limit, shift)
	}
}

func wienerV(dst, mid []uint16, f *[4]int32, round, limit int32, shift uint8) {
	x := 0
	if hasAVX2 {
		k0, k1, k2, k3 := pair(f[0], f[1]), pair(f[2], f[3]), pair(f[2], f[1]), pair(f[0], 0)
		rnd, top := archsimd.BroadcastInt32x8(round), archsimd.BroadcastInt16x16(int16(limit))
		sh := archsimd.BroadcastUint32x8(uint32(shift))
		m := mid[:6*lrStride+len(dst)]
		for ; x+16 <= len(dst); x += 16 {
			at := func(i int) i16 { return load16(m[i*lrStride+x:]) }
			a0, a1 := weigh(at(0), at(1), k0)
			b0, b1 := weigh(at(2), at(3), k1)
			a0, a1 = a0.Add(b0), a1.Add(b1)
			b0, b1 = weigh(at(4), at(5), k2)
			a0, a1 = a0.Add(b0), a1.Add(b1)
			b0, b1 = weigh(at(6), i16{}, k3)
			a0, a1 = a0.Add(b0).Add(rnd).ShiftRight(sh), a1.Add(b1).Add(rnd).ShiftRight(sh)
			store16(dst[x:], a0.SaturateToUint16ConcatGrouped(a1).Min(top.ToBits()).AsInt16x16())
		}
		archsimd.ClearAVXUpperBits()
	}
	if x < len(dst) {
		wienerVScalar(dst[x:], mid[x:], f, round, limit, shift)
	}
}

func sgrStats(a, b []int32, src []uint16, st, r int, scale uint32, depth uint8, sum *[2][lrStride]int32) {
	n := 2*r + 1
	m := len(a) + 2*r
	if !hasAVX2 || m+8 > lrStride || (n-1)*st+m+8 > len(src) || len(a)+8 > cap(a) || len(a)+8 > cap(b) {
		sgrStatsScalar(a, b, src, st, r, scale, depth, sum)
		return
	}
	for x := 0; x < m; x += 8 {
		s, q := i32{}, i32{}
		for y := range n {
			v := load8(src[y*st+x:])
			s = s.Add(v)
			q = q.Add(v.AsInt16x16().DotProductPairs(v.AsInt16x16()))
		}
		s.StoreArray((*[8]int32)(sum[0][x:]))
		q.StoreArray((*[8]int32)(sum[1][x:]))
	}
	area, inv := archsimd.BroadcastInt32x8(9), archsimd.BroadcastInt32x8(455)
	if r == 2 {
		area, inv = archsimd.BroadcastInt32x8(25), archsimd.BroadcastInt32x8(164)
	}
	d1, d2 := archsimd.BroadcastUint32x8(uint32(depth)), archsimd.BroadcastUint32x8(uint32(2*depth))
	r1, r2 := archsimd.BroadcastInt32x8(1<<depth>>1), archsimd.BroadcastInt32x8(1<<(2*depth)>>1)
	k := archsimd.BroadcastInt32x8(int32(scale))
	z0, z1 := archsimd.BroadcastUint32x8(1<<19), archsimd.BroadcastUint32x8(255)
	n0, n1 := archsimd.BroadcastFloat32x8(256), archsimd.BroadcastInt32x8(1)
	end := archsimd.BroadcastInt32x8(1 << 11)
	a, b = a[:cap(a)], b[:cap(b)]
	w := m - 2*r
	for x := 0; x < w; x += 8 {
		s, q := sum[0][x:], sum[1][x:]
		t := archsimd.LoadInt32x8Array((*[8]int32)(s))
		tq := archsimd.LoadInt32x8Array((*[8]int32)(q))
		for i := 1; i < n; i++ {
			t = t.Add(archsimd.LoadInt32x8Array((*[8]int32)(s[i:])))
			tq = tq.Add(archsimd.LoadInt32x8Array((*[8]int32)(q[i:])))
		}
		v, u := tq, t
		if depth > 0 {
			v, u = tq.Add(r2).ShiftRight(d2), t.Add(r1).ShiftRight(d1)
		}
		p := v.Mul(area).Sub(u.AsInt16x16().DotProductPairs(u.AsInt16x16())).Max(i32{})
		z := p.Mul(k).ToBits().Add(z0).ShiftAllRight(20).Min(z1).AsInt32x8()
		// The table of reciprocals. Its ends are 255 and 0.
		c := n0.Div(z.Add(n1).ConvertToFloat32()).Add(archsimd.BroadcastFloat32x8(0.5)).ConvertToInt32()
		c = c.Min(z1.AsInt32x8()).Masked(z.Less(z1.AsInt32x8()))
		c.Mul(t).Mul(inv).Add(end).ToBits().ShiftAllRight(12).AsInt32x8().StoreArray((*[8]int32)(a[x:]))
		c.StoreArray((*[8]int32)(b[x:]))
	}
	archsimd.ClearAVXUpperBits()
}

func loadI(p []int32) i32 { return archsimd.LoadInt32x8Array((*[8]int32)(p)) }

func sgrEven(t []int32, src []uint16, a0, a1, b0, b1 []int32) {
	x := 0
	if hasAVX2 {
		rnd := archsimd.BroadcastInt32x8(1 << 8)
		mix := func(p, q []int32) i32 {
			m := loadI(p[x+1:]).Add(loadI(q[x+1:]))
			s := loadI(p[x:]).Add(loadI(p[x+2:])).Add(loadI(q[x:])).Add(loadI(q[x+2:])).Add(m)
			return s.ShiftAllLeft(2).Add(s).Add(m)
		}
		for ; x+8 <= len(t) && x+8 <= len(src); x += 8 {
			v := mix(b0, b1).AsInt16x16().DotProductPairs(load8(src[x:]).AsInt16x16())
			mix(a0, a1).Sub(v).Add(rnd).ShiftAllRight(9).StoreArray((*[8]int32)(t[x:]))
		}
		archsimd.ClearAVXUpperBits()
	}
	if x < len(t) {
		sgrEvenScalar(t[x:], src[x:], a0[x:], a1[x:], b0[x:], b1[x:])
	}
}

func sgrOdd(t []int32, src []uint16, a, b []int32) {
	x := 0
	if hasAVX2 {
		rnd := archsimd.BroadcastInt32x8(1 << 7)
		mix := func(p []int32) i32 {
			m := loadI(p[x+1:])
			s := loadI(p[x:]).Add(loadI(p[x+2:])).Add(m)
			return s.ShiftAllLeft(2).Add(s).Add(m)
		}
		for ; x+8 <= len(t) && x+8 <= len(src); x += 8 {
			v := mix(b).AsInt16x16().DotProductPairs(load8(src[x:]).AsInt16x16())
			mix(a).Sub(v).Add(rnd).ShiftAllRight(8).StoreArray((*[8]int32)(t[x:]))
		}
		archsimd.ClearAVXUpperBits()
	}
	if x < len(t) {
		sgrOddScalar(t[x:], src[x:], a[x:], b[x:])
	}
}

func sgrFull(t []int32, src []uint16, a0, a1, a2, b0, b1, b2 []int32) {
	x := 0
	if hasAVX2 {
		rnd := archsimd.BroadcastInt32x8(1 << 8)
		mix := func(p, q, r []int32) i32 {
			m := loadI(q[x:]).Add(loadI(q[x+1:])).Add(loadI(q[x+2:])).Add(loadI(p[x+1:])).Add(loadI(r[x+1:]))
			c := loadI(p[x:]).Add(loadI(p[x+2:])).Add(loadI(r[x:])).Add(loadI(r[x+2:]))
			return m.Add(c).ShiftAllLeft(2).Sub(c)
		}
		for ; x+8 <= len(t) && x+8 <= len(src); x += 8 {
			v := mix(b0, b1, b2).AsInt16x16().DotProductPairs(load8(src[x:]).AsInt16x16())
			mix(a0, a1, a2).Sub(v).Add(rnd).ShiftAllRight(9).StoreArray((*[8]int32)(t[x:]))
		}
		archsimd.ClearAVXUpperBits()
	}
	if x < len(t) {
		sgrFullScalar(t[x:], src[x:], a0[x:], a1[x:], a2[x:], b0[x:], b1[x:], b2[x:])
	}
}

func sgrMix(dst, src []uint16, t0, t1 []int32, w0, w1, maxv int32) {
	x := 0
	if hasAVX2 {
		k0, k1 := archsimd.BroadcastInt32x8(w0), archsimd.BroadcastInt32x8(w1)
		rnd, top := archsimd.BroadcastInt32x8(1<<10), archsimd.BroadcastInt32x8(maxv)
		join := archsimd.LoadUint32x8Array(&joinLanes)
		at := func(x int) i32 {
			v := loadI(t0[x:]).Mul(k0).Add(loadI(t1[x:]).Mul(k1)).Add(rnd).ShiftAllRight(11)
			return v.Add(load8(src[x:])).Min(top)
		}
		for ; x+16 <= len(dst) && x+16 <= len(src); x += 16 {
			v := at(x).SaturateToUint16ConcatGrouped(at(x + 8)).AsUint32x8().Permute(join)
			store16(dst[x:], v.AsInt16x16())
		}
		archsimd.ClearAVXUpperBits()
	}
	if x < len(dst) {
		sgrMixScalar(dst[x:], src[x:], t0[x:], t1[x:], w0, w1, maxv)
	}
}
