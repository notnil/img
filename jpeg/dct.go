package jpeg

import (
	"encoding/binary"
	"math/bits"
)

const (
	c0_298 = 2446
	c0_390 = 3196
	c0_541 = 4433
	c0_765 = 6270
	c0_899 = 7373
	c1_175 = 9633
	c1_501 = 12299
	c1_847 = 15137
	c1_961 = 16069
	c2_053 = 16819
	c2_562 = 20995
	c3_072 = 25172
)

func be64(p []byte, i int) uint64 { return binary.BigEndian.Uint64(p[i:]) }
func putU64(p []byte, v uint64)   { binary.LittleEndian.PutUint64(p, v) }
func sat16(v int32) int32         { return max(-32768, min(32767, v)) }

// idctScalar is the portable inverse DCT. It wraps and saturates exactly like
// the vector version so that both agree on corrupt input too.
func idctScalar(dst []byte, stride int, b *[64]int16) {
	var t [64]int32
	for x := range 8 {
		idct1(&t, x, 8, int32(b[x]), int32(b[8+x]), int32(b[16+x]), int32(b[24+x]), int32(b[32+x]), int32(b[40+x]), int32(b[48+x]), int32(b[56+x]), 1<<10, 11)
	}
	var o [64]int32
	for y := range 8 {
		r := t[8*y : 8*y+8]
		idct1(&o, 8*y, 1, r[0], r[1], r[2], r[3], r[4], r[5], r[6], r[7], 1<<17+128<<18, 18)
		d := dst[y*stride:][:8]
		for x := range d {
			d[x] = byte(max(0, min(255, o[8*y+x])))
		}
	}
}

func idct1(o *[64]int32, at, step int, r0, r1, r2, r3, r4, r5, r6, r7, rnd int32, shift uint) {
	e2 := r2*c0_541 + r6*(c0_541-c1_847)
	e3 := r2*(c0_541+c0_765) + r6*c0_541
	e0 := (r0+r4)<<13 + rnd
	e1 := (r0-r4)<<13 + rnd
	x0, x3 := e0+e3, e0-e3
	x1, x2 := e1+e2, e1-e2
	s3, s4 := int32(int16(r7+r3)), int32(int16(r5+r1))
	z3 := s3*(c1_175-c1_961) + s4*c1_175
	z4 := s3*c1_175 + s4*(c1_175-c0_390)
	o0 := r7*(c0_298-c0_899) - r1*c0_899 + z3
	o3 := -r7*c0_899 + r1*(c1_501-c0_899) + z4
	o1 := r5*(c2_053-c2_562) - r3*c2_562 + z4
	o2 := -r5*c2_562 + r3*(c3_072-c2_562) + z3
	o[at] = sat16((x0 + o3) >> shift)
	o[at+step] = sat16((x1 + o2) >> shift)
	o[at+2*step] = sat16((x2 + o1) >> shift)
	o[at+3*step] = sat16((x3 + o0) >> shift)
	o[at+4*step] = sat16((x3 - o0) >> shift)
	o[at+5*step] = sat16((x2 - o1) >> shift)
	o[at+6*step] = sat16((x1 - o2) >> shift)
	o[at+7*step] = sat16((x0 - o3) >> shift)
}

// quantizer divides by the quantization steps, times the DCT's scale of
// eight, with rounding, by means of 16-bit reciprocals.
type quantizer struct {
	corr, recip, scale [64]uint16
}

func (q *quantizer) init(steps *[64]uint8) { // natural order
	for i, s := range steps {
		d := uint32(s) * 8
		b := bits.Len32(d) - 1
		r := 16 + b
		fq, fr := uint32(1)<<r/d, uint32(1)<<r%d
		c := d / 2
		switch {
		case fr == 0:
			fq >>= 1
			r--
		case fr <= d/2:
			c++
		default:
			fq++
		}
		q.corr[i], q.recip[i], q.scale[i] = uint16(c), uint16(fq), uint16(1<<(32-r))
	}
}

func fdctScalar(out *[64]int16, src []byte, stride int, q *quantizer) {
	var t [64]int32
	for y := range 8 {
		s := src[y*stride:][:8]
		var d [8]int32
		for x, v := range s {
			d[x] = int32(v) - 128
		}
		o := (*[8]int32)(t[8*y:])
		s0, s1, s2, s3 := d[0]+d[7], d[1]+d[6], d[2]+d[5], d[3]+d[4]
		o[0], o[4] = (s0+s3+s1+s2)<<2, (s0+s3-s1-s2)<<2
		o[1], o[2], o[3], o[5], o[6], o[7] = fdct1(s1-s2, s0-s3, d[3]-d[4], d[2]-d[5], d[1]-d[6], d[0]-d[7], 11)
	}
	for x := range 8 {
		d := func(i int) int32 { return t[8*i+x] }
		s0, s1, s2, s3 := d(0)+d(7), d(1)+d(6), d(2)+d(5), d(3)+d(4)
		y1, y2, y3, y5, y6, y7 := fdct1(s1-s2, s0-s3, d(3)-d(4), d(2)-d(5), d(1)-d(6), d(0)-d(7), 15)
		for i, v := range [8]int32{(s0 + s3 + s1 + s2 + 2) >> 2, y1, y2, y3, (s0 + s3 - s1 - s2 + 2) >> 2, y5, y6, y7} {
			k := 8*i + x
			a := uint32(max(v, -v))
			a = (a + uint32(q.corr[k])) * uint32(q.recip[k]) >> 16 * uint32(q.scale[k]) >> 16
			if v < 0 {
				out[k] = -int16(a)
			} else {
				out[k] = int16(a)
			}
		}
	}
}

func fdct1(s2, s3, d4, d5, d6, d7 int32, shift uint) (y1, y2, y3, y5, y6, y7 int32) {
	rnd := int32(1) << (shift - 1)
	y2 = (s2*c0_541 + s3*(c0_541+c0_765) + rnd) >> shift
	y6 = (s2*(c0_541-c1_847) + s3*c0_541 + rnd) >> shift
	a, b := d4+d6, d5+d7
	z3 := a*(c1_175-c1_961) + b*c1_175 + rnd
	z4 := a*c1_175 + b*(c1_175-c0_390) + rnd
	y7 = (d4*(c0_298-c0_899) - d7*c0_899 + z3) >> shift
	y1 = (-d4*c0_899 + d7*(c1_501-c0_899) + z4) >> shift
	y5 = (d5*(c2_053-c2_562) - d6*c2_562 + z4) >> shift
	y3 = (-d5*c2_562 + d6*(c3_072-c2_562) + z3) >> shift
	return
}

func nonzeroScalar(b *[64]int16) uint64 {
	m := uint64(0)
	for i, v := range b {
		if v != 0 {
			m |= 1 << i
		}
	}
	return m
}

func convertRowScalar(y, cb, cr, src []byte, n int) {
	for i := range n {
		s := src[4*i : 4*i+4]
		r, g, b := int32(s[0]), int32(s[1]), int32(s[2])
		y[i] = byte((19595*r + 38470*g + 7471*b + 32768) >> 16)
		cb[i] = byte((-11059*r - 21709*g + 32768*b + 128<<16 + 32767) >> 16)
		cr[i] = byte((32768*r - 27439*g - 5329*b + 128<<16 + 32767) >> 16)
	}
}
