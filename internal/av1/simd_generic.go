//go:build !(goexperiment.simd && amd64) || nosimd

package av1

import "github.com/notnil/img/internal/fdct"

func predSmooth(dst []uint16, st int, e *edgeBuf, w, h int)  { predSmoothScalar(dst, st, e, w, h) }
func predSmoothV(dst []uint16, st int, e *edgeBuf, w, h int) { predSmoothVScalar(dst, st, e, w, h) }
func predSmoothH(dst []uint16, st int, e *edgeBuf, w, h int) { predSmoothHScalar(dst, st, e, w, h) }
func predPaeth(dst []uint16, st int, e *edgeBuf, w, h int)   { predPaethScalar(dst, st, e, w, h) }

func slantRow(row, top []uint16, base, last int, frac uint32, up int) {
	slantRowScalar(row, top, base, last, frac, up)
}

func transpose16(dst []uint16, st int, src []uint16, ss, w, h int) {
	transpose16Scalar(dst, st, src, ss, w, h)
}

func inverse(v *lanes, kind, lg, n int, low bool, limit int32) {
	inverseScalar(v, kind, lg, n, low, limit)
}

func turn8(in, out *[8][8]int32, round int32, shift uint8, limit int32) {
	turn8Scalar(in, out, round, shift, limit)
}

func addResidue(dst []uint16, st, w, h int, c *[8]lanes, maxv int32) {
	addResidueScalar(dst, st, w, h, c, maxv)
}

func addFlat(dst []uint16, st, w, h int, v, maxv int32) { addFlatScalar(dst, st, w, h, v, maxv) }

func filterCols(pix []uint16, o, st, n, taps int, l *limits) {
	filterColsScalar(pix, o, st, n, taps, l)
}

func filterRows(pix []uint16, o, st, n, taps int, l *limits) {
	filterRowsScalar(pix, o, st, n, taps, l)
}

func cdefFilter(dst []uint16, st int, tmp *cdefBlock, w, h int, c *cdefParams) {
	cdefFilterScalar(dst, st, tmp, w, h, c)
}

func cdefDirection(img []uint16, st int, depth uint) (int, uint32) {
	return cdefDirectionScalar(img, st, depth)
}

func wienerH(dst, src []uint16, f *[4]int32, round, limit int32, shift uint8) {
	wienerHScalar(dst, src, f, round, limit, shift)
}

func wienerV(dst, mid []uint16, f *[4]int32, round, limit int32, shift uint8) {
	wienerVScalar(dst, mid, f, round, limit, shift)
}

func sgrStats(a, b []int32, src []uint16, st, r int, scale uint32, depth uint8, sum *[2][lrStride]int32) {
	sgrStatsScalar(a, b, src, st, r, scale, depth, sum)
}

func sgrEven(t []int32, src []uint16, a0, a1, b0, b1 []int32) {
	sgrEvenScalar(t, src, a0, a1, b0, b1)
}

func sgrOdd(t []int32, src []uint16, a, b []int32) { sgrOddScalar(t, src, a, b) }

func sgrFull(t []int32, src []uint16, a0, a1, a2, b0, b1, b2 []int32) {
	sgrFullScalar(t, src, a0, a1, a2, b0, b1, b2)
}

func sgrMix(dst, src []uint16, t0, t1 []int32, w0, w1, maxv int32) {
	sgrMixScalar(dst, src, t0, t1, w0, w1, maxv)
}

func sine(v *fdct.Lanes, lg, n int) { sineScalar(v, lg, n) }

func loadResidual(res *[8]fdct.Lanes, src, pred []uint16, st, w, h int) int64 {
	return loadResidualScalar(res, src, pred, st, w, h)
}

func satd(src, pred []uint16, st, w, h int) int32 { return satdScalar(src, pred, st, w, h) }

func absSum(v []float32) float32 { return absSumScalar(v) }

func levelsOf(out []int32, co []float32, inv float32) { levelsScalar(out, co, inv) }

func sse(a, b []uint16, sa, sb, w, h int) int64 { return sseScalar(a, b, sa, sb, w, h) }
