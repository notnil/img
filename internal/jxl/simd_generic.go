//go:build !(goexperiment.simd && amd64) || nosimd

package jxl

func undoRCTRow(kind int, a, b, c []int32) { undoRCTRowScalar(kind, a, b, c) }

func joinRow(a, b, avg, res, up, next []int32) { joinRowScalar(a, b, avg, res, up, next) }

func addScaled(d, s []float32, k float32) { addScaledScalar(d, s, k) }

func smoothRow(o, t, m, b []float32, w int, k0, k1, k2 float32) {
	smoothRowScalar(o, t, m, b, w, k0, k1, k2)
}

func (e *edgeFilter) eight(out [][]float32, rows *[3][7][]float32, at int, sigma float32, mul *lanes) {
	e.eightScalar(out, rows, at, sigma, mul)
}

func (c *converter) row(x, y, b []float32) { c.rowScalar(x, y, b) }

func packRow(p []uint8, r, g, b []float32) { packRowScalar(p, r, g, b) }

func packInts(p []uint8, r, g, b []int32) { packIntsScalar(p, r, g, b) }
