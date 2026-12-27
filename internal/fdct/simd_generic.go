//go:build !(goexperiment.simd && amd64) || nosimd

package fdct

func forward(v *Lanes, lg, n int) { forwardScalar(v, lg, n) }
func inverse(v *Lanes, lg, n int) { inverseScalar(v, lg, n) }

// Turn transposes eight rows of eight values.
func Turn(out, in *[8][8]float32) { turnScalar(out, in) }
