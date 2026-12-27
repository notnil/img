//go:build !(goexperiment.simd && amd64) || nosimd

package png

func unfilter(ft byte, dst, src, prev []byte, bpp int) { unfilterScalar(ft, dst, src, prev, bpp) }

func unfilterRGB(ft byte, dst, src, prev []byte) { unfilterRGBScalar(ft, dst, src, prev) }

func filterRow(ft byte, dst, cur, prev []byte, bpp int) int {
	return filterScalar(ft, dst, cur, prev, bpp, 0)
}

func packRGB(dst, src []byte) { packRGBScalar(dst, src) }
