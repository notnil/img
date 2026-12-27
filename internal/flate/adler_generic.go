//go:build !(goexperiment.simd && amd64) || nosimd

package flate

func adlerBlocks(a, b uint32, p []byte) (uint32, uint32) { return adlerScalar(a, b, p) }
