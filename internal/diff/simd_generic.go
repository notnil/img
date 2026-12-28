//go:build !(goexperiment.simd && amd64) || nosimd

package diff

import "github.com/notnil/img/internal/fdct"

// Residual loads source minus prediction into columns, eight at a time, and
// returns its energy.
func Residual(res *[8]fdct.Lanes, src []uint16, ss int, pred []uint16, sp, w, h int) int64 {
	return residualScalar(res, src, ss, pred, sp, w, h)
}

// SATD sums the magnitudes of the Hadamard transform of source minus
// prediction, on the scale of an orthonormal transform. The samples have up to
// ten bits.
func SATD(src []uint16, ss int, pred []uint16, sp, w, h int) int32 {
	return satdScalar(src, ss, pred, sp, w, h)
}

// Sum adds up magnitudes.
func Sum(v []float32) float32 { return sumScalar(v) }

// Levels multiplies magnitudes by inv and rounds.
func Levels(out []int32, co []float32, inv float32) { levelsScalar(out, co, inv) }

// SSE sums squared differences.
func SSE(a, b []uint16, sa, sb, w, h int) int64 { return sseScalar(a, b, sa, sb, w, h) }
