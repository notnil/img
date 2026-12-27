package main

import (
	"image"
	"math"
)

// same reports whether two images have equal pixels, ignoring the colour of
// fully transparent ones.
func same(a, b image.Image) bool {
	if a == nil || b == nil || a.Bounds().Size() != b.Bounds().Size() {
		return false
	}
	x, y := toNRGBA(a), toNRGBA(b)
	w := x.Rect.Dx() * 4
	for r := range x.Rect.Dy() {
		p, q := x.Pix[r*x.Stride:][:w], y.Pix[r*y.Stride:][:w]
		for i := 0; i < w; i += 4 {
			if p[i+3] != q[i+3] || p[i+3] != 0 && (p[i] != q[i] || p[i+1] != q[i+1] || p[i+2] != q[i+2]) {
				return false
			}
		}
	}
	return true
}

// quality returns the RGB PSNR and the mean luma SSIM over 8x8 windows.
func quality(a, b image.Image) (psnr, ssim float64) {
	if a.Bounds().Size() != b.Bounds().Size() {
		return 0, 0
	}
	x, y := toNRGBA(a), toNRGBA(b)
	w, h := x.Rect.Dx(), x.Rect.Dy()
	la, lb := make([]float32, w*h), make([]float32, w*h)
	var se float64
	for r := range h {
		p, q := x.Pix[r*x.Stride:][:4*w], y.Pix[r*y.Stride:][:4*w]
		for i := range w {
			s, t := p[4*i:4*i+3], q[4*i:4*i+3]
			for k := range 3 {
				d := float64(s[k]) - float64(t[k])
				se += d * d
			}
			la[r*w+i] = 0.299*float32(s[0]) + 0.587*float32(s[1]) + 0.114*float32(s[2])
			lb[r*w+i] = 0.299*float32(t[0]) + 0.587*float32(t[1]) + 0.114*float32(t[2])
		}
	}
	psnr = 99
	if se > 0 {
		psnr = 10 * math.Log10(255*255*float64(3*w*h)/se)
	}
	const c1, c2 = 6.5025, 58.5225
	var sum, n float64
	for by := 0; by+8 <= h; by += 4 {
		for bx := 0; bx+8 <= w; bx += 4 {
			var ma, mb, aa, bb, ab float64
			for j := range 8 {
				p, q := la[(by+j)*w+bx:][:8], lb[(by+j)*w+bx:][:8]
				for i := range 8 {
					u, v := float64(p[i]), float64(q[i])
					ma += u
					mb += v
					aa += u * u
					bb += v * v
					ab += u * v
				}
			}
			ma /= 64
			mb /= 64
			va, vb, cov := aa/64-ma*ma, bb/64-mb*mb, ab/64-ma*mb
			sum += (2*ma*mb + c1) * (2*cov + c2) / ((ma*ma + mb*mb + c1) * (va + vb + c2))
			n++
		}
	}
	if n > 0 {
		ssim = sum / n
	}
	return
}
