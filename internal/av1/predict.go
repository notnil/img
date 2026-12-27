package av1

var modeAngles = [8]int{90, 180, 45, 135, 113, 157, 203, 67}

// predict fills a transform block of plane p at the given position, in units
// of four samples, from its neighbours.
func (r *recon) predict(p, mode, delta, x, y, tw, th int, haveTR, haveBL, smooth bool) {
	d := r.d
	pl := &d.pl[p]
	x0, x1, y0, y1 := r.x0, r.x1, r.y0, r.y1
	if p > 0 {
		x0, x1, y0, y1 = x0>>d.sx, x1>>d.sx, y0>>d.sy, y1>>d.sy
	}
	st := pl.Stride
	o := y*4*st + x*4
	dst := pl.Pix[o:]
	w, h := tw*4, th*4
	haveL, haveT := x > x0, y > y0
	e := &r.edge
	top := e[edgeMid+1:]
	mid := uint16(1 << (d.s.bitDepth - 1))

	angle := 0
	if mode >= vertPred && mode <= vertLeftPred {
		angle = modeAngles[mode-vertPred] + 3*delta
		switch {
		case angle < 90 && haveT:
			mode = diagDownLeftPred
		case angle <= 90:
			mode = vertPred
		case angle < 180:
			mode = diagDownRightPred
		case angle > 180 && haveL:
			mode = horUpPred
		default:
			mode = horPred
		}
	}

	switch mode {
	case vertPred:
		if !haveT {
			v := mid - 1
			if haveL {
				v = pl.Pix[o-1]
			}
			flat(dst, st, w, h, v)
			return
		}
		src := pl.Pix[o-st:][:w]
		for j := range h {
			copy(dst[j*st:][:w], src)
		}
		return
	case horPred:
		if !haveL {
			v := mid + 1
			if haveT {
				v = pl.Pix[o-st]
			}
			flat(dst, st, w, h, v)
			return
		}
		for j := range h {
			fill(dst[j*st:][:w], pl.Pix[o+j*st-1])
		}
		return
	case dcPred:
		var sum, n uint32
		if haveT {
			nw := min(w, (x1-x)*4)
			for _, v := range pl.Pix[o-st:][:nw] {
				sum += uint32(v)
			}
			sum += uint32(w-nw) * uint32(pl.Pix[o-st+nw-1])
			n += uint32(w)
		}
		if haveL {
			nh := min(h, (y1-y)*4)
			i := o - 1
			for range nh {
				sum += uint32(pl.Pix[i])
				i += st
			}
			sum += uint32(h-nh) * uint32(pl.Pix[i-st])
			n += uint32(h)
		}
		if n == 0 {
			flat(dst, st, w, h, mid)
			return
		}
		// Exact for every size and depth, though the standard writes it as
		// multiplications.
		flat(dst, st, w, h, uint16((sum+n>>1)/n))
		return
	}

	// Every other mode reads a border collected around the block.
	z1, z3 := mode == diagDownLeftPred, mode == horUpPred
	if !z1 {
		// Left column, stored downwards from the corner.
		left := e[edgeMid-2*h : edgeMid]
		if haveL {
			n := min(h, (y1-y)*4)
			i := o - 1
			for j := range n {
				left[2*h-1-j] = pl.Pix[i]
				i += st
			}
			fill(left[h:2*h-n], left[2*h-n])
			if z3 {
				n := 0
				if haveBL && y+th < y1 {
					n = min(h, (y1-y-th)*4)
					i := o + h*st - 1
					for j := range n {
						left[h-1-j] = pl.Pix[i]
						i += st
					}
				}
				fill(left[:h-n], left[h-n])
			}
		} else {
			v := mid + 1
			if haveT {
				v = pl.Pix[o-st]
			}
			fill(left, v)
		}
	}
	if !z3 {
		if haveT {
			n := min(w, (x1-x)*4)
			copy(top[:n], pl.Pix[o-st:])
			fill(top[n:w], top[n-1])
			if z1 {
				n := 0
				if haveTR && x+tw < x1 {
					n = min(w, (x1-x-tw)*4)
					copy(top[w:w+n], pl.Pix[o-st+w:])
				}
				fill(top[w+n:2*w], top[w+n-1])
			}
		} else {
			v := mid - 1
			if haveL {
				v = pl.Pix[o-1]
			}
			fill(top[:2*w], v)
		}
	}
	switch {
	case haveL && haveT:
		e[edgeMid] = pl.Pix[o-st-1]
	case haveL:
		e[edgeMid] = pl.Pix[o-1]
	case haveT:
		e[edgeMid] = pl.Pix[o-st]
	default:
		e[edgeMid] = mid
	}

	switch mode {
	case smoothPred:
		predSmooth(dst, st, e, w, h)
	case smoothVPred:
		predSmoothV(dst, st, e, w, h)
	case smoothHPred:
		predSmoothH(dst, st, e, w, h)
	case paethPred:
		predPaeth(dst, st, e, w, h)
	case filterPred:
		predFilter(dst, st, e, w, h, delta, int32(d.maxv))
	case diagDownLeftPred:
		r.predZ1(dst, st, w, h, angle, smooth)
	case horUpPred:
		r.predZ3(dst, st, w, h, angle, smooth)
	default:
		if tw+th >= 6 && d.s.intraEdge {
			e[edgeMid] = uint16(((uint32(e[edgeMid-1])+uint32(e[edgeMid+1]))*5 + uint32(e[edgeMid])*6 + 8) >> 4)
		}
		r.predZ2(dst, st, w, h, angle, smooth, d.bw*4>>subOf(p, d.sx)-x*4, d.bh*4>>subOf(p, d.sy)-y*4)
	}
}

func subOf(p, s int) int {
	if p == 0 {
		return 0
	}
	return s
}

func flat(dst []uint16, st, w, h int, v uint16) {
	for j := range h {
		fill(dst[j*st:][:w], v)
	}
}

type edgeBuf = [2*edgeMid + 16]uint16

func predSmoothScalar(dst []uint16, st int, e *edgeBuf, w, h int) {
	wh, wv := smWeights[w:2*w], smWeights[h:2*h]
	right, bottom := int32(e[edgeMid+w]), int32(e[edgeMid-h])
	top := e[edgeMid+1:][:w]
	for y, v := range wv {
		v := int32(v)
		l := int32(e[edgeMid-1-y])
		row := dst[y*st:][:w]
		base := (256-v)*bottom + 256
		for x, t := range top {
			u := int32(wh[x])
			row[x] = uint16((v*int32(t) + base + u*l + (256-u)*right) >> 9)
		}
	}
}

func predSmoothVScalar(dst []uint16, st int, e *edgeBuf, w, h int) {
	bottom := int32(e[edgeMid-h])
	top := e[edgeMid+1:][:w]
	for y, v := range smWeights[h : 2*h] {
		v := int32(v)
		row := dst[y*st:][:w]
		base := (256-v)*bottom + 128
		for x, t := range top {
			row[x] = uint16((v*int32(t) + base) >> 8)
		}
	}
}

func predSmoothHScalar(dst []uint16, st int, e *edgeBuf, w, h int) {
	right := int32(e[edgeMid+w])
	wh := smWeights[w : 2*w]
	for y := range h {
		l := int32(e[edgeMid-1-y])
		row := dst[y*st:][:w]
		for x, u := range wh {
			row[x] = uint16((int32(u)*(l-right) + 256*right + 128) >> 8)
		}
	}
}

func predPaethScalar(dst []uint16, st int, e *edgeBuf, w, h int) {
	tl := int32(e[edgeMid])
	top := e[edgeMid+1:][:w]
	for y := range h {
		l := int32(e[edgeMid-1-y])
		row := dst[y*st:][:w]
		dt := l - tl // distance of the estimate from the top sample
		if dt < 0 {
			dt = -dt
		}
		for x, t := range top {
			t := int32(t)
			dl, dc := t-tl, l+t-2*tl
			if dl < 0 {
				dl = -dl
			}
			if dc < 0 {
				dc = -dc
			}
			switch {
			case dl <= dt && dl <= dc:
				row[x] = uint16(l)
			case dt <= dc:
				row[x] = uint16(t)
			default:
				row[x] = uint16(tl)
			}
		}
	}
}

func predFilter(dst []uint16, st int, e *edgeBuf, w, h, set int, maxv int32) {
	f := &filterIntraTaps[set]
	for y := 0; y < h; y += 2 {
		for x := 0; x < w; x += 4 {
			var p [7]int32
			if y == 0 {
				for i := range 5 {
					p[i] = int32(e[edgeMid+x+i])
				}
			} else {
				a := dst[(y-1)*st:]
				p[0] = int32(e[edgeMid-y])
				if x > 0 {
					p[0] = int32(a[x-1])
				}
				for i, v := range a[x : x+4] {
					p[1+i] = int32(v)
				}
			}
			if x == 0 {
				p[5], p[6] = int32(e[edgeMid-1-y]), int32(e[edgeMid-2-y])
			} else {
				p[5], p[6] = int32(dst[y*st+x-1]), int32(dst[(y+1)*st+x-1])
			}
			for i := range 8 {
				v := int32(8)
				for k := range 7 {
					v += int32(f[i+8*k]) * p[k]
				}
				dst[(y+i>>2)*st+x+i&3] = uint16(min(max(v>>4, 0), maxv))
			}
		}
	}
}

// edgeStrength picks the filter for the border samples of a directional mode.
func edgeStrength(wh, angle int, smooth bool) int {
	if smooth {
		switch {
		case wh <= 8:
			return b2i(angle >= 40) + b2i(angle >= 64)
		case wh <= 16:
			return b2i(angle >= 20) + b2i(angle >= 48)
		case wh <= 24:
			return 3 * b2i(angle >= 4)
		}
		return 3
	}
	switch {
	case wh <= 8:
		return b2i(angle >= 56)
	case wh <= 16:
		return b2i(angle >= 40)
	case wh <= 24:
		return b2i(angle >= 8) + b2i(angle >= 16) + b2i(angle >= 32)
	case wh <= 32:
		return 1 + b2i(angle >= 4) + b2i(angle >= 32)
	}
	return 3
}

var edgeKernels = [4][3]uint32{1: {0, 4, 8}, 2: {0, 5, 6}, 3: {2, 4, 4}}

// smoothEdge filters samples lo to hi of n border samples and copies the
// rest. Reads stay within from and to.
func smoothEdge(out []uint16, n, lo, hi int, in []uint16, base, from, to, strength int) {
	k := &edgeKernels[strength]
	at := func(i int) uint32 { return uint32(in[base+min(max(i, from), to-1)]) }
	lo, hi = min(max(lo, 0), n), min(hi, n)
	for i := range lo {
		out[i] = uint16(at(i))
	}
	i := lo
	for ; i < hi; i++ {
		if i-2 >= from && i+2 < to {
			break
		}
		out[i] = uint16(((at(i-2)+at(i+2))*k[0] + (at(i-1)+at(i+1))*k[1] + at(i)*k[2] + 8) >> 4)
	}
	if end := min(hi, to-2); i < end {
		s := in[base+i-2 : base+end+2]
		o := out[i:end]
		for j := range o {
			s := s[j : j+5 : j+5]
			o[j] = uint16(((uint32(s[0])+uint32(s[4]))*k[0] + (uint32(s[1])+uint32(s[3]))*k[1] + uint32(s[2])*k[2] + 8) >> 4)
		}
		i = end
	}
	for ; i < hi; i++ {
		out[i] = uint16(((at(i-2)+at(i+2))*k[0] + (at(i-1)+at(i+1))*k[1] + at(i)*k[2] + 8) >> 4)
	}
	for ; i < n; i++ {
		out[i] = uint16(at(i))
	}
}

// doubleEdge interpolates between n border samples.
func doubleEdge(out []uint16, n int, in []uint16, base, from, to int, maxv int32) {
	at := func(i int) int32 { return int32(in[base+min(max(i, from), to-1)]) }
	for i := range n {
		out[2*i] = uint16(at(i))
		if i < n-1 {
			v := (9*(at(i)+at(i+1)) - at(i-1) - at(i+2) + 8) >> 4
			out[2*i+1] = uint16(min(max(v, 0), maxv))
		}
	}
}

// flank prepares one side of the border for the modes that read a single
// side. in[base] is the sample next to the corner and in[base-1] the corner.
// It returns the samples, the last valid index and whether they are doubled.
func (r *recon) flank(in []uint16, base, w, h, angle int, smooth bool) ([]uint16, int, int) {
	wh := w + h
	n := w + min(w, h)
	if r.d.s.intraEdge {
		lim := 16
		if smooth {
			lim = 8
		}
		out := r.turn[:]
		if angle < 40 && wh <= lim {
			doubleEdge(out, wh, in, base, -1, n, int32(r.d.maxv))
			return out, 2*wh - 2, 1
		}
		if s := edgeStrength(wh, angle, smooth); s != 0 {
			smoothEdge(out, wh, 0, wh, in, base, -1, n, s)
			return out, wh - 1, 0
		}
	}
	return in[base:], n - 1, 0
}

func (r *recon) predZ1(dst []uint16, st, w, h, angle int, smooth bool) {
	dx := int(drIntraDerivative[angle>>1])
	top, last, up := r.flank(r.edge[edgeMid:], 1, w, h, 90-angle, smooth)
	dx <<= up
	for y := range h {
		pos := (y + 1) * dx
		slantRow(dst[y*st:][:w], top, pos>>6, last, uint32(pos&0x3e), up)
	}
}

// slantRow interpolates a row that reads its border at a fixed fraction, one
// or two samples further for each output sample.
func slantRowScalar(row, top []uint16, base, last int, frac uint32, up int) {
	n := 0
	if base < last {
		n = min(len(row), (last-base+up)>>up)
	}
	s := top[min(base, last):]
	if up == 0 {
		s := s[:n+1]
		for x := range row[:n] {
			row[x] = uint16((uint32(s[x])*(64-frac) + uint32(s[x+1])*frac + 32) >> 6)
		}
	} else {
		for x := range row[:n] {
			row[x] = uint16((uint32(s[2*x])*(64-frac) + uint32(s[2*x+1])*frac + 32) >> 6)
		}
	}
	fill(row[n:], top[last])
}

func (r *recon) predZ3(dst []uint16, st, w, h, angle int, smooth bool) {
	// The mirror image of predZ1: turn the left column into a row, predict
	// the transposed block and transpose it back.
	var in [2*64 + 32]uint16
	n := h + min(w, h)
	for i := range n + 1 {
		in[i] = r.edge[edgeMid-i]
	}
	dy := int(drIntraDerivative[(270-angle)>>1])
	left, last, up := r.flank(in[:], 1, h, w, angle-180, smooth)
	dy <<= up
	var buf [64 * 64]uint16
	for x := range w {
		pos := (x + 1) * dy
		slantRow(buf[x*64:][:h], left, pos>>6, last, uint32(pos&0x3e), up)
	}
	transpose16(dst, st, buf[:], 64, w, h)
}

// transpose writes the w by h block whose columns are the rows of src.
func transpose16Scalar(dst []uint16, st int, src []uint16, ss, w, h int) {
	for y := range h {
		row := dst[y*st:][:w]
		for x := range row {
			row[x] = src[x*ss+y]
		}
	}
}

func (r *recon) predZ2(dst []uint16, st, w, h, angle int, smooth bool, maxW, maxH int) {
	dy := int(drIntraDerivative[(angle-90)>>1])
	dx := int(drIntraDerivative[(180-angle)>>1])
	e := &r.edge
	wh := w + h
	upL, upT := 0, 0
	if r.d.s.intraEdge {
		lim := 16
		if smooth {
			lim = 8
		}
		if wh <= lim {
			upL, upT = b2i(180-angle < 40), b2i(angle-90 < 40)
		}
	}
	// top[pad] and left[pad] are the corner.
	const pad = 16
	var top, left, in [pad + 2*64 + 32]uint16
	in[0] = e[edgeMid]
	for i := range h {
		in[1+i] = e[edgeMid-1-i]
	}
	side := func(out, in []uint16, n, up, angle, lim int) {
		s := 0
		if up != 0 {
			doubleEdge(out[pad:], n+1, in, 0, 0, n+1, int32(r.d.maxv))
			return
		}
		if r.d.s.intraEdge {
			s = edgeStrength(wh, angle, smooth)
		}
		if s != 0 {
			smoothEdge(out[pad+1:], n, 0, lim, in, 1, -1, n, s)
		} else {
			copy(out[pad+1:][:n], in[1:])
		}
		out[pad] = in[0]
	}
	side(top[:], e[edgeMid:], w, upT, angle-90, maxW)
	side(left[:], in[:], h, upL, 180-angle, maxH)
	dx <<= upT
	dy <<= upL

	for y := range h {
		row := dst[y*st:][:w]
		pos := (1+upT)<<6 - (y+1)*dx
		base := pos >> 6
		// Samples whose position falls left of the corner read the column.
		n := 0
		if base < 0 {
			n = min(w, (-base+upT)>>upT)
		}
		q := y<<(6+upL) - dy
		for x := range row[:n] {
			b, f := q>>6+pad+1+upL, uint32(q&0x3e)
			row[x] = uint16((uint32(left[b])*(64-f) + uint32(left[b+1])*f + 32) >> 6)
			q -= dy
		}
		if n < w {
			slantRow(row[n:], top[pad:], base+n<<upT, len(top)-pad-1, uint32(pos&0x3e), upT)
		}
	}
}
