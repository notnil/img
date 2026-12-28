package av1

import (
	"math/bits"

	"github.com/notnil/img/internal/mem"
)

// encTx is a quantized transform block.
type encTx struct {
	eob int16 // scan position of the last coefficient, -1 if there is none
	typ uint8
}

// encOutput is a run of coded blocks in coding order.
type encOutput struct {
	parts  []uint8 // partitions of the regions that signal one
	blocks []block
	tx     []encTx
	levels []int32 // eob+1 signed levels in scan order for each transform
}

func (o *encOutput) reset() {
	o.parts, o.blocks, o.tx, o.levels = o.parts[:0], o.blocks[:0], o.tx[:0], o.levels[:0]
}

// Decisions wait for the filters to be chosen, in recycled memory.
var (
	blockPool mem.Pool[block]
	encTxPool mem.Pool[encTx]
	cellPool  mem.Pool[cell]
)

// keep returns a copy that takes no more room than it needs.
func (o *encOutput) keep() (c encOutput) {
	c.parts = mem.Bytes.Get(len(o.parts))
	copy(c.parts, o.parts)
	c.blocks = blockPool.Get(len(o.blocks))
	copy(c.blocks, o.blocks)
	c.tx = encTxPool.Get(len(o.tx))
	copy(c.tx, o.tx)
	c.levels = mem.Int32.Get(len(o.levels))
	copy(c.levels, o.levels)
	return c
}

func (o *encOutput) release() {
	mem.Bytes.Put(o.parts)
	blockPool.Put(o.blocks)
	encTxPool.Put(o.tx)
	mem.Int32.Put(o.levels)
	*o = encOutput{}
}

type encMark struct{ parts, blocks, tx, levels int }

func (o *encOutput) mark() encMark {
	return encMark{len(o.parts), len(o.blocks), len(o.tx), len(o.levels)}
}

func (o *encOutput) truncate(m encMark) {
	o.parts, o.blocks = o.parts[:m.parts], o.blocks[:m.blocks]
	o.tx, o.levels = o.tx[:m.tx], o.levels[:m.levels]
}

// drop removes what lies between a and b.
func (o *encOutput) drop(a, b encMark) {
	o.parts = append(o.parts[:a.parts], o.parts[b.parts:]...)
	o.blocks = append(o.blocks[:a.blocks], o.blocks[b.blocks:]...)
	o.tx = append(o.tx[:a.tx], o.tx[b.tx:]...)
	o.levels = append(o.levels[:a.levels], o.levels[b.levels:]...)
}

// writer codes blocks. It keeps the contexts the way the parser does.
type writer struct {
	d              *decoder
	sym            symEncoder
	cdf            *cdfs
	x0, x1, y0, y1 int
	bx, by         int
	above, left    *edgeState
	levels         [34 * 34]uint8
	cdef           int8 // filter index to send for the superblock, -1 once sent
	mark           bool // record transform edges and coded blocks

	in *encOutput
	at encMark
}

func (t *writer) startRow(by int) {
	t.left.reset()
	t.by = by
}

// superblock codes the next superblock of the input.
func (t *writer) superblock(x, y int, cdef int8) {
	t.bx, t.by, t.cdef = x, y, cdef
	t.region(bl64x64)
}

func partitionP(cdf *[16]uint16, fitsH bool, bl int) uint32 {
	var p uint32
	if fitsH {
		p = uint32(cdf[partitionV-1]) - uint32(cdf[partitionTTopSplit]) + uint32(cdf[partitionTLeftSplit-1])
		if bl != bl128x128 {
			p += uint32(cdf[partitionV4-1]) - uint32(cdf[partitionTRightSplit])
		}
		return p
	}
	p = uint32(cdf[partitionH-1]) - uint32(cdf[partitionH]) +
		uint32(cdf[partitionSplit-1]) - uint32(cdf[partitionTLeftSplit])
	if bl != bl128x128 {
		p += uint32(cdf[partitionH4-1]) - uint32(cdf[partitionH4])
	}
	return p
}

func (t *writer) region(bl int) {
	d := t.d
	hsz := 16 >> bl
	fitsH, fitsV := d.bw > t.bx+hsz, d.bh > t.by+hsz
	if !fitsH && !fitsV {
		t.region(bl + 1)
		return
	}
	i, j := (t.bx-t.x0)>>1, (t.by&31)>>1
	ctx := t.above.part[i]>>(4-bl)&1 | t.left.part[j]>>(4-bl)&1<<1
	cdf := &t.cdf.m.partition[bl][ctx]
	bp := int(t.in.parts[t.at.parts])
	t.at.parts++
	if fitsH && fitsV {
		t.sym.symbol(cdf[:], int(partitionTypeCount[bl]), bp)
	} else {
		t.sym.boolP(partitionP(cdf, fitsH, bl), bp == partitionSplit)
	}
	x, y := t.bx, t.by
	if bp == partitionSplit && bl != bl8x8 {
		for k := range 4 {
			if k&1 != 0 && !fitsH || k&2 != 0 && !fitsV {
				continue
			}
			t.bx, t.by = x+k&1*hsz, y+k>>1*hsz
			t.region(bl + 1)
		}
		t.bx, t.by = x, y
		return
	}
	var parts [4]part
	for _, p := range splitRegion(parts[:0], bl, bp, 0, fitsH, fitsV) {
		if x+int(p.x) < d.bw && y+int(p.y) < d.bh {
			t.bx, t.by = x+int(p.x), y+int(p.y)
			t.block(&t.in.blocks[t.at.blocks])
			t.at.blocks++
		}
	}
	t.bx, t.by = x, y
	fill(t.above.part[i:i+max(hsz, 1)], alPartCtx[0][bl][bp])
	fill(t.left.part[j:j+max(hsz, 1)], alPartCtx[1][bl][bp])
}

// part is a block within a region: its offset, size and edge flags.
type part struct{ x, y, bs, edges uint8 }

// splitRegion lists the blocks of a partition, but for a split into regions.
func splitRegion(out []part, bl, bp int, edges uint8, fitsH, fitsV bool) []part {
	h := uint8(16 >> bl)
	tr, bot := edges&hasTR, edges&hasBL
	b0, b1 := blockSizes[bl][bp][0], blockSizes[bl][bp][1]
	h0, h1 := edges|hasBL, bot
	v0, v1 := edges|hasTR, tr
	if bl == bl8x8 {
		h1 = edges & (hasBL | hasTR420)
		v1 = edges & (hasTR | hasBL420 | hasBL422)
	}
	switch bp {
	case partitionNone:
		return append(out, part{0, 0, b0, edges})
	case partitionH:
		out = append(out, part{0, 0, b0, h0})
		if fitsV {
			out = append(out, part{0, h, b0, h1})
		}
	case partitionV:
		out = append(out, part{0, 0, b0, v0})
		if fitsH {
			out = append(out, part{h, 0, b0, v1})
		}
	case partitionSplit:
		return append(out, part{0, 0, bs4x4, hasTR | hasBL}, part{1, 0, bs4x4, tr | hasBL422},
			part{0, 1, bs4x4, edges | hasTR444}, part{1, 1, bs4x4, edges & (hasTR420 | hasBL420 | hasBL422)})
	case partitionTTopSplit:
		return append(out, part{0, 0, b0, hasTR | hasBL}, part{h, 0, b0, v1}, part{0, h, b1, h1})
	case partitionTBottomSplit:
		return append(out, part{0, 0, b0, h0}, part{0, h, b1, v0}, part{h, h, b1, 0})
	case partitionTLeftSplit:
		return append(out, part{0, 0, b0, hasTR | hasBL}, part{0, h, b0, h1}, part{h, 0, b1, v1})
	case partitionTRightSplit:
		return append(out, part{0, 0, b0, v0}, part{h, 0, b1, h0}, part{h, h, b1, 0})
	case partitionH4:
		mid := uint8(hasBL)
		if bl == bl16x16 {
			mid |= edges & hasTR420
		}
		return append(out, part{0, 0, b0, h0}, part{0, h / 2, b0, mid}, part{0, h, b0, hasBL}, part{0, h * 3 / 2, b0, h1})
	case partitionV4:
		mid := uint8(hasTR)
		if bl == bl16x16 {
			mid |= edges & (hasBL420 | hasBL422)
		}
		return append(out, part{0, 0, b0, v0}, part{h / 2, 0, b0, mid}, part{h, 0, b0, hasTR}, part{h * 3 / 2, 0, b0, v1})
	}
	return out
}

func (t *writer) block(b *block) {
	d, h, s := t.d, t.d.h, &t.sym
	m := &t.cdf.m
	bs := int(b.bs)
	dim := &blockDimensions[bs]
	bw4, bh4 := int(dim[0]), int(dim[1])
	w4, h4 := min(bw4, d.bw-t.bx), min(bh4, d.bh-t.by)
	ax, ly := t.bx-t.x0, t.by&31
	a, l := t.above, t.left

	s.bool(&m.skip[a.skip[ax]+l.skip[ly]], b.skip)
	if !b.skip {
		if t.cdef >= 0 {
			s.bits(int(t.cdef), h.cdefBits)
			t.cdef = -1
		}
		if t.mark {
			for y := t.by >> 1; y < (t.by+h4+1)>>1; y++ {
				fill(d.coded[y*d.bw>>1+t.bx>>1:][:(w4+t.bx&1+1)>>1], true)
			}
		}
	}

	cx, cy := ax>>d.sx, ly>>d.sy
	cw4, ch4 := (bw4+d.sx)>>d.sx, (bh4+d.sy)>>d.sy
	mode := int(b.yMode)
	if mode == filterPred {
		mode = dcPred
	}
	s.symbol(t.cdf.kfym[intraModeContext[a.mode[ax]]][intraModeContext[l.mode[ly]]][:], nIntraPredModes-1, mode)
	angled := dim[2]+dim[3] >= 2
	if angled && mode >= vertPred && mode <= vertLeftPred {
		s.symbol(m.angleDelta[mode-vertPred][:], 6, int(b.yAngle)+3)
	}
	if b.chroma {
		cfl := max(bw4, bh4) <= 8
		if h.allLossles {
			cfl = cw4 == 1 && ch4 == 1
		}
		uv := int(b.uvMode)
		s.symbol(m.uvMode[b2i(cfl)][mode][:], nUvIntraPredModes-2+b2i(cfl), uv)
		if uv == cflPred {
			u, v := signOf(b.cfl[0]), signOf(b.cfl[1])
			s.symbol(m.cflSign[:], 7, u*3+v-1)
			if u != 0 {
				s.symbol(m.cflAlpha[b2i(u == 2)*3+v][:], 15, abs(int(b.cfl[0]))-1)
			}
			if v != 0 {
				s.symbol(m.cflAlpha[b2i(v == 2)*3+u][:], 15, abs(int(b.cfl[1]))-1)
			}
		} else if angled && uv >= vertPred && uv <= vertLeftPred {
			s.symbol(m.angleDelta[uv-vertPred][:], 6, int(b.uvAngle)+3)
		}
	}
	if mode == dcPred && b.pal[0] == 0 && max(bw4, bh4) <= 8 && d.s.filterIntra {
		on := b.yMode == filterPred
		s.bool(&m.useFilterIntra[bs], on)
		if on {
			s.symbol(m.filterIntra[:], 4, int(b.yAngle))
		}
	}
	if !h.allLossles {
		big := int(maxTxfmSizeForBs[bs][0])
		if td := &txDims[big]; h.txSwitchable && td.max > tx4x4 {
			c := b2i(l.txIntra[ly] >= int8(td.lh)) + b2i(a.txIntra[ax] >= int8(td.lw))
			n := 0
			for tx := big; tx != int(b.tx); tx = int(txDims[tx].sub) {
				n++
			}
			s.symbol(m.txsz[td.max-1][c][:], min(int(td.max), 2), n)
		}
	}
	t.residual(b, w4, h4)
	if t.mark && d.lf[0] != nil {
		d.markEdges(b, w4, h4)
	}

	td := &txDims[b.tx]
	fill(a.skip[ax:ax+bw4], uint8(b2i(b.skip)))
	fill(l.skip[ly:ly+bh4], uint8(b2i(b.skip)))
	fill(a.txIntra[ax:ax+bw4], int8(td.lw))
	fill(l.txIntra[ly:ly+bh4], int8(td.lh))
	fill(a.mode[ax:ax+bw4], uint8(mode))
	fill(l.mode[ly:ly+bh4], uint8(mode))
	if b.chroma {
		fill(a.uvMode[cx:cx+cw4], b.uvMode)
		fill(l.uvMode[cy:cy+ch4], b.uvMode)
	}
}

// signOf codes a sign as chroma from luma does.
func signOf(v int8) int {
	switch {
	case v == 0:
		return 0
	case v < 0:
		return 1
	}
	return 2
}

func (t *writer) residual(b *block, w4, h4 int) {
	d := t.d
	dim := &blockDimensions[b.bs]
	bw4, bh4 := int(dim[0]), int(dim[1])
	ax, ly := t.bx-t.x0, t.by&31
	cx, cy := ax>>d.sx, ly>>d.sy
	a, l := t.above, t.left
	planes := 1
	if b.chroma {
		planes = 3
	}
	for p := range planes {
		ca, cl, tx := a.lcoef[ax:ax+bw4], l.lcoef[ly:ly+bh4], int(b.tx)
		pw, ph := w4, h4
		if p > 0 {
			ca = a.ccoef[p-1][cx : cx+(bw4+d.sx)>>d.sx]
			cl = l.ccoef[p-1][cy : cy+(bh4+d.sy)>>d.sy]
			pw, ph, tx = (w4+d.sx)>>d.sx, (h4+d.sy)>>d.sy, int(b.uvtx)
		}
		if b.skip {
			fill(ca, 0x40)
			fill(cl, 0x40)
			continue
		}
		td := &txDims[tx]
		tw, th := int(td.w), int(td.h)
		for y := 0; y < ph; y += th {
			for x := 0; x < pw; x += tw {
				q := &t.in.tx[t.at.tx]
				t.at.tx++
				lv := t.in.levels[t.at.levels:][:q.eob+1]
				t.at.levels += len(lv)
				v := t.coefs(b, tx, p, q, lv, ca[x:], cl[y:])
				fill(ca[x:min(x+tw, pw)], v)
				fill(cl[y:min(y+th, ph)], v)
			}
		}
	}
}

func (t *writer) coefs(b *block, tx, plane int, q *encTx, lv []int32, a, l []uint8) uint8 {
	d := &txDims[tx]
	s, c := &t.sym, &t.cdf.coef
	ch := b2i(plane > 0)
	skip := &c.skip[d.ctx][skipContext(d, int(b.bs), a, l, plane > 0, t.d.sx, t.d.sy)]
	if q.eob < 0 {
		s.bool(skip, true)
		return 0x40
	}
	s.bool(skip, false)
	if plane == 0 && !t.d.h.allLossles && d.max < tx32x32 {
		mode := b.yMode
		if mode == filterPred {
			mode = filterModeToYMode[b.yAngle]
		}
		if d.min == tx16x16 {
			s.symbol(t.cdf.m.txtpIntra2[d.min][mode][:], 4, int(typeIndex[1][q.typ]))
		} else {
			s.symbol(t.cdf.m.txtpIntra1[d.min][mode][:], 6, int(typeIndex[0][q.typ]))
		}
	}
	lw, lh := min(int(d.lw), 3), min(int(d.lh), 3)
	size := lw + lh
	eob := int(q.eob)
	bin := eob
	if eob > 1 {
		bin = bits.Len(uint(eob))
	}
	s.symbol(eobCDF(c, size, ch), size+4, bin)
	if eob > 1 {
		n := bin - 2
		s.bool(&c.eobHiBit[d.ctx][ch][n], eob>>n&1 != 0)
		s.bits(eob&(1<<n-1), n)
	}

	lo, hi := &c.baseTok[d.ctx][ch], &c.brTok[min(d.ctx, 3)][ch]
	shift := lh + 2
	stride := 1 << shift
	mask := stride - 1
	scan, off := scans[tx], loCtxOff[tx]
	w := t.levels[:]
	clear(w[:min(len(scan)+2*stride+2, len(w))])
	for i := eob; i >= 0; i-- {
		rc := int(scan[i])
		tok := int(min(abs(int(lv[i])), 15))
		p := w[rc : rc+2*stride+1]
		mag := uint(p[1]) + uint(p[stride]) + uint(p[stride+1])
		base := min(tok, 3)
		switch {
		case i == eob:
			ctx := 0
			if i > 0 {
				ctx = 1 + b2i(eob > 2<<size) + b2i(eob > 4<<size)
			}
			s.symbol(c.eobBaseTok[d.ctx][ch][ctx][:], 2, base-1)
		case i > 0:
			s.symbol4(&lo[uint(off[i])+min((mag+uint(p[2])+uint(p[2*stride])+64)>>7, 4)], base)
		default:
			s.symbol4(&lo[0], base)
		}
		if tok >= 3 {
			mag = min((mag&63+1)>>1, 6)
			if i > 0 {
				if rc>>shift|rc&mask > 1 {
					mag += 14
				} else {
					mag += 7
				}
			}
			s.high(&hi[mag], tok)
		}
		w[rc] = uint8(tok + base<<6)
	}

	sum, sign := 0, uint8(0x40)
	for i, v := range lv {
		if v == 0 {
			continue
		}
		u := abs(int(v))
		if i == 0 {
			s.bool(&c.dcSign[ch][dcSignContext(d, a, l)], v < 0)
			sign = uint8(b2i(v > 0)) << 7
		} else {
			s.bit(v < 0)
		}
		if u >= 15 {
			s.golomb(u - 15)
		}
		sum += u
	}
	return uint8(min(sum, 63)) | sign
}

func eobCDF(c *coefCDF, size, ch int) []uint16 {
	switch size {
	case 0:
		return c.eobBin16[ch][0][:]
	case 1:
		return c.eobBin32[ch][0][:]
	case 2:
		return c.eobBin64[ch][0][:]
	case 3:
		return c.eobBin128[ch][0][:]
	case 4:
		return c.eobBin256[ch][0][:]
	case 5:
		return c.eobBin512[ch][:]
	}
	return c.eobBin1024[ch][:]
}

// typeIndex inverts txTypesPerSet for the two sets of intra blocks.
var typeIndex = func() (t [2][nTxTypes]uint8) {
	for i := range 5 {
		t[1][txTypesPerSet[i]] = uint8(i)
	}
	for i := range 7 {
		t[0][txTypesPerSet[5+i]] = uint8(i)
	}
	return
}()
