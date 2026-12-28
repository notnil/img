package jxl

import (
	"math"

	"github.com/notnil/img/internal/fdct"
)

type lanes = [8]float32

func rows8(p []float32, n int) *lanes { return (*lanes)(p[n:]) }

// halfSecants are the factors of the odd half of a transform of size 1<<lg.
var halfSecants = func() (t [9][]float32) {
	for lg := 7; lg <= 8; lg++ {
		n := 1 << lg
		t[lg] = make([]float32, n/2)
		for i := range t[lg] {
			t[lg][i] = float32(1 / (2 * math.Cos((float64(i)+0.5)*math.Pi/float64(n))))
		}
	}
	return
}()

// inverseDCT applies the orthonormal inverse to n lanes of v, for sizes up to
// 1<<8. The scratch space is as large as v.
func inverseDCT(v, tmp []lanes, lg uint, n int) {
	if lg <= 6 {
		fdct.Inverse((*fdct.Lanes)(v[:64]), int(lg), n)
		return
	}
	size, half := 1<<lg, 1<<(lg-1)
	even, odd := tmp[:half], tmp[half:size]
	for i := range half {
		even[i], odd[i] = v[2*i], v[2*i+1]
	}
	for i := half - 1; i > 0; i-- {
		for l := range odd[i] {
			odd[i][l] += odd[i-1][l]
		}
	}
	for l := range odd[0] {
		odd[0][l] *= math.Sqrt2
	}
	inverseDCT(even, v[:half], lg-1, n)
	inverseDCT(odd, v[half:], lg-1, n)
	const k = 1 / math.Sqrt2
	for i, m := range halfSecants[lg] {
		m *= k
		for l := range even[i] {
			a, b := even[i][l]*k, odd[i][l]*m
			v[i][l], v[size-1-i][l] = a+b, a-b
		}
	}
}

// forwardDCT undoes inverseDCT.
func forwardDCT(v, tmp []lanes, lg uint, n int) {
	if lg <= 6 {
		fdct.Forward((*fdct.Lanes)(v[:64]), int(lg), n)
		return
	}
	size, half := 1<<lg, 1<<(lg-1)
	even, odd := tmp[:half], tmp[half:size]
	const k = 1 / math.Sqrt2
	for i, m := range halfSecants[lg] {
		m *= k
		for l := range even[i] {
			a, b := v[i][l], v[size-1-i][l]
			even[i][l], odd[i][l] = float32(a+b)*k, float32(a-b)*m
		}
	}
	forwardDCT(even, v[:half], lg-1, n)
	forwardDCT(odd, v[half:], lg-1, n)
	for l := range odd[0] {
		odd[0][l] = float32(odd[0][l]*math.Sqrt2) + odd[1][l]
	}
	for i := 1; i+1 < half; i++ {
		for l := range odd[i] {
			odd[i][l] += odd[i+1][l]
		}
	}
	for i := range half {
		v[2*i], v[2*i+1] = even[i], odd[i]
	}
}

type dctScratch struct {
	a, b        [256]lanes
	mid, turned []float32
}

// blockToPixels turns the coefficients of a transform into pixels. Those are
// stored with the shorter side first, and square blocks transposed.
func (s *dctScratch) blockToPixels(co []float32, lw, lh uint, out []float32, stride int) {
	lgw, lgh := lw+3, lh+3
	w, h := 1<<lgw, 1<<lgh
	mid := s.mid[:w*h]
	in, next := co, mid
	if w > h {
		transpose(mid, co, w, h)
		in, next = mid, co
	}
	// The rows of in are horizontal frequencies.
	for y := 0; y < h; y += 8 {
		for x := range w {
			s.a[x] = *rows8(in, x*h+y)
		}
		inverseDCT(s.a[:], s.b[:], lgw, 8)
		for x := 0; x < w; x += 8 {
			var t [8]lanes
			fdct.Turn(&t, (*[8]lanes)(s.a[x:]))
			for i := range t {
				*rows8(next, (y+i)*w+x) = t[i]
			}
		}
	}
	for x := 0; x < w; x += 8 {
		for y := range h {
			s.a[y] = *rows8(next, y*w+x)
		}
		inverseDCT(s.a[:], s.b[:], lgh, 8)
		for y := range h {
			*rows8(out, y*stride+x) = s.a[y]
		}
	}
}

func (s *dctScratch) block8(co []float32, out []float32, stride int) {
	v := (*fdct.Lanes)(s.a[:64])
	c := (*[64]float32)(co)
	for x := range 8 {
		v[x] = *(*lanes)(c[x*8:])
	}
	fdct.Inverse(v, 3, 8)
	top, turned := (*[8]lanes)(v[:]), (*[8]lanes)(v[8:])
	fdct.Turn(turned, top)
	*top = *turned
	fdct.Inverse(v, 3, 8)
	for y := range 8 {
		*rows8(out, y*stride) = v[y]
	}
}

// transpose turns h rows of w values into w rows of h.
func transpose(out, in []float32, w, h int) {
	for y := 0; y < h; y += 8 {
		for x := 0; x < w; x += 8 {
			var a, b [8]lanes
			for i := range a {
				a[i] = *rows8(in, (y+i)*w+x)
			}
			fdct.Turn(&b, &a)
			for i := range b {
				*rows8(out, (x+i)*h+y) = b[i]
			}
		}
	}
}

// resample corrects the coefficients of a block of averages to be those of
// the pixels, by the log2 of the number of averages.
var resample = func() (t [6][]float32) {
	for lg := range t {
		n := 1 << lg
		t[lg] = make([]float32, n)
		for i := range t[lg] {
			f := float64(i) * math.Pi / float64(n)
			t[lg][i] = float32(math.Sqrt(8) / (math.Cos(f/16) * math.Cos(f/8) * math.Cos(f/4)))
		}
	}
	return
}()

// lowCoefficients fills in the lowest frequencies of a block of more than one
// average, given those.
func (s *dctScratch) lowCoefficients(co []float32, lw, lh uint, dc []float32, stride int) {
	w, h := 1<<lw, 1<<lh
	var t [32][32]float32
	for x := 0; x < w; x += 8 {
		n := min(w-x, 8)
		for y := range h {
			copy(s.a[y][:n], dc[y*stride+x:])
		}
		if h > 1 {
			fdct.Forward((*fdct.Lanes)(s.a[:64]), int(lh), n)
		}
		for y := range h {
			for i := range n {
				t[x+i][y] = s.a[y][i]
			}
		}
	}
	for y := 0; y < h; y += 8 {
		n := min(h-y, 8)
		for x := range w {
			s.a[x] = *rows8(t[x][:], y)
		}
		if w > 1 {
			fdct.Forward((*fdct.Lanes)(s.a[:64]), int(lw), n)
		}
		for x := range w {
			rx := resample[lw][x]
			for i := range n {
				v := s.a[x][i] * rx * resample[lh][y+i]
				if w > h {
					co[(y+i)*w*8+x] = v
				} else {
					co[x*h*8+y+i] = v
				}
			}
		}
	}
}

func inverse2Step(p, tmp *[64]float32, n int) {
	copy(tmp[:], p[:])
	h := n / 2
	for y := range h {
		for x := range h {
			a, b := tmp[y*8+x], tmp[y*8+h+x]
			c, d := tmp[(y+h)*8+x], tmp[(y+h)*8+h+x]
			o := p[y*16+x*2:]
			o[0], o[1], o[8], o[9] = a+b+c+d, a+b-c-d, a-b+c-d, a-b-c+d
		}
	}
}

func corners(c *[64]float32) (v [4]float32) {
	a, b, d, e := c[0], c[1], c[8], c[9]
	return [4]float32{a + b + d + e, a + b - d - e, a - b + d - e, a - b - d + e}
}

// special undoes the transforms that split a block of 8x8. The first
// coefficient holds the average of the block.
func (s *dctScratch) special(kind int, co []float32, out []float32, stride int) {
	c := (*[64]float32)(co)
	var p [64]float32
	switch kind {
	case dctIdentity:
		dc := corners(c)
		for q := range 4 {
			x, y := q&1, q>>1
			sum := float32(0)
			for i := range 16 {
				if i > 0 {
					sum += c[(y+i>>2*2)*8+x+i&3*2]
				}
			}
			mid := dc[q] - sum/16
			for i := range 16 {
				v := mid
				switch i {
				case 0:
					v += c[(y+2)*8+x+2]
				case 5:
				default:
					v += c[(y+i>>2*2)*8+x+i&3*2]
				}
				p[(y*4+i>>2)*8+x*4+i&3] = v
			}
		}
	case dct2x2:
		p = *c
		var tmp [64]float32
		inverse2Step(&p, &tmp, 2)
		inverse2Step(&p, &tmp, 4)
		inverse2Step(&p, &tmp, 8)
	case dct4x4:
		dc := corners(c)
		c[0], c[1], c[8], c[9] = dc[0], dc[1], dc[2], dc[3]
		v := (*fdct.Lanes)(s.a[:64])
		for y := range 2 {
			for i := range 4 {
				r := (*lanes)(c[(y+i*2)*8:])
				v[i] = lanes{r[0], r[2], r[4], r[6], r[1], r[3], r[5], r[7]}
			}
			fdct.Inverse(v, 2, 8)
			turn4(v)
			fdct.Inverse(v, 2, 8)
			for i := range 4 {
				*(*lanes)(p[(y*4+i)*8:]) = v[i]
			}
		}
	case dct4x8, dct8x4:
		a, b := c[0], c[8]
		c[0], c[8] = a+b, a-b
		var m, t [8]lanes
		v := (*fdct.Lanes)(s.a[:64])
		for half := range 2 {
			for i := range 4 {
				v[i] = *(*lanes)(c[(half+i*2)*8:])
			}
			fdct.Inverse(v, 2, 8)
			copy(m[half*4:], v[:4])
		}
		fdct.Turn(&t, &m)
		copy(v[:], t[:])
		fdct.Inverse(v, 3, 8)
		if kind == dct4x8 {
			copy(t[:], v[:])
			fdct.Turn(&m, &t)
			copy(v[:], m[:])
		}
		for y := range 8 {
			*rows8(out, y*stride) = v[y]
		}
		return
	default:
		s.afv(kind-dctAFV0, c, &p)
	}
	for y := range 8 {
		*rows8(out, y*stride) = *(*lanes)(p[y*8:])
	}
}

// turn4 transposes two blocks of 4x4 side by side.
func turn4(v *fdct.Lanes) {
	a, b, c, d := v[0], v[1], v[2], v[3]
	v[0] = lanes{a[0], b[0], c[0], d[0], a[4], b[4], c[4], d[4]}
	v[1] = lanes{a[1], b[1], c[1], d[1], a[5], b[5], c[5], d[5]}
	v[2] = lanes{a[2], b[2], c[2], d[2], a[6], b[6], c[6], d[6]}
	v[3] = lanes{a[3], b[3], c[3], d[3], a[7], b[7], c[7], d[7]}
}

func (s *dctScratch) afv(kind int, c, p *[64]float32) {
	flipX, flipY := kind&1, kind>>1
	a, b, d := c[0], c[1], c[8]
	var corner [16]float32
	first := (a + b + d) * 4
	for j := range 16 {
		v := c[j>>2*16+j&3*2]
		if j == 0 {
			v = first
		}
		if v != 0 {
			for i := range corner {
				corner[i] += v * afvBasis[j*16+i]
			}
		}
	}
	for i, v := range corner {
		x, y := i&3, i>>2
		if flipX != 0 {
			x = 7 - x
		}
		if flipY != 0 {
			y = 7 - y
		}
		p[y*8+x] = v
	}
	v := (*fdct.Lanes)(s.a[:64])
	for i := range 4 {
		r := (*lanes)(c[i*16:])
		v[i] = lanes{r[1] * 4, r[3] * 4, r[5] * 4, r[7] * 4}
	}
	v[0][0] = (a + d - b) * 4
	fdct.Inverse(v, 2, 4)
	turn4(v)
	fdct.Inverse(v, 2, 4)
	for i := range 4 {
		copy(p[(flipY*4+i)*8+(1-flipX)*4:][:4], v[i][:4])
	}
	const k = 4 * math.Sqrt2
	for i := range 4 {
		v[i] = *(*lanes)(c[i*16+8:])
		for l := range v[i] {
			v[i][l] *= k
		}
	}
	v[0][0] = (a - d) * k
	fdct.Inverse(v, 2, 8)
	var m, t [8]lanes
	copy(m[:4], v[:4])
	fdct.Turn(&t, &m)
	copy(v[:], t[:])
	fdct.Inverse(v, 3, 4)
	copy(t[:], v[:])
	fdct.Turn(&m, &t)
	for i := range 4 {
		*(*lanes)(p[((1-flipY)*4+i)*8:]) = m[i]
	}
}
