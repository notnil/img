//go:build goexperiment.simd && amd64 && !nosimd

package pix

import "simd/archsimd"

var hasAVX2 = archsimd.X86.AVX2()

var (
	spread     = twice([16]int8{0, 1, 2, -1, 3, 4, 5, -1, 6, 7, 8, -1, 9, 10, 11, -1})
	spreadSwap = twice([16]int8{2, 1, 0, -1, 5, 4, 3, -1, 8, 7, 6, -1, 11, 10, 9, -1})
	pack       = twice([16]int8{0, 1, 2, 4, 5, 6, 8, 9, 10, 12, 13, 14, -1, -1, -1, -1})
	packSwap   = twice([16]int8{2, 1, 0, 6, 5, 4, 10, 9, 8, 14, 13, 12, -1, -1, -1, -1})
	swapRB     = twice([16]int8{2, 1, 0, 3, 6, 5, 4, 7, 10, 9, 8, 11, 14, 13, 12, 15})
)

func twice(a [16]int8) (r [32]int8) {
	copy(r[:], a[:])
	copy(r[16:], a[:])
	return
}

// Expand converts 3-byte pixels to opaque 4-byte pixels, exchanging the first
// and third channels if swap is set.
func Expand(dst, src []byte, swap bool) {
	n := len(src) / 3
	i := 0
	if hasAVX2 && n >= 16 {
		sh := archsimd.LoadInt8x32Array(&spread)
		if swap {
			sh = archsimd.LoadInt8x32Array(&spreadSwap)
		}
		alpha := archsimd.BroadcastUint32x8(0xff000000).AsUint8x32()
		for ; i+10 <= n; i += 8 {
			s := (*[28]byte)(src[3*i:])
			var v archsimd.Uint8x32
			v = v.SetLo(archsimd.LoadUint8x16Array((*[16]byte)(s[:]))).SetHi(archsimd.LoadUint8x16Array((*[16]byte)(s[12:])))
			v.PermuteOrZeroGrouped(sh).Or(alpha).StoreArray((*[32]byte)(dst[4*i:]))
		}
		archsimd.ClearAVXUpperBits()
	}
	expandScalar(dst[4*i:], src[3*i:], swap)
}

// Squeeze fills dst with 3-byte pixels taken from 4-byte pixels.
func Squeeze(dst, src []byte, swap bool) {
	n := len(dst) / 3
	i := 0
	if hasAVX2 && n >= 16 {
		sh := archsimd.LoadInt8x32Array(&pack)
		if swap {
			sh = archsimd.LoadInt8x32Array(&packSwap)
		}
		for ; i+10 <= n; i += 8 {
			v := archsimd.LoadUint8x32Array((*[32]byte)(src[4*i:])).PermuteOrZeroGrouped(sh)
			d := (*[28]byte)(dst[3*i:])
			v.GetLo().StoreArray((*[16]byte)(d[:]))
			v.GetHi().StoreArray((*[16]byte)(d[12:]))
		}
		archsimd.ClearAVXUpperBits()
	}
	squeezeScalar(dst[3*i:], src[4*i:], swap)
}

// SwapRB copies 4-byte pixels, exchanging the first and third channels.
func SwapRB(dst, src []byte) {
	n := len(src) &^ 3
	i := 0
	if hasAVX2 {
		sh := archsimd.LoadInt8x32Array(&swapRB)
		for ; i+32 <= n; i += 32 {
			archsimd.LoadUint8x32Array((*[32]byte)(src[i:])).PermuteOrZeroGrouped(sh).StoreArray((*[32]byte)(dst[i:]))
		}
		archsimd.ClearAVXUpperBits()
	}
	swapScalar(dst[i:], src[i:n])
}

func opaque(p []byte) bool {
	i := 0
	if hasAVX2 && len(p) >= 128 {
		all := archsimd.BroadcastUint32x8(0xffffffff)
		rest := archsimd.BroadcastUint32x8(0x00ffffff)
		ok := true
		for ; ok && i+128 <= len(p); i += 128 {
			q := (*[128]byte)(p[i:])
			a := archsimd.LoadUint8x32Array((*[32]byte)(q[:])).And(archsimd.LoadUint8x32Array((*[32]byte)(q[32:])))
			b := archsimd.LoadUint8x32Array((*[32]byte)(q[64:])).And(archsimd.LoadUint8x32Array((*[32]byte)(q[96:])))
			ok = a.And(b).AsUint32x8().Or(rest).Equal(all).ToBits() == 0xff
		}
		archsimd.ClearAVXUpperBits()
		if !ok {
			return false
		}
	}
	return opaqueScalar(p[i:])
}
