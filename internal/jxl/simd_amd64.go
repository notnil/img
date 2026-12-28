//go:build goexperiment.simd && amd64 && !nosimd

package jxl

import "simd/archsimd"

var hasAVX2 = archsimd.X86.AVX2()

func ints8(p []int32, n int) *[8]int32 { return (*[8]int32)(p[n:]) }

func undoRCTRow(kind int, a, b, c []int32) {
	n := len(a) &^ 7
	if !hasAVX2 || n == 0 {
		undoRCTRowScalar(kind, a, b, c)
		return
	}
	b, c = b[:len(a)], c[:len(a)]
	if kind == 6 {
		for x := 0; x < n; x += 8 {
			pa, pb, pc := ints8(a, x), ints8(b, x), ints8(c, x)
			y, co, cg := archsimd.LoadInt32x8Array(pa), archsimd.LoadInt32x8Array(pb), archsimd.LoadInt32x8Array(pc)
			t := y.Sub(cg.ShiftAllRight(1))
			v := t.Sub(co.ShiftAllRight(1))
			v.Add(co).StoreArray(pa)
			cg.Add(t).StoreArray(pb)
			v.StoreArray(pc)
		}
	} else {
		for x := 0; x < n; x += 8 {
			pb, pc := ints8(b, x), ints8(c, x)
			u, v, w := archsimd.LoadInt32x8Array(ints8(a, x)), archsimd.LoadInt32x8Array(pb), archsimd.LoadInt32x8Array(pc)
			if kind&1 != 0 {
				w = w.Add(u)
			}
			switch kind >> 1 {
			case 1:
				v = v.Add(u)
			case 2:
				v = v.Add(u.Add(w).ShiftAllRight(1))
			}
			v.StoreArray(pb)
			w.StoreArray(pc)
		}
	}
	archsimd.ClearAVXUpperBits()
	undoRCTRowScalar(kind, a[n:], b[n:], c[n:])
}

// twelfth divides by 12, rounding to zero.
func twelfth(v, magic, high archsimd.Int32x8) archsimd.Int32x8 {
	even := v.MulWidenEven(magic).AsUint64x4().ShiftAllRight(32).AsInt32x8()
	odd := v.AsUint64x4().ShiftAllRight(32).AsInt32x8().MulWidenEven(magic).AsInt32x8().And(high)
	return even.Or(odd).ShiftAllRight(1).Sub(v.ShiftAllRight(31))
}

func joinRow(a, b, avg, res, up, next []int32) {
	n := len(a) &^ 7
	if !hasAVX2 || n == 0 {
		joinRowScalar(a, b, avg, res, up, next)
		return
	}
	size := len(a)
	b, avg, res, up, next = b[:size], avg[:size], res[:size], up[:size], next[:size]
	magic := archsimd.BroadcastInt32x8(0x2aaaaaab)
	high := archsimd.BroadcastInt64x4(-1 << 32).AsInt32x8()
	one, six := archsimd.BroadcastInt32x8(1), archsimd.BroadcastInt32x8(6)
	for x := 0; x < n; x += 8 {
		m := archsimd.LoadInt32x8Array(ints8(avg, x))
		u := archsimd.LoadInt32x8Array(ints8(up, x))
		e := archsimd.LoadInt32x8Array(ints8(next, x))
		p, q := u.Sub(m), m.Sub(e) // both of one sign, or there is no tendency
		// The rising case is the falling one with all signs changed.
		sign := p.Or(q).ShiftAllRight(31)
		p, q = p.Xor(sign).Sub(sign), q.Xor(sign).Sub(sign)
		// 4u-3e-m is 4(u-m) + 3(m-e).
		d := twelfth(p.ShiftAllLeft(2).Add(q).Add(q.ShiftAllLeft(1)).Add(six), magic, high)
		p2, q2 := p.Add(p), q.Add(q)
		d = p2.Add(one).IfElse(d.Sub(d.And(one)).Greater(p2), d)
		d = q2.IfElse(d.Add(d.And(one)).Greater(q2), d)
		d = d.Xor(sign).Sub(sign)
		// Mixed signs leave one of them negative.
		d = d.AndNot(p.Or(q).ShiftAllRight(31))
		d = d.Add(archsimd.LoadInt32x8Array(ints8(res, x)))
		half := d.Sub(d.ShiftAllRight(31)).ShiftAllRight(1)
		v := m.Add(half)
		v.StoreArray(ints8(a, x))
		v.Sub(d).StoreArray(ints8(b, x))
	}
	archsimd.ClearAVXUpperBits()
	joinRowScalar(a[n:], b[n:], avg[n:], res[n:], up[n:], next[n:])
}

func addScaled(d, s []float32, k float32) {
	n := len(d) &^ 7
	if !hasAVX2 || n == 0 {
		addScaledScalar(d, s, k)
		return
	}
	s = s[:len(d)]
	kk := archsimd.BroadcastFloat32x8(k)
	for i := 0; i < n; i += 8 {
		p := rows8(d, i)
		archsimd.LoadFloat32x8Array(p).Add(archsimd.LoadFloat32x8Array(rows8(s, i)).Mul(kk)).StoreArray(p)
	}
	archsimd.ClearAVXUpperBits()
	addScaledScalar(d[n:], s[n:], k)
}

// smoothRow writes up to 7 values past the end, into the padding.
func smoothRow(o, t, m, b []float32, w int, k0, k1, k2 float32) {
	if !hasAVX2 {
		smoothRowScalar(o, t, m, b, w, k0, k1, k2)
		return
	}
	n := (w + 7) &^ 7
	o, t, m, b = o[pad:][:n], t[pad-1:][:n+2], m[pad-1:][:n+2], b[pad-1:][:n+2]
	v0, v1, v2 := archsimd.BroadcastFloat32x8(k0), archsimd.BroadcastFloat32x8(k1), archsimd.BroadcastFloat32x8(k2)
	for x := 0; x < n; x += 8 {
		c := archsimd.LoadFloat32x8Array(rows8(m, x+1)).Mul(v0)
		e := archsimd.LoadFloat32x8Array(rows8(t, x+1)).Add(archsimd.LoadFloat32x8Array(rows8(m, x))).
			Add(archsimd.LoadFloat32x8Array(rows8(m, x+2))).Add(archsimd.LoadFloat32x8Array(rows8(b, x+1)))
		d := archsimd.LoadFloat32x8Array(rows8(t, x)).Add(archsimd.LoadFloat32x8Array(rows8(t, x+2))).
			Add(archsimd.LoadFloat32x8Array(rows8(b, x))).Add(archsimd.LoadFloat32x8Array(rows8(b, x+2)))
		c.Add(e.Mul(v1)).Add(d.Mul(v2)).StoreArray(rows8(o, x))
	}
	archsimd.ClearAVXUpperBits()
}

func diffRow(d []float32, a, b *[3][]float32, scales []float32, n int) {
	if !hasAVX2 || len(scales) != 3 {
		diffRowScalar(d, a, b, scales, n)
		return
	}
	a0, a1, a2, b0, b1, b2 := a[0][:n], a[1][:n], a[2][:n], b[0][:n], b[1][:n], b[2][:n]
	k0, k1, k2 := archsimd.BroadcastFloat32x8(scales[0]), archsimd.BroadcastFloat32x8(scales[1]), archsimd.BroadcastFloat32x8(scales[2])
	x := 0
	for ; x+8 <= n; x += 8 {
		v0 := archsimd.LoadFloat32x8Array(rows8(a0, x)).Sub(archsimd.LoadFloat32x8Array(rows8(b0, x))).Abs()
		v1 := archsimd.LoadFloat32x8Array(rows8(a1, x)).Sub(archsimd.LoadFloat32x8Array(rows8(b1, x))).Abs()
		v2 := archsimd.LoadFloat32x8Array(rows8(a2, x)).Sub(archsimd.LoadFloat32x8Array(rows8(b2, x))).Abs()
		v0.Mul(k0).Add(v1.Mul(k1)).Add(v2.Mul(k2)).StoreArray(rows8(d, x))
	}
	archsimd.ClearAVXUpperBits()
	if x < n {
		diffRowScalar(d[x:], &[3][]float32{a0[x:], a1[x:], a2[x:]}, &[3][]float32{b0[x:], b1[x:], b2[x:]}, scales, n-x)
	}
}

func (t *edgeRow) filter(out [][]float32, sigma []float32) {
	if !hasAVX2 || len(out) != 3 {
		t.filterScalar(out, sigma, 0)
		return
	}
	mul := archsimd.LoadFloat32x8Array(&t.mul)
	one := archsimd.BroadcastFloat32x8(1)
	zero := one.Sub(one)
	o0, o1, o2 := out[0][pad:], out[1][pad:], out[2][pad:]
	for i, v := range sigma {
		x := i * 8
		s0 := archsimd.LoadFloat32x8Array(rows8(t.self[0], x))
		s1 := archsimd.LoadFloat32x8Array(rows8(t.self[1], x))
		s2 := archsimd.LoadFloat32x8Array(rows8(t.self[2], x))
		if v >= minSigma {
			k := archsimd.BroadcastFloat32x8(v).Mul(mul)
			total := one
			for j := range t.n & 15 {
				near, diff := &t.near[j], t.diff[j]
				var d archsimd.Float32x8
				if t.cross {
					five := (*[10]float32)(diff[x:])
					d = archsimd.LoadFloat32x8Array((*lanes)(five[1:])).Add(archsimd.LoadFloat32x8Array((*lanes)(five[:]))).
						Add(archsimd.LoadFloat32x8Array(rows8(t.above[j], x))).Add(archsimd.LoadFloat32x8Array((*lanes)(five[2:]))).
						Add(archsimd.LoadFloat32x8Array(rows8(t.below[j], x)))
				} else {
					d = archsimd.LoadFloat32x8Array(rows8(diff, x))
				}
				w := d.Mul(k).Add(one).Max(zero)
				total = total.Add(w)
				s0 = s0.Add(archsimd.LoadFloat32x8Array(rows8(near[0], x)).Mul(w))
				s1 = s1.Add(archsimd.LoadFloat32x8Array(rows8(near[1], x)).Mul(w))
				s2 = s2.Add(archsimd.LoadFloat32x8Array(rows8(near[2], x)).Mul(w))
			}
			s0, s1, s2 = s0.Div(total), s1.Div(total), s2.Div(total)
		}
		s0.StoreArray(rows8(o0, x))
		s1.StoreArray(rows8(o1, x))
		s2.StoreArray(rows8(o2, x))
	}
	archsimd.ClearAVXUpperBits()
}

var srgbLanes = func() (t [15]lanes) {
	v := append(append([]float32{0.0031308, 12.92}, srgbTop[:]...), srgbBottom[:]...)
	v = append(v, 0, 1, 255)
	for i := range t {
		for l := range t[i] {
			t[i][l] = v[i]
		}
	}
	return
}()

func srgbVec(v archsimd.Float32x8) archsimd.Float32x8 {
	t := &srgbLanes
	a := v.Abs()
	x := a.Sqrt()
	p := x.Mul(archsimd.LoadFloat32x8Array(&t[6])).Add(archsimd.LoadFloat32x8Array(&t[5]))
	p = p.Mul(x).Add(archsimd.LoadFloat32x8Array(&t[4]))
	p = p.Mul(x).Add(archsimd.LoadFloat32x8Array(&t[3]))
	p = p.Mul(x).Add(archsimd.LoadFloat32x8Array(&t[2]))
	q := x.Mul(archsimd.LoadFloat32x8Array(&t[11])).Add(archsimd.LoadFloat32x8Array(&t[10]))
	q = q.Mul(x).Add(archsimd.LoadFloat32x8Array(&t[9]))
	q = q.Mul(x).Add(archsimd.LoadFloat32x8Array(&t[8]))
	q = q.Mul(x).Add(archsimd.LoadFloat32x8Array(&t[7]))
	r := p.Div(q)
	sign := v.AsInt32x8().ShiftAllRight(31).ShiftAllLeft(31)
	r = r.AsInt32x8().Xor(sign).AsFloat32x8()
	return v.Mul(archsimd.LoadFloat32x8Array(&t[1])).IfElse(a.Less(archsimd.LoadFloat32x8Array(&t[0])), r)
}

func (c *converter) row(x, y, b []float32) {
	n := len(x) &^ 7
	if !hasAVX2 || n == 0 || c.ootf != 0 || c.transfer != TransferSRGB && c.transfer != TransferLinear {
		c.rowScalar(x, y, b)
		return
	}
	y, b = y[:len(x)], b[:len(x)]
	var bias, off [3]archsimd.Float32x8
	for i := range bias {
		bias[i], off[i] = archsimd.BroadcastFloat32x8(c.bias[i]), archsimd.BroadcastFloat32x8(c.offset[i])
	}
	var m [9]archsimd.Float32x8
	for i := range m {
		m[i] = archsimd.BroadcastFloat32x8(c.m[i])
	}
	gain := archsimd.BroadcastFloat32x8(c.gain)
	for i := 0; i < n; i += 8 {
		px, py, pb := rows8(x, i), rows8(y, i), rows8(b, i)
		vx, vy := archsimd.LoadFloat32x8Array(px), archsimd.LoadFloat32x8Array(py)
		l := vy.Add(vx).Sub(bias[0])
		k := vy.Sub(vx).Sub(bias[1])
		s := archsimd.LoadFloat32x8Array(pb).Sub(bias[2])
		l = l.Mul(l).Mul(l).Mul(gain).Add(off[0])
		k = k.Mul(k).Mul(k).Mul(gain).Add(off[1])
		s = s.Mul(s).Mul(s).Mul(gain).Add(off[2])
		r := l.Mul(m[0]).Add(k.Mul(m[1])).Add(s.Mul(m[2]))
		g := l.Mul(m[3]).Add(k.Mul(m[4])).Add(s.Mul(m[5]))
		u := l.Mul(m[6]).Add(k.Mul(m[7])).Add(s.Mul(m[8]))
		if c.transfer == TransferSRGB {
			r, g, u = srgbVec(r), srgbVec(g), srgbVec(u)
		}
		r.StoreArray(px)
		g.StoreArray(py)
		u.StoreArray(pb)
	}
	archsimd.ClearAVXUpperBits()
	c.rowScalar(x[n:], y[n:], b[n:])
}

func packRow(p []uint8, r, g, b []float32) {
	n := len(r) &^ 7
	if !hasAVX2 || n == 0 {
		packRowScalar(p, r, g, b)
		return
	}
	g, b = g[:len(r)], b[:len(r)]
	one := archsimd.BroadcastFloat32x8(1)
	zero := one.Sub(one)
	top, half := archsimd.BroadcastFloat32x8(255), archsimd.BroadcastFloat32x8(0.5)
	alpha := archsimd.BroadcastInt32x8(-1 << 24)
	for x := 0; x < n; x += 8 {
		// Max gives its second operand for NaN.
		u := archsimd.LoadFloat32x8Array(rows8(r, x)).Max(zero).Min(one).Mul(top).Add(half).ConvertToInt32()
		v := archsimd.LoadFloat32x8Array(rows8(g, x)).Max(zero).Min(one).Mul(top).Add(half).ConvertToInt32()
		w := archsimd.LoadFloat32x8Array(rows8(b, x)).Max(zero).Min(one).Mul(top).Add(half).ConvertToInt32()
		u.Or(v.ShiftAllLeft(8)).Or(w.ShiftAllLeft(16)).Or(alpha).AsUint8x32().StoreArray((*[32]uint8)(p[4*x:]))
	}
	archsimd.ClearAVXUpperBits()
	packRowScalar(p[4*n:], r[n:], g[n:], b[n:])
}

func packInts(p []uint8, r, g, b []int32) {
	n := len(r) &^ 7
	if !hasAVX2 || n == 0 {
		packIntsScalar(p, r, g, b)
		return
	}
	g, b = g[:len(r)], b[:len(r)]
	top := archsimd.BroadcastInt32x8(255)
	zero := top.Sub(top)
	alpha := archsimd.BroadcastInt32x8(-1 << 24)
	for x := 0; x < n; x += 8 {
		u := archsimd.LoadInt32x8Array(ints8(r, x)).Max(zero).Min(top)
		v := archsimd.LoadInt32x8Array(ints8(g, x)).Max(zero).Min(top)
		w := archsimd.LoadInt32x8Array(ints8(b, x)).Max(zero).Min(top)
		u.Or(v.ShiftAllLeft(8)).Or(w.ShiftAllLeft(16)).Or(alpha).AsUint8x32().StoreArray((*[32]uint8)(p[4*x:]))
	}
	archsimd.ClearAVXUpperBits()
	packIntsScalar(p[4*n:], r[n:], g[n:], b[n:])
}

func spread(v float32) archsimd.Float32x8 { return archsimd.BroadcastFloat32x8(v) }

func cubeRootVec(x, third archsimd.Float32x8, magic archsimd.Int32x8) archsimd.Float32x8 {
	y := x.AsInt32x8().ConvertToFloat32().Mul(third).ConvertToInt32().Add(magic).AsFloat32x8()
	twice := x.Add(x)
	c := y.Mul(y).Mul(y)
	y = y.Mul(c.Add(twice)).Div(c.Add(c).Add(x))
	c = y.Mul(y).Mul(y)
	return y.Mul(c.Add(twice)).Div(c.Add(c).Add(x))
}

func toXYB(r, g, b []float32) {
	n := len(r) &^ 7
	if !hasAVX2 || n == 0 {
		toXYBScalar(r, g, b)
		return
	}
	g, b = g[:len(r)], b[:len(r)]
	var m [9]archsimd.Float32x8
	for i := range m {
		m[i] = spread(absorbance[i])
	}
	bias, root, half, third := spread(opsinBias), spread(biasRoot), spread(0.5), spread(1.0/3)
	magic := archsimd.BroadcastInt32x8(0x2a514067)
	for i := 0; i < n; i += 8 {
		pr, pg, pb := rows8(r, i), rows8(g, i), rows8(b, i)
		v, u, w := archsimd.LoadFloat32x8Array(pr), archsimd.LoadFloat32x8Array(pg), archsimd.LoadFloat32x8Array(pb)
		l := cubeRootVec(v.Mul(m[0]).Add(u.Mul(m[1])).Add(w.Mul(m[2])).Add(bias), third, magic).Sub(root)
		k := cubeRootVec(v.Mul(m[3]).Add(u.Mul(m[4])).Add(w.Mul(m[5])).Add(bias), third, magic).Sub(root)
		s := cubeRootVec(v.Mul(m[6]).Add(u.Mul(m[7])).Add(w.Mul(m[8])).Add(bias), third, magic).Sub(root)
		l.Sub(k).Mul(half).StoreArray(pr)
		l.Add(k).Mul(half).StoreArray(pg)
		s.StoreArray(pb)
	}
	archsimd.ClearAVXUpperBits()
	toXYBScalar(r[n:], g[n:], b[n:])
}

func rateCoefs(co, ys, inv []float32, k, scale, weight float32) float32 {
	if !hasAVX2 {
		return rateCoefsScalar(co, ys, inv, k, scale, weight)
	}
	ys, inv = ys[:len(co)], inv[:len(co)]
	kk, sc, dead := spread(k), spread(scale), spread(deadZone)
	fixed, root := spread(bitsNonzero), spread(bitsRoot)
	var cost, dist, zero archsimd.Float32x8
	for i := 0; i+8 <= len(co); i += 8 {
		w := archsimd.LoadFloat32x8Array(rows8(inv, i))
		v := archsimd.LoadFloat32x8Array(rows8(co, i)).Sub(archsimd.LoadFloat32x8Array(rows8(ys, i)).Mul(kk))
		a := v.Mul(w).Mul(sc).Abs()
		q := a.Add(dead).ConvertToInt32().ConvertToFloat32()
		d := a.Sub(q).Div(w)
		dist = dist.Add(d.Mul(d))
		cost = cost.Add(fixed.Add(q.Sqrt().Mul(root)).Masked(q.Greater(zero)))
	}
	var c, d lanes
	cost.StoreArray(&c)
	dist.StoreArray(&d)
	archsimd.ClearAVXUpperBits()
	var sc0, sd float32
	for i := range c {
		sc0 += c[i]
		sd += d[i]
	}
	return sc0 + float32(sd*weight)
}

func quantize(out []int16, co, ys, inv []float32, k, scale float32, bias *[2]float32) bool {
	if !hasAVX2 {
		return quantizeScalar(out, co, ys, inv, k, scale, bias)
	}
	out, ys, inv = out[:len(co)], ys[:len(co)], inv[:len(co)]
	kk, sc, dead, one := spread(k), spread(scale), spread(deadZone), spread(1)
	near, far := spread(bias[0]), spread(bias[1])
	top := archsimd.BroadcastInt32x8(-1 << 31)
	var zero archsimd.Float32x8
	var any archsimd.Int32x8
	for i := 0; i+16 <= len(co); i += 16 {
		var qs [2]archsimd.Int32x8
		for j := range qs {
			p := rows8(co, i+8*j)
			w := archsimd.LoadFloat32x8Array(rows8(inv, i+8*j))
			y := archsimd.LoadFloat32x8Array(rows8(ys, i+8*j)).Mul(kk)
			v := archsimd.LoadFloat32x8Array(p).Sub(y).Mul(w).Mul(sc)
			sign := v.AsInt32x8().And(top)
			q := v.Abs().Add(dead).ConvertToInt32()
			f := q.ConvertToFloat32()
			r := f.Sub(far.Div(f.Max(one)))
			r = near.IfElse(f.Equal(one), r)
			r = r.Masked(f.Greater(zero)).AsInt32x8().Xor(sign).AsFloat32x8()
			y.Add(r.Div(w.Mul(sc))).StoreArray(p)
			m := sign.ShiftAllRight(31)
			qs[j] = q.Xor(m).Sub(m)
			any = any.Or(qs[j])
		}
		o := qs[0].SaturateToInt16ConcatGrouped(qs[1])
		o.AsInt32x8().Permute(archsimd.LoadUint32x8Array(&evenPairs)).AsInt16x16().StoreArray((*[16]int16)(out[i:]))
	}
	hit := any.Equal(any.Sub(any)).ToBits() != 255
	archsimd.ClearAVXUpperBits()
	return hit
}

// evenPairs puts 64-bit halves of the lanes that packing leaves in order.
var evenPairs = [8]uint32{0, 1, 4, 5, 2, 3, 6, 7}
