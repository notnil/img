package av1

// refBlock is what the search for vector candidates needs of a decoded block.
type refBlock struct {
	mv     mv
	bs     uint8
	copied bool // predicted by copying from the same picture
}

type mvCandidate struct {
	mv     mv
	weight int
}

// mvStack collects the vectors of neighbouring blocks.
type mvStack struct {
	c [8]mvCandidate
	n int
}

func (s *mvStack) add(r refBlock, weight int) {
	if !r.copied {
		return
	}
	for i := range s.c[:s.n] {
		if s.c[i].mv == r.mv {
			s.c[i].weight += weight
			return
		}
	}
	if s.n < len(s.c) {
		s.c[s.n] = mvCandidate{r.mv, weight}
		s.n++
	}
}

// line scans n of size blocks along a row (axis 0) or column (axis 1) and
// returns how many further lines the first block covers.
func (s *mvStack) line(refs []refBlock, o, step, axis, size, n, limit, minStep int) int {
	r := refs[o]
	dim := &blockDimensions[r.bs]
	c := int(dim[axis])
	l := max(minStep, min(size, c))
	if size <= c {
		w := 2
		if size != 1 {
			w = max(2, min(2*limit, int(dim[1-axis])))
		}
		s.add(r, l*w)
		return w >> 1
	}
	for i := 0; ; {
		s.add(r, l*2)
		if i += l; i >= n {
			return 1
		}
		r = refs[o+i*step]
		l = max(minStep, int(blockDimensions[r.bs][axis]))
	}
}

func (s *mvStack) sort(from, to int) {
	for end := to; end > from; {
		last := from
		for i := from + 1; i < end; i++ {
			if s.c[i-1].weight < s.c[i].weight {
				s.c[i-1], s.c[i] = s.c[i], s.c[i-1]
				last = i
			}
		}
		end = last
	}
}

// predictMV returns the predicted vector of a copied block.
func (t *tile) predictMV(b *block) mv {
	d := t.d
	dim := &blockDimensions[b.bs]
	bw, bh := int(dim[0]), int(dim[1])
	w := min(bw, 16, t.x1-t.bx, d.bw-t.bx)
	h := min(bh, 16, t.y1-t.by, d.bh-t.by)
	st := d.bw
	o := t.by*st + t.bx
	var s mvStack

	maxRows, rows, maxCols, cols := 0, -1, 0, -1
	stepW, stepH := 1+3*b2i(bw >= 16), 1+3*b2i(bh >= 16)
	if t.by > t.y0 {
		maxRows = min((t.by-t.y0+1)>>1, 2+b2i(bh > 1))
		rows = s.line(d.refs, o-st, 1, 0, bw, w, maxRows, stepW)
	}
	if t.bx > t.x0 {
		maxCols = min((t.bx-t.x0+1)>>1, 2+b2i(bw > 1))
		cols = s.line(d.refs, o-1, st, 1, bh, h, maxCols, stepH)
	}
	if rows >= 0 && b.edges&hasTR444 != 0 && max(bw, bh) <= 16 && t.bx+bw < min(t.x1, d.bw) {
		s.add(d.refs[o-st+bw], 4)
	}
	nearest := s.n
	for i := range nearest {
		s.c[i].weight += 640
	}
	if rows >= 0 && cols >= 0 {
		s.add(d.refs[o-st-1], 4)
	}
	for n := 2; n <= 3; n++ {
		if rows >= 0 && n > rows && n <= maxRows {
			y, x := (t.by-2*n+1)|1, t.bx|1
			rows += s.line(d.refs, y*st+x, 1, 0, bw, min(w, d.bw-x), 1+maxRows-n, max(2, stepW))
		}
		if cols >= 0 && n > cols && n <= maxCols {
			y, x := t.by|1, (t.bx-2*n+1)|1
			cols += s.line(d.refs, y*st+x, st, 1, bh, min(h, d.bh-y), 1+maxCols-n, max(2, stepH))
		}
	}
	s.sort(0, nearest)
	s.sort(nearest, s.n)

	zero := mv{}
	for i := range min(s.n, 2) {
		c := &s.c[i].mv
		c.x = int16(clip(int(c.x), -(t.bx+bw+4)*32, (d.bw-t.bx+4)*32))
		c.y = int16(clip(int(c.y), -(t.by+bh+4)*32, (d.bh-t.by+4)*32))
		if *c != zero {
			return *c
		}
	}
	sb := d.sbStep * 4
	if t.by-d.sbStep < t.y0 {
		return mv{x: int16(-(sb + 256) * 8)}
	}
	return mv{y: int16(-sb * 8)}
}

func (t *tile) mvDelta(c *mvCDF) int {
	s := &t.sym
	neg := s.bool(&c.sign) != 0
	cl := s.symbol(c.classes[:], 10)
	up := 0
	if cl == 0 {
		up = int(s.bool(&c.class0))
	} else {
		up = 1 << cl
		for i := range cl {
			up |= int(s.bool(&c.classN[i])) << i
		}
	}
	v := (up + 1) * 8
	if neg {
		return -v
	}
	return v
}

// copyBlock parses a block predicted from an earlier part of the picture.
func (t *tile) copyBlock(b *block, w4, h4 int) bool {
	d := t.d
	dim := &blockDimensions[b.bs]
	bw4, bh4 := int(dim[0]), int(dim[1])
	v := t.predictMV(b)
	joint := t.sym.symbol4(&t.cdf.mvJoint)
	dy, dx := 0, 0
	if joint&2 != 0 {
		dy = t.mvDelta(&t.cdf.mvComp[0])
	}
	if joint&1 != 0 {
		dx = t.mvDelta(&t.cdf.mvComp[1])
	}
	// The source must lie in the decoded part of the tile. Streams that break
	// this are moved to the nearest allowed position.
	left := t.bx*4 + (int(v.x)+dx)>>3
	top := t.by*4 + (int(v.y)+dy)>>3
	bw, bh := bw4*4, bh4*4
	minX, minY := t.x0*4, t.y0*4
	if b.chroma {
		if bw4 < 2 && d.sx != 0 {
			minX += 4
		}
		if bh4 < 2 && d.sy != 0 {
			minY += 4
		}
	}
	maxX := (t.x1 + bw4 - 1) &^ (bw4 - 1) * 4
	if left < minX {
		left = minX
	} else if left+bw > maxX {
		left = maxX - bw
	}
	top = max(top, minY)
	sb := d.sbStep * 4
	sbx, sby := t.bx*4&^(sb-1), t.by*4&^(sb-1)
	if top+bh > sby && left+bw > sbx {
		if top-minY >= top+bh-sby {
			top = sby - bh
		} else if left-minX >= left+bw-sbx {
			left = sbx - bw
		}
	}
	top = min(top, sby+sb-bh)
	if top+bh > sby && left+bw > sbx || left < 0 || top < 0 {
		return false
	}
	b.mv = mv{y: int16((top - t.by*4) * 8), x: int16((left - t.bx*4) * 8)}

	t.splitTransforms(b)
	t.out.blocks = append(t.out.blocks, *b)
	t.copyResidual(b, w4, h4)

	ax, ly := t.bx-t.x0, t.by&31
	a, l := t.above, t.left
	fill(a.txIntra[ax:ax+bw4], int8(dim[2]))
	fill(l.txIntra[ly:ly+bh4], int8(dim[3]))
	fill(a.mode[ax:ax+bw4], dcPred)
	fill(l.mode[ly:ly+bh4], dcPred)
	fill(a.palY[ax:ax+bw4], 0)
	fill(l.palY[ly:ly+bh4], 0)
	fill(a.palUV[ax:ax+bw4], 0)
	fill(l.palUV[ly:ly+bh4], 0)
	if b.chroma {
		cx, cy := ax>>d.sx, ly>>d.sy
		fill(a.uvMode[cx:cx+(bw4+d.sx)>>d.sx], dcPred)
		fill(l.uvMode[cy:cy+(bh4+d.sy)>>d.sy], dcPred)
	}
	return true
}

// splitTransforms reads how the luma transforms of a copied block split.
func (t *tile) splitTransforms(b *block) {
	h := t.d.h
	dim := &blockDimensions[b.bs]
	bw4, bh4 := int(dim[0]), int(dim[1])
	ax, ly := t.bx-t.x0, t.by&31
	b.tx = maxTxfmSizeForBs[b.bs][0]
	b.uvtx = maxTxfmSizeForBs[b.bs][t.d.layout]
	switch {
	case !b.skip && (h.lossless[t.seg] || b.tx == tx4x4):
		b.tx, b.uvtx = tx4x4, tx4x4
		fill(t.above.tx[ax:ax+bw4], tx4x4)
		fill(t.left.tx[ly:ly+bh4], tx4x4)
	case !h.txSwitchable || b.skip:
		fill(t.above.tx[ax:ax+bw4], int8(dim[2]))
		fill(t.left.tx[ly:ly+bh4], int8(dim[3]))
	default:
		td := &txDims[b.tx]
		for y := 0; y < bh4; y += int(td.h) {
			for x := 0; x < bw4; x += int(td.w) {
				t.splitTransform(b, int(b.tx), 0, x, y, x/int(td.w), y/int(td.h))
			}
		}
	}
}

func (t *tile) splitTransform(b *block, tx, depth, x, y, xo, yo int) {
	td := &txDims[tx]
	ax, ly := t.bx-t.x0+x, t.by&31+y
	split := false
	if depth < 2 && tx > tx4x4 {
		cat := 2*(tx64x64-int(td.max)) - depth
		c := b2i(t.above.tx[ax] < int8(td.lw)) + b2i(t.left.tx[ly] < int8(td.lh))
		split = t.sym.bool(&t.cdf.m.txpart[cat][c]) != 0
	}
	if split {
		b.split[depth] |= 1 << (yo*4 + xo)
		if td.max > tx8x8 {
			sub := &txDims[td.sub]
			sw, sh := int(sub.w), int(sub.h)
			for j := 0; j <= b2i(td.h >= td.w); j++ {
				for i := 0; i <= b2i(td.w >= td.h); i++ {
					if t.bx+x+i*sw < t.d.bw && t.by+y+j*sh < t.d.bh || i+j == 0 {
						t.splitTransform(b, int(td.sub), depth+1, x+i*sw, y+j*sh, 2*xo+i, 2*yo+j)
					}
				}
			}
			return
		}
		fill(t.above.tx[ax:ax+int(td.w)], tx4x4)
		fill(t.left.tx[ly:ly+int(td.h)], tx4x4)
		return
	}
	fill(t.above.tx[ax:ax+int(td.w)], int8(td.lw))
	fill(t.left.tx[ly:ly+int(td.h)], int8(td.lh))
}

// eachTransform calls fn for the luma transforms below one maximal transform
// of a copied block, in coding order.
func (d *decoder) eachTransform(b *block, tx, depth, x, y, xo, yo int, fn func(tx, x, y int)) {
	td := &txDims[tx]
	if depth == 2 || b.split[depth]&(1<<(yo*4+xo)) == 0 {
		fn(tx, x, y)
		return
	}
	sub := &txDims[td.sub]
	sw, sh := int(sub.w), int(sub.h)
	for j := 0; j <= b2i(td.h >= td.w); j++ {
		for i := 0; i <= b2i(td.w >= td.h); i++ {
			if int(b.bx)+x+i*sw < d.bw && int(b.by)+y+j*sh < d.bh || i+j == 0 {
				d.eachTransform(b, int(td.sub), depth+1, x+i*sw, y+j*sh, 2*xo+i, 2*yo+j, fn)
			}
		}
	}
}

// eachCopied visits the transforms of a copied block in coding order. Plane
// and position are those of the transform, in units of four samples from the
// corner of the block in that plane.
func (d *decoder) eachCopied(b *block, w4, h4 int, fn func(tx, plane, x, y int)) {
	td, ud := &txDims[b.tx], &txDims[b.uvtx]
	tw, th, uw, uh := int(td.w), int(td.h), int(ud.w), int(ud.h)
	cw4, ch4 := (w4+d.sx)>>d.sx, (h4+d.sy)>>d.sy
	for y0 := 0; y0 < h4; y0 += 16 {
		for x0 := 0; x0 < w4; x0 += 16 {
			for y := y0; y < min(h4, y0+16); y += th {
				for x := x0; x < min(w4, x0+16); x += tw {
					d.eachTransform(b, int(b.tx), 0, x, y, x/tw, y/th, func(tx, x, y int) { fn(tx, 0, x, y) })
				}
			}
			if !b.chroma {
				continue
			}
			for p := 1; p < 3; p++ {
				for y := y0 >> d.sy; y < min(ch4, (y0+16)>>d.sy); y += uh {
					for x := x0 >> d.sx; x < min(cw4, (x0+16)>>d.sx); x += uw {
						fn(int(b.uvtx), p, x, y)
					}
				}
			}
		}
	}
}

func (t *tile) copyResidual(b *block, w4, h4 int) {
	d := t.d
	dim := &blockDimensions[b.bs]
	ax, ly := t.bx-t.x0, t.by&31
	cx, cy := ax>>d.sx, ly>>d.sy
	a, l := t.above, t.left
	if b.skip {
		bw4, bh4 := int(dim[0]), int(dim[1])
		fill(a.lcoef[ax:ax+bw4], 0x40)
		fill(l.lcoef[ly:ly+bh4], 0x40)
		if b.chroma {
			for p := range 2 {
				fill(a.ccoef[p][cx:cx+(bw4+d.sx)>>d.sx], 0x40)
				fill(l.ccoef[p][cy:cy+(bh4+d.sy)>>d.sy], 0x40)
			}
		}
		return
	}
	d.eachCopied(b, w4, h4, func(tx, p, x, y int) {
		td := &txDims[tx]
		tw, th := int(td.w), int(td.h)
		if p == 0 {
			ca, cl := a.lcoef[ax+x:], l.lcoef[ly+y:]
			typ, v := t.coefs(b, tx, 0, 0, ca, cl)
			fill(ca[:min(tw, w4-x)], v)
			fill(cl[:min(th, h4-y)], v)
			for j := range th {
				fill(t.txTypes[(ly+y+j)*32+t.bx&31+x:][:tw], uint8(typ))
			}
			return
		}
		ca, cl := a.ccoef[p-1][cx+x:], l.ccoef[p-1][cy+y:]
		typ := int(t.txTypes[(ly+y<<d.sy)*32+t.bx&31+x<<d.sx])
		_, v := t.coefs(b, tx, p, typ, ca, cl)
		fill(ca[:min(tw, (w4+d.sx)>>d.sx-x)], v)
		fill(cl[:min(th, (h4+d.sy)>>d.sy-y)], v)
	})
}
