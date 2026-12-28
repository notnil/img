//go:build !(goexperiment.simd && amd64) || nosimd

package yuv

func narrow(dst []uint8, src []uint16, mul, add int32) { narrowScalar(dst, src, mul, add) }

func (c *converter) row8(dst []uint8, y, u, v []uint16) int { return 0 }

func widen(dst []uint16, src []uint8)          { widenScalar(dst, src) }
func sumRows(dst, near, far []uint16)          { sumRowsScalar(dst, near, far) }
func sumRows8(dst []uint16, near, far []uint8) { sumRowsScalar(dst, near, far) }
func quarter(p []uint16)                       { quarterScalar(p) }
func spread(dst, sum []uint16)                 { spreadScalar(dst, sum, 1) }
