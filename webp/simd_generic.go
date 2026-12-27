//go:build !(goexperiment.simd && amd64) || nosimd

package webp

func addGreen(p []uint32)                      { addGreenScalar(p) }
func addColor(p []uint32, code uint32)         { addColorScalar(p, code) }
func unpredict(mode int, p []uint32, w, n int) { unpredictScalar(mode, p, w, n) }

func expandLuma(p []uint8)   { expandLumaScalar(p) }
func expandChroma(p []uint8) { expandChromaScalar(p) }

func trueMotion(b *workspace, n int)                       { trueMotionScalar(b, n) }
func inverseStrip(b *workspace, o int, c *[stripLen]int16) { inverseStripScalar(b, o, c) }

// filterV filters across a vertical edge between columns 3 and 4 of the eight
// rows at a and at b; filterH does the same for rows.
func filterV(a, b []uint8, stride int, f filterParam, strong bool) {
	filterVScalar(a, b, stride, f, strong)
}
func filterH(a, b []uint8, stride int, f filterParam, strong bool) {
	filterHScalar(a, b, stride, f, strong)
}

func lumaRow(dst, p []uint8) { lumaRowScalar(dst, p) }

func forwardStrip(src []uint8, b *workspace, o int, out *[stripLen]int16) {
	forwardStripScalar(src, b, o, out)
}
