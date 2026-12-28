//go:build !(goexperiment.simd && amd64) || nosimd

package jxl

func undoRCTRow(kind int, a, b, c []int32) { undoRCTRowScalar(kind, a, b, c) }

func joinRow(a, b, avg, res, up, next []int32) { joinRowScalar(a, b, avg, res, up, next) }

func addScaled(d, s []float32, k float32) { addScaledScalar(d, s, k) }

func smoothRow(o, t, m, b []float32, w int, k0, k1, k2 float32) {
	smoothRowScalar(o, t, m, b, w, k0, k1, k2)
}

func diffRow(d []float32, a, b *[3][]float32, scales []float32, n int) {
	diffRowScalar(d, a, b, scales, n)
}

func (t *edgeRow) filter(out [][]float32, sigma []float32) { t.filterScalar(out, sigma, 0) }

func (c *converter) row(x, y, b []float32) { c.rowScalar(x, y, b) }

func packRow(p []uint8, r, g, b []float32) { packRowScalar(p, r, g, b) }

func packInts(p []uint8, r, g, b []int32) { packIntsScalar(p, r, g, b) }

func toXYB(r, g, b []float32) { toXYBScalar(r, g, b) }

func rateCoefs(co, ys, inv []float32, k, scale, weight float32) float32 {
	return rateCoefsScalar(co, ys, inv, k, scale, weight)
}

func quantize(out []int16, co, ys, inv []float32, k, scale float32, bias *[2]float32) bool {
	return quantizeScalar(out, co, ys, inv, k, scale, bias)
}
