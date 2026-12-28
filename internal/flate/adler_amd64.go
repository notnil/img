//go:build goexperiment.simd && amd64 && !nosimd

package flate

import "simd/archsimd"

var hasAVX2 = archsimd.X86.AVX2()

var adlerWeights = [32]int8{32, 31, 30, 29, 28, 27, 26, 25, 24, 23, 22, 21, 20, 19, 18, 17, 16, 15, 14, 13, 12, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1}

func adlerBlocks(a, b uint32, p []byte) (uint32, uint32) {
	if !hasAVX2 || len(p) < 64 {
		return adlerScalar(a, b, p)
	}
	weights := archsimd.LoadInt8x32Array(&adlerWeights)
	ones := archsimd.BroadcastInt16x16(1)
	var zero archsimd.Uint8x32
	for len(p) >= 32 {
		n := min(len(p), adlerNmax) &^ 31
		q := p[:n]
		p = p[n:]
		var va, vaSum archsimd.Uint64x4
		var vb archsimd.Int32x8
		b += a * uint32(n)
		for ; len(q) >= 32; q = q[32:] {
			x := archsimd.LoadUint8x32Array((*[32]uint8)(q))
			vaSum = vaSum.Add(va)
			va = va.Add(x.SumOf8AbsDiff(zero))
			vb = vb.Add(x.DotProductPairsSaturated(weights).DotProductPairs(ones))
		}
		var s [4]uint64
		var t [8]int32
		va.StoreArray(&s)
		a += uint32(s[0] + s[1] + s[2] + s[3])
		vaSum.StoreArray(&s)
		bs := (s[0] + s[1] + s[2] + s[3]) * 32
		vb.StoreArray(&t)
		for _, v := range &t {
			bs += uint64(uint32(v))
		}
		b = uint32((uint64(b) + bs) % adlerMod)
		a %= adlerMod
	}
	archsimd.ClearAVXUpperBits()
	return adlerScalar(a, b, p)
}
