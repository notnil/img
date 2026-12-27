package webp

import "encoding/binary"

// Macroblocks are reconstructed in a buffer with room for their neighbours:
// the row above starts at 0 and pixel (x, y) is at origin + y*bps + x.
const (
	bps    = 32
	origin = bps + 1
)

type workspace [bps * 17]uint8

func clip8(v int32) uint8 { return uint8(min(max(v, 0), 255)) }

func (d *vp8Decoder) reconLuma(mby int, row *vp8Row) {
	var b workspace
	for j := range 16 {
		b[origin+j*bps-1] = 129
	}
	if mby == 0 {
		for i := range d.yTop {
			d.yTop[i] = 127
		}
		b[0] = 127
	} else {
		b[0] = 129
	}
	img, stride := d.img.Y[mby*16*d.img.YStride:], d.img.YStride
	for x := range row.mbs {
		mb := &row.mbs[x]
		if x > 0 {
			for j := range 16 {
				b[origin+j*bps-1] = b[origin+j*bps+15]
			}
			b[0] = b[16]
			if mby > 0 {
				b[0] = d.corner
			}
		}
		top := d.yTop[16*x : 16*x+20]
		copy(b[1:17], top)
		d.corner = top[15]
		c := (*[mbCoeffs]int16)(row.coeffs[x*mbCoeffs:])
		if mb.y == predB {
			// The pixels above and to the right of the macroblock serve all
			// four rows of blocks.
			tr := (*[4]uint8)(top[16:20])
			if x == d.mbw-1 && mby > 0 {
				v := top[15]
				tr = &[4]uint8{v, v, v, v}
			}
			for j := range 4 {
				copy(b[j*4*bps+17:], tr[:])
			}
			for i, m := range mb.modes {
				o := origin + i>>2*4*bps + i&3*4
				predict4(&b, o, m)
				if mb.nz>>i&1 != 0 {
					inverseDCT(&b, o, c[i>>2*stripLen+i&3*4:])
				}
			}
		} else {
			predictMB(&b, mb.y, x > 0, mby > 0)
			for j := range 4 {
				if mb.nz>>(4*j)&15 != 0 {
					inverseStrip(&b, origin+4*j*bps, (*[stripLen]int16)(c[j*stripLen:]))
				}
			}
		}
		for j := range 16 {
			*(*[16]uint8)(img[j*stride+16*x:]) = *(*[16]uint8)(b[origin+j*bps:])
		}
		copy(d.yTop[16*x:16*x+16], b[origin+15*bps:])
	}
}

// reconChroma keeps U in the left and V in the right half of the workspace,
// at columns 0 and 16 so that each has its own left neighbours.
func (d *vp8Decoder) reconChroma(mby int, row *vp8Row) {
	var b workspace
	var left [2][9]uint8 // the corner and 8 pixels
	for ch := range left {
		for j := range left[ch] {
			left[ch][j] = 129
		}
		if mby == 0 {
			left[ch][0] = 127
		}
	}
	if mby == 0 {
		for i := range d.cTop {
			d.cTop[i] = 127
		}
	}
	stride := d.img.CStride
	base := mby * 8 * stride
	planes := [2][]uint8{d.img.Cb[base:], d.img.Cr[base:]}
	for x := range row.mbs {
		mb := &row.mbs[x]
		top := (*[16]uint8)(d.cTop[16*x:])
		for ch := range left {
			predictChroma(&b, origin+8*ch, mb.uv, (*[8]uint8)(top[8*ch:]), &left[ch], x > 0, mby > 0)
			left[ch][0] = top[8*ch+7]
		}
		c := (*[mbCoeffs]int16)(row.coeffs[x*mbCoeffs:])
		for j := range 2 {
			if mb.nz>>(16+4*j)&15 != 0 {
				inverseStrip(&b, origin+4*j*bps, (*[stripLen]int16)(c[(4+j)*stripLen:]))
			}
		}
		for j := range 8 {
			r := (*[16]uint8)(b[origin+j*bps:])
			*(*[8]uint8)(planes[0][j*stride+8*x:]) = *(*[8]uint8)(r[:])
			*(*[8]uint8)(planes[1][j*stride+8*x:]) = *(*[8]uint8)(r[8:])
			left[0][1+j], left[1][1+j] = r[7], r[15]
		}
		copy(top[:], b[origin+7*bps:])
	}
}

func fill(p []uint8, v uint64) {
	for i := 0; i+8 <= len(p); i += 8 {
		binary.LittleEndian.PutUint64(p[i:], v)
	}
}

const ones = 0x0101010101010101

func predictMB(b *workspace, mode uint8, hasLeft, hasTop bool) {
	switch mode {
	case predDC:
		sum, n := 0, 0
		if hasTop {
			for _, v := range b[1:17] {
				sum += int(v)
			}
			n++
		}
		if hasLeft {
			for j := range 16 {
				sum += int(b[origin+j*bps-1])
			}
			n++
		}
		dc := 128
		if n > 0 {
			dc = (sum + 8*n) / (16 * n)
		}
		for j := range 16 {
			fill(b[origin+j*bps:][:16], uint64(dc)*ones)
		}
	case predTM:
		trueMotion(b, 16)
	case predVE:
		top := *(*[16]uint8)(b[1:])
		for j := range 16 {
			*(*[16]uint8)(b[origin+j*bps:]) = top
		}
	case predHE:
		for j := range 16 {
			fill(b[origin+j*bps:][:16], uint64(b[origin+j*bps-1])*ones)
		}
	}
}

func predictChroma(b *workspace, o int, mode uint8, top *[8]uint8, left *[9]uint8, hasLeft, hasTop bool) {
	switch mode {
	case predDC:
		sum, n := 0, 0
		if hasTop {
			for _, v := range top {
				sum += int(v)
			}
			n++
		}
		if hasLeft {
			for _, v := range left[1:] {
				sum += int(v)
			}
			n++
		}
		dc := 128
		if n > 0 {
			dc = (sum + 4*n) / (8 * n)
		}
		for j := range 8 {
			fill(b[o+j*bps:][:8], uint64(dc)*ones)
		}
	case predTM:
		for j := range 8 {
			d := int32(left[1+j]) - int32(left[0])
			r := (*[8]uint8)(b[o+j*bps:])
			for i, t := range top {
				r[i] = clip8(int32(t) + d)
			}
		}
	case predVE:
		for j := range 8 {
			*(*[8]uint8)(b[o+j*bps:]) = *top
		}
	case predHE:
		for j := range 8 {
			fill(b[o+j*bps:][:8], uint64(left[1+j])*ones)
		}
	}
}

func trueMotionScalar(b *workspace, n int) {
	top := (*[16]uint8)(b[1:])
	for j := range n {
		d := int32(b[origin+j*bps-1]) - int32(b[0])
		r := (*[16]uint8)(b[origin+j*bps:])
		for i, t := range top {
			r[i] = clip8(int32(t) + d)
		}
	}
}

func predict4(b *workspace, o int, mode uint8) {
	avg3 := func(x, y, z uint8) uint8 { return uint8((uint32(x) + 2*uint32(y) + uint32(z) + 2) >> 2) }
	avg2 := func(x, y uint8) uint8 { return uint8((uint32(x) + uint32(y) + 1) >> 1) }
	above := (*[9]uint8)(b[o-bps-1:]) // the corner, then eight pixels
	x, a, bb, c, d := above[0], above[1], above[2], above[3], above[4]
	i, j, k, l := b[o-1], b[o+bps-1], b[o+2*bps-1], b[o+3*bps-1]
	r0, r1, r2, r3 := (*[4]uint8)(b[o:]), (*[4]uint8)(b[o+bps:]), (*[4]uint8)(b[o+2*bps:]), (*[4]uint8)(b[o+3*bps:])
	switch mode {
	case predDC:
		v := uint8((uint32(a) + uint32(bb) + uint32(c) + uint32(d) + uint32(i) + uint32(j) + uint32(k) + uint32(l) + 4) >> 3)
		w := [4]uint8{v, v, v, v}
		*r0, *r1, *r2, *r3 = w, w, w, w
	case predTM:
		for n, r := range [4]*[4]uint8{r0, r1, r2, r3} {
			q := int32([4]uint8{i, j, k, l}[n]) - int32(x)
			r[0], r[1], r[2], r[3] = clip8(int32(a)+q), clip8(int32(bb)+q), clip8(int32(c)+q), clip8(int32(d)+q)
		}
	case predVE:
		w := [4]uint8{avg3(x, a, bb), avg3(a, bb, c), avg3(bb, c, d), avg3(c, d, above[5])}
		*r0, *r1, *r2, *r3 = w, w, w, w
	case predHE:
		v0, v1, v2, v3 := avg3(x, i, j), avg3(i, j, k), avg3(j, k, l), avg3(k, l, l)
		*r0 = [4]uint8{v0, v0, v0, v0}
		*r1 = [4]uint8{v1, v1, v1, v1}
		*r2 = [4]uint8{v2, v2, v2, v2}
		*r3 = [4]uint8{v3, v3, v3, v3}
	case predRD:
		p := [7]uint8{avg3(j, k, l), avg3(i, j, k), avg3(x, i, j), avg3(a, x, i), avg3(bb, a, x), avg3(c, bb, a), avg3(d, c, bb)}
		copy(r0[:], p[3:])
		copy(r1[:], p[2:])
		copy(r2[:], p[1:])
		copy(r3[:], p[0:])
	case predLD:
		e, f, g, h := above[5], above[6], above[7], above[8]
		p := [7]uint8{avg3(a, bb, c), avg3(bb, c, d), avg3(c, d, e), avg3(d, e, f), avg3(e, f, g), avg3(f, g, h), avg3(g, h, h)}
		copy(r0[:], p[0:])
		copy(r1[:], p[1:])
		copy(r2[:], p[2:])
		copy(r3[:], p[3:])
	case predVR:
		s, t, u, v := avg2(x, a), avg2(a, bb), avg2(bb, c), avg2(c, d)
		y0, y1, y2, y3 := avg3(i, x, a), avg3(x, a, bb), avg3(a, bb, c), avg3(bb, c, d)
		*r0 = [4]uint8{s, t, u, v}
		*r1 = [4]uint8{y0, y1, y2, y3}
		*r2 = [4]uint8{avg3(j, i, x), s, t, u}
		*r3 = [4]uint8{avg3(k, j, i), y0, y1, y2}
	case predVL:
		e, f, g, h := above[5], above[6], above[7], above[8]
		*r0 = [4]uint8{avg2(a, bb), avg2(bb, c), avg2(c, d), avg2(d, e)}
		*r1 = [4]uint8{avg3(a, bb, c), avg3(bb, c, d), avg3(c, d, e), avg3(d, e, f)}
		*r2 = [4]uint8{r0[1], r0[2], r0[3], avg3(e, f, g)}
		*r3 = [4]uint8{r1[1], r1[2], r1[3], avg3(f, g, h)}
	case predHD:
		s, t, u, v := avg2(i, x), avg2(j, i), avg2(k, j), avg2(l, k)
		y0, y1, y2, y3 := avg3(x, i, j), avg3(i, j, k), avg3(j, k, l), avg3(a, x, i)
		*r0 = [4]uint8{s, y3, avg3(x, a, bb), avg3(a, bb, c)}
		*r1 = [4]uint8{t, y0, s, y3}
		*r2 = [4]uint8{u, y1, t, y0}
		*r3 = [4]uint8{v, y2, u, y1}
	case predHU:
		*r0 = [4]uint8{avg2(i, j), avg3(i, j, k), avg2(j, k), avg3(j, k, l)}
		*r1 = [4]uint8{avg2(j, k), avg3(j, k, l), avg2(k, l), avg3(k, l, l)}
		*r2 = [4]uint8{avg2(k, l), avg3(k, l, l), l, l}
		*r3 = [4]uint8{l, l, l, l}
	}
}

func mulCos(v int32) int32 { return v * 85627 >> 16 } // sqrt(2) * cos(pi/8)
func mulSin(v int32) int32 { return v * 35468 >> 16 } // sqrt(2) * sin(pi/8)

// inverseDCT adds one block, whose rows are 16 apart in c, to the pixels at o.
func inverseDCT(b *workspace, o int, c []int16) {
	_ = c[51]
	var m [16]int32
	for i := range 4 {
		c0, c1, c2, c3 := int32(c[i]), int32(c[16+i]), int32(c[32+i]), int32(c[48+i])
		a, d := c0+c2, c0-c2
		e, f := mulSin(c1)-mulCos(c3), mulCos(c1)+mulSin(c3)
		m[i], m[4+i], m[8+i], m[12+i] = a+f, d+e, d-e, a-f
	}
	for j := range 4 {
		c0, c1, c2, c3 := m[4*j]+4, m[4*j+1], m[4*j+2], m[4*j+3]
		a, d := c0+c2, c0-c2
		e, f := mulSin(c1)-mulCos(c3), mulCos(c1)+mulSin(c3)
		r := (*[4]uint8)(b[o+j*bps:])
		r[0] = clip8(int32(r[0]) + (a+f)>>3)
		r[1] = clip8(int32(r[1]) + (d+e)>>3)
		r[2] = clip8(int32(r[2]) + (d-e)>>3)
		r[3] = clip8(int32(r[3]) + (a-f)>>3)
	}
}

func inverseStripScalar(b *workspace, o int, c *[stripLen]int16) {
	for i := 0; i < 16; i += 4 {
		inverseDCT(b, o+i, c[i:])
	}
}
