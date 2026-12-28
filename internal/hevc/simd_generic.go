//go:build !(goexperiment.simd && amd64) || nosimd

package hevc

func inverseLanes(dst []int32, ds int, src []int32, ss, lg, last, shift int, clip bool) {
	inverseLanesScalar(dst, ds, src, ss, lg, last, shift, clip)
}

func turn8(dst *[64]int32, src []int32, stride int) { turn8Scalar(dst, src, stride) }

func addLanes(dst []uint16, stride int, lanes []int32, n int, maxv int32) {
	addLanesScalar(dst, stride, lanes, n, maxv)
}

func addFlat(dst []uint16, stride, n int, v, maxv int32) { addFlatScalar(dst, stride, n, v, maxv) }

func planar(dst []uint16, stride int, top, left *[80]uint16, lg, depth int) {
	planarScalar(dst, stride, top, left, lg)
}

func slant(dst []uint16, stride int, line *[113]uint16, n, angle, depth int) {
	slantScalar(dst, stride, line, n, angle)
}

func transpose(dst []uint16, stride int, src []uint16, n int) { transposeScalar(dst, stride, src, n) }

func saoBands(dst, src []uint16, offset *[4]int16, first, depth int) {
	saoBandsScalar(dst, src, offset, first, depth)
}

func saoEdges(dst, src, a, b []uint16, offsets *[5]int16, maxv int32) {
	saoEdgesScalar(dst, src, a, b, offsets, maxv)
}

func saoTally(t *[5]tally, src, pix, a, b []uint16) { saoTallyScalar(t, src, pix, a, b) }
