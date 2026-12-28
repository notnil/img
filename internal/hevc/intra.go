package hevc

// edges are the samples around a block: the row above from the corner on, and
// the column to the left, also from the corner.
type edges struct {
	top, left   [65 + 15]uint16
	top2, left2 [65 + 15]uint16 // smoothed
	line        [32 + 65 + 16]uint16
	turned      [32 * 32]uint16
}

// gather collects the samples around the block of n samples at (x, y) of
// component c.
func (w *worker) gather(dst []uint16, stride, x, y, n, c, depth int) {
	pl := &w.frame.Planes[c]
	sx, sy := 0, 0
	if c > 0 {
		sx, sy = w.subX, w.subY
	}
	lx, ly := x<<sx, y<<sy
	stepX, stepY := 4>>sx, 4>>sy
	size := 1 << w.ctb

	left := lx > w.ctbX || w.left
	up := ly > w.ctbY || w.up
	corner := false
	switch {
	case lx > w.ctbX:
		corner = up
	case ly > w.ctbY:
		corner = left
	default:
		corner = w.upLeft
	}
	// Whether the diagonal neighbors exist holds for runs of 4x4 blocks.
	// Those above and to the right may exist without those above, in another
	// tree block, when a slice starts between the two.
	right, below := 0, 0
	for right < n {
		nx := lx + (n+right)<<sx
		if ly == w.ctbY && nx < w.ctbX+size {
			if !up || nx >= w.w {
				break
			}
		} else if !w.usable(lx, ly, nx, ly-1) {
			break
		}
		right += stepX
	}
	if left {
		for below < n && w.usable(lx, ly, lx-1, ly+(n+below)<<sy) {
			below += stepY
		}
	}

	e := &w.edges
	at := y*pl.Stride + x
	if up {
		copy(e.top[1:], pl.Pix[at-pl.Stride:][:n])
	}
	if right > 0 {
		copy(e.top[1+n:], pl.Pix[at-pl.Stride+n:][:right])
	}
	if left {
		o := at - 1
		for i := range n + below {
			e.left[1+i] = pl.Pix[o]
			o += pl.Stride
		}
	}
	if corner {
		e.top[0] = pl.Pix[at-pl.Stride-1]
	}
	// Fill the gaps, from the bottom left to the top right.
	switch {
	case left:
		if !corner {
			e.top[0] = e.left[1]
		}
		spread(e.left[1+n+below:1+2*n], e.left[n+below])
	case corner:
		spread(e.left[1:1+2*n], e.top[0])
	case up:
		e.top[0] = e.top[1]
		spread(e.left[1:1+2*n], e.top[0])
	case right > 0:
		e.top[0] = e.top[1+n]
		spread(e.left[1:1+2*n], e.top[0])
	default:
		spread(e.left[1:1+2*n], 1<<(depth-1))
		e.top[0] = 1 << (depth - 1)
	}
	e.left[0] = e.top[0]
	if !up {
		spread(e.top[1:1+n], e.top[0])
	}
	spread(e.top[1+n+right:1+2*n], e.top[n+right])
}

func spread(p []uint16, v uint16) {
	for i := range p {
		p[i] = v
	}
}

func distance(a, b int) int { return max(a-b, b-a) }

// smoothed reports whether a prediction uses filtered neighbors.
func smoothed(mode, lg int) bool {
	if mode == modeDC || lg == 2 {
		return false
	}
	limit := [6]int{3: 7, 4: 1, 5: 0}[lg]
	return min(distance(mode, modeVer), distance(mode, modeHor)) > limit
}

// smooth filters the neighbors of a block into top2 and left2.
func (e *edges) smooth(n int, strong bool, depth int) {
	t, l := &e.top, &e.left
	c := int(t[0])
	if strong && n == 32 {
		limit := 1 << (depth - 5)
		tr, bl := int(t[64]), int(l[64])
		if distance(c+tr, 2*int(t[32])) < limit && distance(c+bl, 2*int(l[32])) < limit {
			for i := range 65 {
				e.top2[i] = uint16(((64-i)*c + i*tr + 32) >> 6)
				e.left2[i] = uint16(((64-i)*c + i*bl + 32) >> 6)
			}
			return
		}
	}
	e.top2[0] = uint16((int(l[1]) + 2*c + int(t[1]) + 2) >> 2)
	e.left2[0] = e.top2[0]
	smoothLine(e.top2[:2*n+1], t[:2*n+1])
	smoothLine(e.left2[:2*n+1], l[:2*n+1])
}

// smoothLine filters all but the first sample. The last stays as it is.
func smoothLine(dst, src []uint16) {
	n := len(src) - 1
	dst = dst[:n+1]
	a, b := uint32(src[0]), uint32(src[1])
	for i := 1; i < n; i++ {
		c := uint32(src[i+1])
		dst[i] = uint16((a + 2*b + c + 2) >> 2)
		a, b = b, c
	}
	dst[n] = src[n]
}

// predict fills the block at (x, y) of component c from its neighbors.
func (w *worker) predict(dst []uint16, stride, x, y, lg, c, mode, depth int) {
	n := 1 << lg
	w.gather(dst, stride, x, y, n, c, depth)
	e := &w.edges
	top, left := &e.top, &e.left
	if !w.noSmoothing && (c == 0 || w.arrayType() == 3) && smoothed(mode, lg) {
		e.smooth(n, w.strongSmoothing && c == 0, depth)
		top, left = &e.top2, &e.left2
	}
	e.render(dst, stride, top, left, lg, mode, depth, c == 0 && n < 32, w.implicitRdpcm && w.bypassed)
}

// render computes a prediction. border asks for the smoothing of the block
// border that goes with some modes; plain turns it off for the straight ones.
func (e *edges) render(dst []uint16, stride int, top, left *[80]uint16, lg, mode, depth int, border, plain bool) {
	n := 1 << lg
	switch mode {
	case modePlanar:
		planar(dst, stride, top, left, lg, depth)
		return
	case modeDC:
		sum := n
		for i := 1; i <= n; i++ {
			sum += int(top[i]) + int(left[i])
		}
		dc := sum >> (lg + 1)
		for y := range n {
			spread(dst[y*stride:][:n], uint16(dc))
		}
		if border {
			dst[0] = uint16((int(left[1]) + 2*dc + int(top[1]) + 2) >> 2)
			for i := 1; i < n; i++ {
				dst[i] = uint16((int(top[1+i]) + 3*dc + 2) >> 2)
				dst[i*stride] = uint16((int(left[1+i]) + 3*dc + 2) >> 2)
			}
		}
		return
	}
	vertical := mode >= 18
	if !vertical {
		top, left = left, top
	}
	angle := angles[mode-2]
	line := &e.line // starts at index 32
	if angle < 0 {
		copy(line[32:], top[:n+1])
		if last := n * angle >> 5; last < -1 {
			inv := inverseAngles[mode-11]
			for i := -1; i >= last; i-- {
				line[32+i] = left[(i*inv+128)>>8]
			}
		}
	} else {
		copy(line[32:], top[:2*n+1])
	}
	border = border && !plain && angle == 0
	if vertical {
		slant(dst, stride, line, n, angle, depth)
		if border {
			for y := range n {
				v := int(top[1]) + (int(left[1+y])-int(left[0]))>>1
				dst[y*stride] = uint16(min(max(v, 0), 1<<depth-1))
			}
		}
		return
	}
	slant(e.turned[:], n, line, n, angle, depth)
	transpose(dst, stride, e.turned[:], n)
	if border {
		for x := range n {
			v := int(top[1]) + (int(left[1+x])-int(left[0]))>>1
			dst[x] = uint16(min(max(v, 0), 1<<depth-1))
		}
	}
}

func planarScalar(dst []uint16, stride int, top, left *[80]uint16, lg int) {
	n := 1 << lg
	tr, bl := uint32(top[n+1]), uint32(left[n+1])
	for y := range n {
		row := dst[y*stride:][:n]
		l := uint32(left[1+y])
		for x := range row {
			row[x] = uint16((uint32(n-1-x)*l + uint32(x+1)*tr + uint32(n-1-y)*uint32(top[1+x]) + uint32(y+1)*bl + uint32(n)) >> (lg + 1))
		}
	}
}

// slantScalar predicts from line, whose index 32 is the corner.
func slantScalar(dst []uint16, stride int, line *[113]uint16, n, angle int) {
	for y := range n {
		pos := (y + 1) * angle
		f := uint32(pos & 31)
		src := line[33+pos>>5:][:n+1]
		row := dst[y*stride:][:n]
		if f == 0 {
			copy(row, src)
			continue
		}
		for x := range row {
			row[x] = uint16(((32-f)*uint32(src[x]) + f*uint32(src[x+1]) + 16) >> 5)
		}
	}
}

func transposeScalar(dst []uint16, stride int, src []uint16, n int) {
	for y := range n {
		row := dst[y*stride:][:n]
		for x := range row {
			row[x] = src[x*n+y]
		}
	}
}
