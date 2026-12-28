// Package diff has the kernels with which encoders weigh a prediction against
// the source.
package diff

import "github.com/notnil/img/internal/fdct"

// residualScalar takes source minus prediction and returns its energy.
func residualScalar(res *[8]fdct.Lanes, src []uint16, ss int, pred []uint16, sp, w, h int) int64 {
	sum := int64(0)
	for y := range h {
		a, b := src[y*ss:][:w], pred[y*sp:][:w]
		for x, v := range a {
			d := int32(v) - int32(b[x])
			res[x>>3&7][y&63][x&7] = float32(d)
			sum += int64(d) * int64(d)
		}
	}
	return sum
}

// sumScalar sums magnitudes in eight interleaved parts, like the vector
// version, as the order matters in floating point.
func sumScalar(v []float32) float32 {
	var t [8]float32
	for ; len(v) >= 8; v = v[8:] {
		for i, x := range v[:8] {
			t[i] += max(x, -x)
		}
	}
	return foldSum(&t)
}

func foldSum(t *[8]float32) float32 {
	return (t[0] + t[1]) + (t[2] + t[3]) + ((t[4] + t[5]) + (t[6] + t[7]))
}

// levelsScalar divides magnitudes by a step and rounds.
func levelsScalar(out []int32, co []float32, inv float32) {
	for i, x := range co {
		out[i] = int32(float32(max(x, -x)*inv) + 0.5)
	}
}

// satdScalar sums the magnitudes of the Hadamard transform of source minus
// prediction, in blocks of eight, or of four if a side is shorter. The result
// is on the scale of an orthonormal transform.
func satdScalar(src []uint16, ss int, pred []uint16, sp, w, h int) int32 {
	sum := int32(0)
	if min(w, h) == 4 {
		for y := 0; y < h; y += 4 {
			for x := 0; x < w; x += 4 {
				sum += satd4(src[y*ss+x:], ss, pred[y*sp+x:], sp)
			}
		}
		return sum / 4
	}
	const n = 8
	var t [64]int32
	for y := 0; y < h; y += n {
		for x := 0; x < w; x += n {
			for j := range n {
				a, b := src[(y+j)*ss+x:][:n], pred[(y+j)*sp+x:][:n]
				for i, v := range a {
					t[j*n+i] = int32(v) - int32(b[i])
				}
				hadamard(t[j*n:], n, 1)
			}
			for i := range n {
				hadamard(t[i:], n, n)
			}
			for _, v := range t[:n*n] {
				sum += max(v, -v)
			}
		}
	}
	return sum / int32(n)
}

func satd4(a []uint16, sa int, b []uint16, sb int) int32 {
	var t [16]int32
	for i := 0; i < 16; i += 4 {
		p, q := (*[4]uint16)(a), (*[4]uint16)(b)
		d0, d1 := int32(p[0])-int32(q[0]), int32(p[1])-int32(q[1])
		d2, d3 := int32(p[2])-int32(q[2]), int32(p[3])-int32(q[3])
		s0, s1, s2, s3 := d0+d2, d1+d3, d0-d2, d1-d3
		t[i&12], t[i&12+1], t[i&12+2], t[i&12+3] = s0+s1, s0-s1, s2+s3, s2-s3
		if i < 12 {
			a, b = a[sa:], b[sb:]
		}
	}
	sum := int32(0)
	for i := range 4 {
		d0, d1, d2, d3 := t[i], t[4+i], t[8+i], t[12+i]
		s0, s1, s2, s3 := d0+d2, d1+d3, d0-d2, d1-d3
		// |a+b| + |a-b| is twice the larger magnitude.
		sum += max(s0, -s0, s1, -s1) + max(s2, -s2, s3, -s3)
	}
	return 2 * sum
}

func hadamard(t []int32, n, st int) {
	for h := 1; h < n; h *= 2 {
		for i := 0; i < n; i += 2 * h {
			for j := i; j < i+h; j++ {
				a, b := t[j*st], t[(j+h)*st]
				t[j*st], t[(j+h)*st] = a+b, a-b
			}
		}
	}
}

// sseScalar sums the squared differences of two blocks.
func sseScalar(a, b []uint16, sa, sb, w, h int) int64 {
	sum := int64(0)
	for y := range h {
		q := b[y*sb:][:w]
		for x, v := range a[y*sa:][:w] {
			d := int64(v) - int64(q[x])
			sum += d * d
		}
	}
	return sum
}
