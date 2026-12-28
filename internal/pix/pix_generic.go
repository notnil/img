//go:build !(goexperiment.simd && amd64) || nosimd

package pix

// Expand converts 3-byte pixels to opaque 4-byte pixels, exchanging the first
// and third channels if swap is set.
func Expand(dst, src []byte, swap bool) { expandScalar(dst, src, swap) }

// Squeeze fills dst with 3-byte pixels taken from 4-byte pixels.
func Squeeze(dst, src []byte, swap bool) { squeezeScalar(dst, src, swap) }

// SwapRB copies 4-byte pixels, exchanging the first and third channels.
func SwapRB(dst, src []byte) { swapScalar(dst, src) }

func opaque(p []byte) bool { return opaqueScalar(p) }
