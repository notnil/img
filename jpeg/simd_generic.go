//go:build !(goexperiment.simd && amd64) || nosimd

package jpeg

func idct(dst []byte, stride int, b *[64]int16) { idctScalar(dst, stride, b) }

func fdct(out *[64]int16, src []byte, stride int, q *quantizer) { fdctScalar(out, src, stride, q) }

func nonzero(b *[64]int16) uint64 { return nonzeroScalar(b) }

func convertRow(y, cb, cr, src []byte, n int) { convertRowScalar(y, cb, cr, src, n) }

func halve2x2(dst, a, b []byte, n int) {
	for i := range n {
		dst[i] = byte((int(a[2*i]) + int(a[2*i+1]) + int(b[2*i]) + int(b[2*i+1]) + 2) >> 2)
	}
}
