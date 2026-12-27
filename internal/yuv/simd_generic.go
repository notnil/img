//go:build !(goexperiment.simd && amd64) || nosimd

package yuv

func narrow(dst []uint8, src []uint16, mul, add int32) { narrowScalar(dst, src, mul, add) }

func (c *converter) row8(dst []uint8, y, u, v []uint16) int { return 0 }
