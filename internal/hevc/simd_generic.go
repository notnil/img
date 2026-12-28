package hevc

func inverseLanes(dst, src []int32, n, lg, last int) { inverseLanesScalar(dst, src, n, lg, last) }

func secondLanes(out, in *[32][8]int32, lg, last, shift int) {
	secondLanesScalar(out, in, lg, last, shift)
}

func turn8(dst [][8]int32, src []int32, stride int) { turn8Scalar(dst, src, stride) }

func addLanes(dst []uint16, stride int, lanes [][8]int32, maxv int32) {
	addLanesScalar(dst, stride, lanes, maxv)
}

func addFlat(dst []uint16, stride, n int, v, maxv int32) { addFlatScalar(dst, stride, n, v, maxv) }

func planar(dst []uint16, stride int, top, left *[80]uint16, lg, depth int) {
	planarScalar(dst, stride, top, left, lg)
}

func slant(dst []uint16, stride int, line *[113]uint16, n, angle, depth int) {
	slantScalar(dst, stride, line, n, angle)
}

func transpose(dst []uint16, stride int, src []uint16, n int) { transposeScalar(dst, stride, src, n) }

func saoBands(dst, src []uint16, table *[32]int16, depth int) {
	saoBandsScalar(dst, src, table, depth)
}

func saoEdges(dst, src, a, b []uint16, offsets *[5]int16, maxv int32) {
	saoEdgesScalar(dst, src, a, b, offsets, maxv)
}
