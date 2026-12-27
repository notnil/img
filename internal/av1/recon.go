package av1

// recon rebuilds the samples of the blocks of one tile row.
type recon struct {
	d *decoder
	// Tile bounds in units of four samples.
	x0, x1, y0, y1 int

	edge [2*edgeMid + 16]uint16 // samples around a block, corner at edgeMid
	turn [2*edgeMid + 16]uint16
	ac   [32 * 32]int16
	tx   txScratch
	pal  [8]uint16
}

const edgeMid = 160

// cursor walks through the parser output.
type cursor struct {
	o     *output
	tx    int
	coef  int
	color int
	index int
}

func (r *recon) block(c *cursor, b *block) {
	d := r.d
	bx, by := int(b.bx), int(b.by)
	dim := &blockDimensions[b.bs]
	bw4, bh4 := int(dim[0]), int(dim[1])
	w4, h4 := min(bw4, d.bw-bx), min(bh4, d.bh-by)
	if b.inter {
		r.copied(c, b, w4, h4)
		return
	}
	cw4, ch4 := (w4+d.sx)>>d.sx, (h4+d.sy)>>d.sy
	cbw, cbh := (bw4+d.sx)>>d.sx*4, (bh4+d.sy)>>d.sy*4
	cx, cy := bx>>d.sx, by>>d.sy

	if n := int(b.pal[0]); n > 0 {
		r.palette(0, bx*4, by*4, bw4*4, bh4*4, c.colors(n), c.indices(bw4*bh4*16))
	}
	var uvIndex []uint8
	var uvColors []uint16
	if n := int(b.pal[1]); n > 0 {
		uvColors = c.colors(2 * n)
		uvIndex = c.indices(cbw * cbh)
	}
	td, ud := &txDims[b.tx], &txDims[b.uvtx]
	tw, th, uw, uh := int(td.w), int(td.h), int(ud.w), int(ud.h)

	for y0 := 0; y0 < h4; y0 += 16 {
		yEnd := min(h4, y0+16)
		for x0 := 0; x0 < w4; x0 += 16 {
			xEnd := min(w4, x0+16)
			tr := x0+16 < w4 || y0 == 0 && b.edges&hasTR444 != 0
			bl := x0 == 0 && (y0+16 < h4 || b.edges&hasBL444 != 0)
			for y := y0; y < yEnd; y += th {
				for x := x0; x < xEnd; x += tw {
					if b.pal[0] == 0 {
						tr := y == y0 && tr || x+tw < xEnd
						bl := x == x0 && (bl || y+th < yEnd)
						r.predict(0, int(b.yMode), int(b.yAngle), bx+x, by+y, tw, th, tr, bl, b.smoothY)
					}
					if !b.skip {
						r.addResidual(c, int(b.tx), 0, bx+x, by+y)
					}
				}
			}
			if !b.chroma {
				continue
			}
			mode, angle := int(b.uvMode), int(b.uvAngle)
			if mode == cflPred {
				mode = dcPred
				if x0|y0 == 0 {
					// Luma samples beyond the last transform are replicated.
					right := (cw4<<d.sx + tw - 1) &^ (tw - 1) >> d.sx * 4
					bottom := (ch4<<d.sy + th - 1) &^ (th - 1) >> d.sy * 4
					r.lumaAC(cx, cy, cbw, cbh, min(right, cbw), min(bottom, cbh))
				}
			} else if n := int(b.pal[1]); n > 0 && x0|y0 == 0 {
				r.palette(1, cx*4, cy*4, cbw, cbh, uvColors[:n], uvIndex)
				r.palette(2, cx*4, cy*4, cbw, cbh, uvColors[n:], uvIndex)
			}
			cx0, cy0 := x0>>d.sx, y0>>d.sy
			cxEnd, cyEnd := min(cw4, (x0+16)>>d.sx), min(ch4, (y0+16)>>d.sy)
			trBit, blBit := uint8(hasTR420)>>(d.layout-1), uint8(hasBL420)>>(d.layout-1)
			tr = (x0+16)>>d.sx < cw4 || y0 == 0 && b.edges&trBit != 0
			bl = x0 == 0 && ((y0+16)>>d.sy < ch4 || b.edges&blBit != 0)
			for p := 1; p < 3; p++ {
				for y := cy0; y < cyEnd; y += uh {
					for x := cx0; x < cxEnd; x += uw {
						if b.pal[1] == 0 {
							tr := y == cy0 && tr || x+uw < cxEnd
							bl := x == cx0 && (bl || y+uh < cyEnd)
							r.predict(p, mode, angle, cx+x, cy+y, uw, uh, tr, bl, b.smoothC)
							if b.uvMode == cflPred && b.cfl[p-1] != 0 {
								pl := &d.pl[p]
								addAC(pl.Pix[(cy+y)*4*pl.Stride+(cx+x)*4:], pl.Stride, r.ac[:], uw*4, uh*4,
									int32(b.cfl[p-1]), int32(d.maxv))
							}
						}
						if !b.skip {
							r.addResidual(c, int(b.uvtx), p, cx+x, cy+y)
						}
					}
				}
			}
		}
	}
}

func (c *cursor) colors(n int) []uint16 {
	s := c.o.colors[c.color:][:n]
	c.color += n
	return s
}

func (c *cursor) indices(n int) []uint8 {
	s := c.o.index[c.index:][:n]
	c.index += n
	return s
}

func (r *recon) addResidual(c *cursor, tx, p, x4, y4 int) {
	t := &c.o.tx[c.tx]
	c.tx++
	if t.n == 0 {
		return
	}
	coefs := c.o.coef[c.coef:][:t.n]
	c.coef += int(t.n)
	pl := &r.d.pl[p]
	addTransform(pl.Pix[y4*4*pl.Stride+x4*4:], pl.Stride, coefs, tx, int(t.typ), r.d.s.bitDepth, &r.tx)
}

func (r *recon) palette(p, x, y, w, h int, colors []uint16, index []uint8) {
	copy(r.pal[:], colors)
	pl := &r.d.pl[p]
	for j := range h {
		dst := pl.Pix[(y+j)*pl.Stride+x:][:w]
		for i, v := range index[j*w:][:w] {
			dst[i] = r.pal[v&7]
		}
	}
}

// lumaAC prepares the zero-mean, subsampled luma block that chroma from luma
// prediction scales. Only w by h samples exist, the rest repeat them.
func (r *recon) lumaAC(cx, cy, bw, bh, w, h int) {
	d := r.d
	pl := &d.pl[0]
	src := pl.Pix[cy*4<<d.sy*pl.Stride+cx*4<<d.sx:]
	sum := 0
	for y := range bh {
		row := r.ac[y*bw:][:bw]
		if y >= h {
			copy(row, r.ac[(y-1)*bw:])
			continue
		}
		s := src[y<<d.sy*pl.Stride:]
		switch d.layout {
		case layout420:
			s0, s1 := s[:2*w], s[pl.Stride:][:2*w]
			for x := range row[:w] {
				row[x] = int16(s0[2*x]+s0[2*x+1]+s1[2*x]+s1[2*x+1]) << 1
			}
		case layout422:
			for x := range row[:w] {
				row[x] = int16(s[2*x]+s[2*x+1]) << 2
			}
		default:
			for x, v := range s[:w] {
				row[x] = int16(v) << 3
			}
		}
		if w < bw {
			fill(row[w:], row[w-1])
		}
	}
	ac := r.ac[:bw*bh]
	for _, v := range ac {
		sum += int(v)
	}
	n := log2(uint32(len(ac)))
	avg := int16((sum + 1<<n>>1) >> n)
	for i := range ac {
		ac[i] -= avg
	}
}

// addAC adds the scaled luma detail to a flat prediction.
func addAC(dst []uint16, stride int, ac []int16, w, h int, alpha, maxv int32) {
	dc := int32(dst[0])
	for y := range h {
		row := dst[y*stride:][:w]
		for x, a := range ac[y*w:][:w] {
			v := alpha * int32(a)
			s := v >> 31
			v = (((v^s)-s+32)>>6 ^ s) - s
			row[x] = uint16(min(max(dc+v, 0), maxv))
		}
	}
}

func (r *recon) copied(c *cursor, b *block, w4, h4 int) {
	d := r.d
	dim := &blockDimensions[b.bs]
	bx, by := int(b.bx), int(b.by)
	bw, bh := int(dim[0])*4, int(dim[1])*4
	r.copyPlane(0, bx*4, by*4, bw, bh, int(b.mv.x)*2, int(b.mv.y)*2)
	if b.chroma {
		cw, ch := max(bw>>d.sx, 4), max(bh>>d.sy, 4)
		for p := 1; p < 3; p++ {
			r.copyPlane(p, bx>>d.sx*4, by>>d.sy*4, cw, ch, int(b.mv.x)*2>>d.sx, int(b.mv.y)*2>>d.sy)
		}
	}
	if b.skip {
		return
	}
	d.eachCopied(b, w4, h4, func(tx, p, x, y int) {
		if p == 0 {
			r.addResidual(c, tx, 0, bx+x, by+y)
		} else {
			r.addResidual(c, tx, p, bx>>d.sx+x, by>>d.sy+y)
		}
	})
}

// copyPlane predicts from the same picture. The vector is in sixteenths and
// has a fraction of zero or a half.
func (r *recon) copyPlane(p, x, y, w, h, mx, my int) {
	pl := &r.d.pl[p]
	sx, sy := x+mx>>4, y+my>>4
	fx, fy := mx>>3&1, my>>3&1
	maxX, maxY := r.d.bw*4-1, r.d.bh*4-1
	if p > 0 {
		maxX, maxY = maxX>>r.d.sx, maxY>>r.d.sy
	}
	at := func(x, y int) int {
		return int(pl.Pix[min(max(y, 0), maxY)*pl.Stride+min(max(x, 0), maxX)])
	}
	if fx|fy == 0 && sx >= 0 && sy >= 0 && sx+w <= maxX+1 && sy+h <= maxY+1 {
		for j := range h {
			copy(pl.Pix[(y+j)*pl.Stride+x:][:w], pl.Pix[(sy+j)*pl.Stride+sx:])
		}
		return
	}
	for j := range h {
		dst := pl.Pix[(y+j)*pl.Stride+x:][:w]
		for i := range dst {
			a, b := at(sx+i, sy+j), at(sx+i+fx, sy+j)
			c, e := at(sx+i, sy+j+fy), at(sx+i+fx, sy+j+fy)
			dst[i] = uint16((a + b + c + e + 2) >> 2)
		}
	}
}
