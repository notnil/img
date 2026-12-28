package av1

import (
	"math"
	"slices"

	"github.com/notnil/img/internal/diff"
)

// cell is what the search remembers of four by four samples: the choices that
// set the contexts of blocks to the right and below.
type cell struct {
	mode, uvMode uint8
	skip         uint8
	coef         [3]uint8
	txw, txh     int8
	partA, partL uint8
}

var outside = cell{coef: [3]uint8{0x40, 0x40, 0x40}, txw: -1, txh: -1}

// trial is one way of coding the luma or the chroma of a block.
type trial struct {
	cost   float32
	mode   uint8
	angle  int8
	tx     uint8
	cfl    [2]int8
	coded  bool // some transform has coefficients
	blocks []encTx
	levels []int32
}

func (t *trial) reset() {
	t.cost, t.coded, t.cfl = 0, false, [2]int8{}
	t.blocks, t.levels = t.blocks[:0], t.levels[:0]
}

type candidate struct {
	score float32
	mode  uint8
	angle int8
}

// snapshot keeps the samples and cells of a region.
type snapshot struct {
	pix   [3][64 * 64]uint16
	cells [16 * 16]cell
}

// search chooses how to code the superblocks of one row.
type search struct {
	e *encoder
	d *decoder
	r *recon
	w *writer // adapts the distributions that prices come from
	c *costs

	out    encOutput
	fwd    fwdScratch
	quant  quantScratch
	cand   []candidate
	trials [4]trial
	saved  [nBlLevels]snapshot
	coefs  []uint64

	// The best rank of the last block, for each sample and in steps of the
	// quantizer, and the value from which it is not worth pricing.
	score, maxScore float32
	quick           bool // look less hard
}

func (s *search) at(x, y int) *cell {
	if x < s.r.x0 || y < s.r.y0 {
		return &outside
	}
	return &s.e.cells[y*s.d.bw+x]
}

func (s *search) regionPlanes(x, y, size int, fn func(p, o, w, h int)) {
	d := s.d
	for p := range s.e.planes {
		sx, sy := subOf(p, d.sx), subOf(p, d.sy)
		fn(p, y*4>>sy*d.pl[p].Stride+x*4>>sx, size*4>>sx, size*4>>sy)
	}
}

func (s *search) save(k *snapshot, x, y, size int) {
	s.regionPlanes(x, y, size, func(p, o, w, h int) {
		pl := &s.d.pl[p]
		for j := range h {
			copy(k.pix[p][j*w:][:w], pl.Pix[o+j*pl.Stride:])
		}
	})
	w := min(size, s.d.bw-x)
	for j := range min(size, s.d.bh-y) {
		copy(k.cells[j*size:][:w], s.e.cells[(y+j)*s.d.bw+x:])
	}
}

func (s *search) restore(k *snapshot, x, y, size int) {
	s.regionPlanes(x, y, size, func(p, o, w, h int) {
		pl := &s.d.pl[p]
		for j := range h {
			copy(pl.Pix[o+j*pl.Stride:][:w], k.pix[p][j*w:])
		}
	})
	w := min(size, s.d.bw-x)
	for j := range min(size, s.d.bh-y) {
		copy(s.e.cells[(y+j)*s.d.bw+x:][:w], k.cells[j*size:])
	}
}

// region codes a square region in the cheapest way found and returns the cost.
// It gives up and returns infinity once the cost passes the limit.
func (s *search) region(bl, x, y int, edges uint8, limit float32) float32 {
	d := s.d
	hsz := 16 >> bl
	size := max(2*hsz, 2)
	fitsH, fitsV := d.bw > x+hsz, d.bh > y+hsz
	tr, bot := edges&hasTR, edges&hasBL
	kids := [4]uint8{hasTR | hasBL, tr, hasTR | bot, 0}
	if !fitsH && !fitsV {
		return s.region(bl+1, x, y, kids[0], limit)
	}
	ctx := s.at(x, y-1).partA>>(4-bl)&1 | s.at(x-1, y).partL>>(4-bl)&1<<1
	price := func(bp int) float32 {
		if fitsH && fitsV {
			return s.c.part[bl][ctx][bp]
		}
		return s.c.edge[b2i(fitsH)][bl][ctx][b2i(bp == partitionSplit)]
	}

	start := s.out.mark()
	best, bestBP, last := float32(math.Inf(1)), -1, -1
	var skipped bool
	var cost, whole, split float32 // of the last try, no split and a full split
	try := func(bp int) {
		if last >= 0 && last == bestBP {
			s.save(&s.saved[bl], x, y, size)
		}
		from := s.out.mark()
		j := price(bp)
		bound := min(best, limit)
		s.out.parts = append(s.out.parts, uint8(bp))
		if bp == partitionSplit && bl != bl8x8 {
			for k, e := range kids {
				if k&1 != 0 && !fitsH || k&2 != 0 && !fitsV {
					continue
				}
				at := j
				if j += s.region(bl+1, x+k&1*hsz, y+k>>1*hsz, e, bound-j); j >= bound {
					// Guess what the rest would have cost.
					cost = max(at/float32(max(k, 1)), bound-at) * 4
					break
				}
			}
		} else {
			var parts [4]part
			for _, p := range splitRegion(parts[:0], bl, bp, edges, fitsH, fitsV) {
				px, py := x+int(p.x), y+int(p.y)
				if px >= d.bw || py >= d.bh {
					continue
				}
				if j += s.leaf(int(p.bs), px, py, p.edges); j >= bound {
					break
				}
			}
			for v := y; v < min(y+size, d.bh); v++ {
				row := s.e.cells[v*d.bw+x : v*d.bw+min(x+size, d.bw)]
				for i := range row {
					row[i].partA, row[i].partL = alPartCtx[0][bl][bp], alPartCtx[1][bl][bp]
				}
			}
		}
		last = bp
		if j < bound {
			cost = j
		}
		if j >= bound {
			s.out.truncate(from)
			return
		}
		if bestBP >= 0 {
			s.out.drop(start, from)
		}
		best, bestBP = j, bp
	}
	o := &s.e.opt
	settled := false
	if fitsH && fitsV && bl >= o.largest {
		s.score, s.maxScore = 0, o.rough[bl]
		if bl == o.smallest {
			s.maxScore = float32(math.Inf(1))
		}
		try(partitionNone)
		whole = cost
		settled = s.score < o.settled[bl]
		s.maxScore = float32(math.Inf(1))
		if bestBP == partitionNone {
			skipped = s.out.blocks[len(s.out.blocks)-1].skip
		}
	}
	if bl < o.smallest || bestBP < 0 {
		if bestBP < 0 || !settled && (!skipped || best > s.c.bit*o.skipLimit) {
			try(partitionSplit)
			split = cost
		}
	}
	// Rectangles pay where neither a whole nor four quarters stand out.
	rect := !skipped && bl >= bl32x32 && max(whole, split) < best*o.rect
	s.quick = rect && o.rect < 2
	if rect || !fitsH || !fitsV {
		if fitsH {
			try(partitionH)
		}
		if fitsV {
			try(partitionV)
		}
	}
	s.quick = false
	if bestBP < 0 {
		return float32(math.Inf(1))
	}
	if last != bestBP {
		s.restore(&s.saved[bl], x, y, size)
	}
	return best
}

// contexts gathers what the coefficient coder looks at around a transform.
func (s *search) contexts(b *block, tx, p, x, y int) (skip, dc int) {
	d := s.d
	t := &txDims[tx]
	sx, sy := subOf(p, d.sx), subOf(p, d.sy)
	var a, l [16]uint8
	lx, ly := x<<sx, y<<sy
	for i := range int(t.w) {
		a[i] = 0x40
		if v := lx + i<<sx; v < d.bw {
			a[i] = s.at(v, ly-1).coef[p]
		}
	}
	for i := range int(t.h) {
		l[i] = 0x40
		if v := ly + i<<sy; v < d.bh {
			l[i] = s.at(lx-1, v).coef[p]
		}
	}
	return skipContext(t, int(b.bs), a[:], l[:], p > 0, d.sx, d.sy), dcSignContext(t, a[:], l[:])
}

// setCoef records the coefficient context of a transform.
func (s *search) setCoef(tx, p, x, y int, v uint8) {
	d := s.d
	t := &txDims[tx]
	sx, sy := subOf(p, d.sx), subOf(p, d.sy)
	for j := y << sy; j < min((y+int(t.h))<<sy, d.bh); j++ {
		row := s.e.cells[j*d.bw+x<<sx : j*d.bw+min((x+int(t.w))<<sx, d.bw)]
		for i := range row {
			row[i].coef[p] = v
		}
	}
}

func coefContext(levels []int32) uint8 {
	if len(levels) == 0 {
		return 0x40
	}
	sum := int32(0)
	for _, v := range levels {
		sum += max(v, -v)
	}
	sign := uint8(0x40)
	if levels[0] != 0 {
		sign = uint8(b2i(levels[0] > 0)) << 7
	}
	return uint8(min(sum, 63)) | sign
}

// shape describes the transforms of one plane of a block.
type shape struct {
	x, y   int // position in units of four samples
	w, h   int // visible size
	tr, bl bool
	smooth bool
}

func (s *search) shape(b *block, p int) shape {
	d := s.d
	dim := &blockDimensions[b.bs]
	v := shape{x: int(b.bx), y: int(b.by), smooth: b.smoothY}
	v.w, v.h = min(int(dim[0]), d.bw-v.x), min(int(dim[1]), d.bh-v.y)
	v.tr, v.bl = b.edges&hasTR444 != 0, b.edges&hasBL444 != 0
	if p > 0 {
		v.x, v.y = v.x>>d.sx, v.y>>d.sy
		v.w, v.h = (v.w+d.sx)>>d.sx, (v.h+d.sy)>>d.sy
		v.tr = b.edges&(hasTR420>>(d.layout-1)) != 0
		v.bl = b.edges&(hasBL420>>(d.layout-1)) != 0
		v.smooth = b.smoothC
	}
	return v
}

// predictTx predicts the transform block at (x, y) of a shape.
func (s *search) predictTx(v *shape, p, tx, mode, angle, x, y int) {
	t := &txDims[tx]
	tw, th := int(t.w), int(t.h)
	s.r.predict(p, mode, angle, v.x+x, v.y+y, tw, th,
		y == 0 && v.tr || x+tw < v.w, x == 0 && (v.bl || y+th < v.h), v.smooth)
}

// predictAll predicts a plane without looking at what the residual changes.
func (s *search) predictAll(v *shape, p, tx, mode, angle int) {
	t := &txDims[tx]
	for y := 0; y < v.h; y += int(t.h) {
		for x := 0; x < v.w; x += int(t.w) {
			s.predictTx(v, p, tx, mode, angle, x, y)
		}
	}
}

// code tries a mode with one transform size and adds its cost to t. With
// rebuild set the samples are reconstructed, which several transforms need.
func (s *search) code(t *trial, b *block, p, mode, angle, tx int, types []uint8, alpha int8, rebuild bool) {
	v := s.shape(b, p)
	d := &txDims[tx]
	pl, src := &s.d.pl[p], &s.e.src[p]
	q := &s.e.quant[p]
	ch := b2i(p > 0)
	w, h := int(d.w)*4, int(d.h)*4
	depth := s.d.s.bitDepth
	for y := 0; y < v.h; y += int(d.h) {
		for x := 0; x < v.w; x += int(d.w) {
			o := (v.y+y)*4*pl.Stride + (v.x+x)*4
			s.predictTx(&v, p, tx, mode, angle, x, y)
			if alpha != 0 {
				addAC(pl.Pix[o:], pl.Stride, s.r.ac[:], w, h, int32(alpha), int32(s.d.maxv))
			}
			skipCtx, dcCtx := s.contexts(b, tx, p, v.x+x, v.y+y)
			if s.d.h.allLossles {
				s.codeLossless(t, p, tx, skipCtx, o)
				s.setCoef(tx, p, v.x+x, v.y+y, coefContext(t.levels[len(t.levels)-int(t.blocks[len(t.blocks)-1].eob)-1:]))
				continue
			}
			energy := float32(diff.Residual(&s.fwd.res, src.Pix[o:], src.Stride, pl.Pix[o:], pl.Stride, w, h))
			at := len(t.levels)
			best := encTx{eob: -1}
			cost := float32(math.Inf(1))
			var norms [nTxTypes]float32
			least := float32(math.Inf(1))
			if len(types) > 1 {
				// Compact spectra have small sums. Price only those.
				for _, typ := range types {
					s.fwd.forward(tx, int(typ))
					norms[typ] = diff.Sum(s.fwd.co[typ][:w*h])
					least = min(least, norms[typ])
				}
			}
			for _, typ := range types {
				if len(types) == 1 {
					s.fwd.forward(tx, int(typ))
				} else if norms[typ] > least*s.e.opt.typeMargin {
					continue
				}
				extra := float32(0)
				if p == 0 && d.max < tx32x32 {
					m := mode
					if m == filterPred {
						m = int(filterModeToYMode[angle])
					}
					if d.min == tx16x16 {
						extra = s.c.type5[d.min][m][typeIndex[1][typ]]
					} else {
						extra = s.c.type7[d.min][m][typeIndex[0][typ]]
					}
				}
				eob, j := s.quant.quantize(s.fwd.co[typ][:], q, s.c, tx, ch, skipCtx, dcCtx, extra)
				if j < cost {
					cost = j
					best = encTx{eob: int16(eob), typ: typ}
					t.levels = append(t.levels[:at], s.quant.out[:eob+1]...)
				}
			}
			t.cost += energy + cost
			t.blocks = append(t.blocks, best)
			t.coded = t.coded || best.eob >= 0
			if rebuild {
				if best.eob >= 0 {
					s.coefs = q.unquantize(s.coefs[:0], t.levels[at:], tx, depth)
					addTransform(pl.Pix[o:], pl.Stride, s.coefs, tx, int(best.typ), depth, &s.r.tx)
				}
				s.setCoef(tx, p, v.x+x, v.y+y, coefContext(t.levels[at:]))
			}
		}
	}
}

// rebuild reconstructs a plane from the transforms at the front of the slices
// and returns what is left of them.
func (s *search) rebuild(b *block, p, mode, angle, tx int, alpha int8, blocks []encTx, levels []int32) ([]encTx, []int32) {
	v := s.shape(b, p)
	d := &txDims[tx]
	pl := &s.d.pl[p]
	depth := s.d.s.bitDepth
	for y := 0; y < v.h; y += int(d.h) {
		for x := 0; x < v.w; x += int(d.w) {
			o := (v.y+y)*4*pl.Stride + (v.x+x)*4
			s.predictTx(&v, p, tx, mode, angle, x, y)
			if alpha != 0 {
				addAC(pl.Pix[o:], pl.Stride, s.r.ac[:], int(d.w)*4, int(d.h)*4, int32(alpha), int32(s.d.maxv))
			}
			lv := levels[:blocks[0].eob+1]
			if len(lv) > 0 {
				s.coefs = s.e.quant[p].unquantize(s.coefs[:0], lv, tx, depth)
				addTransform(pl.Pix[o:], pl.Stride, s.coefs, tx, int(blocks[0].typ), depth, &s.r.tx)
			}
			s.setCoef(tx, p, v.x+x, v.y+y, coefContext(lv))
			blocks, levels = blocks[1:], levels[len(lv):]
		}
	}
	return blocks, levels
}

var plainTypes = []uint8{dctDct}
var losslessTypes = []uint8{whtWht}

// leaf codes one block, appends it to the output and returns its cost.
func (s *search) leaf(bs, x, y int, edges uint8) float32 {
	d, c, o := s.d, s.c, &s.e.opt
	dim := &blockDimensions[bs]
	bw4, bh4 := int(dim[0]), int(dim[1])
	b := block{bx: uint16(x), by: uint16(y), bs: uint8(bs), edges: edges}
	b.chroma = !d.s.mono && (bw4 > d.sx || x&1 != 0) && (bh4 > d.sy || y&1 != 0)
	above, left := s.at(x, y-1), s.at(x-1, y)
	b.smoothY = isSmooth(above.mode) || isSmooth(left.mode)
	b.tx, b.uvtx = maxTxfmSizeForBs[bs][0], maxTxfmSizeForBs[bs][d.layout]
	big := int(b.tx)
	lossless := d.h.allLossles
	if lossless {
		b.tx, b.uvtx = tx4x4, tx4x4
	}
	total := float32(0)

	// Luma: rank the modes by a cheap transform, then price the best ones.
	v := s.shape(&b, 0)
	pl, src := &d.pl[0], &s.e.src[0]
	at := y*4*pl.Stride + x*4
	modes := &c.kfym[intraModeContext[above.mode]][intraModeContext[left.mode]]
	angled := dim[2]+dim[3] >= 2
	price := func(mode, angle int) float32 {
		j := modes[mode]
		if angled && mode >= vertPred && mode <= vertLeftPred {
			j += c.angle[mode-vertPred][angle+3]
		}
		if mode == dcPred && max(bw4, bh4) <= 8 && d.s.filterIntra {
			j += c.useFilter[bs][0]
		}
		return j
	}
	rank := func(mode, angle int) {
		s.predictTx(&v, 0, big, mode, angle, 0, 0)
		j := float32(diff.SATD(src.Pix[at:], src.Stride, pl.Pix[at:], pl.Stride, bw4*4, bh4*4)) + price(mode, angle)*s.e.invRoot
		s.cand = append(s.cand, candidate{j, uint8(mode), int8(angle)})
	}
	s.cand = s.cand[:0]
	for _, m := range o.modes {
		rank(int(m), 0)
	}
	order := func(a, b candidate) int {
		switch {
		case a.score < b.score:
			return -1
		case a.score > b.score:
			return 1
		}
		return 0
	}
	slices.SortStableFunc(s.cand, order)
	if angled && o.angles {
		// Look around the best direction.
		for _, k := range s.cand[:3] {
			if k.mode < vertPred || k.mode > vertLeftPred {
				continue
			}
			n := len(s.cand)
			rank(int(k.mode), -2)
			rank(int(k.mode), 2)
			lo, hi := s.cand[n].score, s.cand[n+1].score
			switch {
			case lo < k.score && lo <= hi:
				rank(int(k.mode), -3)
				rank(int(k.mode), -1)
			case hi < k.score:
				rank(int(k.mode), 3)
				rank(int(k.mode), 1)
			default:
				rank(int(k.mode), -1)
				rank(int(k.mode), 1)
			}
			break
		}
		slices.SortStableFunc(s.cand, order)
	}
	filters := false
	if max(bw4, bh4) <= 8 && d.s.filterIntra && o.filters {
		filters = true
	}
	td := &txDims[big]
	sizeCtx := 0
	if left.txh >= int8(td.lh) {
		sizeCtx++
	}
	if above.txw >= int8(td.lw) {
		sizeCtx++
	}
	sizePrice := func(depth int) float32 {
		if td.max == tx4x4 || lossless {
			return 0
		}
		return c.txsz[td.max-1][sizeCtx][depth]
	}
	s.score = s.cand[0].score * s.e.quant[0].invAC / float32(bw4*bh4*16)
	if s.score > s.maxScore {
		return float32(math.Inf(1))
	}
	cur, best := &s.trials[0], &s.trials[1]
	best.cost = float32(math.Inf(1))
	keep := func() {
		if cur.cost < best.cost {
			cur, best = best, cur
		}
	}
	try := func(mode, angle, tx, depth int, types []uint8) {
		cur.reset()
		cur.mode, cur.angle, cur.tx = uint8(mode), int8(angle), uint8(tx)
		cur.cost = sizePrice(depth)
		if mode == filterPred {
			cur.cost += modes[dcPred] + c.useFilter[bs][1] + c.filter[angle]
		} else {
			cur.cost += price(mode, angle)
		}
		s.code(cur, &b, 0, mode, angle, tx, types, 0, depth > 0)
		keep()
	}
	typesFor := func(tx int) []uint8 {
		if lossless {
			return losslessTypes
		}
		if txDims[tx].max >= tx32x32 {
			return plainTypes
		}
		return o.types
	}
	lossDepth := b2i(lossless)
	full, splitTx := o.full, o.splitTx
	if s.quick {
		full, splitTx = 1, 0
	}
	for i, k := range s.cand[:min(full, len(s.cand))] {
		if i > 0 && k.score > s.cand[0].score*o.margin {
			break
		}
		try(int(k.mode), int(k.angle), int(b.tx), lossDepth, typesFor(int(b.tx)))
	}
	if filters {
		for f := range 5 {
			try(filterPred, f, int(b.tx), lossDepth, typesFor(int(b.tx)))
		}
	}
	if !lossless && td.max > tx4x4 && best.coded && td.max <= splitTx {
		tx := int(td.sub)
		mode, angle := int(best.mode), int(best.angle)
		prev := best.cost
		try(mode, angle, tx, 1, typesFor(tx))
		if td.max > tx8x8 && best.cost < prev && txDims[tx].max > tx4x4 {
			tx = int(txDims[tx].sub)
			try(mode, angle, tx, 2, typesFor(tx))
		}
	}
	b.yMode, b.yAngle, b.tx = best.mode, best.angle, best.tx
	s.rebuild(&b, 0, int(b.yMode), int(b.yAngle), int(b.tx), 0, best.blocks, best.levels)
	total += best.cost
	coded := best.coded
	s.out.tx = append(s.out.tx, best.blocks...)
	s.out.levels = append(s.out.levels, best.levels...)

	if b.chroma {
		t := s.chroma(&b, above, left)
		total += t.cost
		coded = coded || t.coded
		s.out.tx = append(s.out.tx, t.blocks...)
		s.out.levels = append(s.out.levels, t.levels...)
	}

	skipCtx := above.skip + left.skip
	b.skip = !coded
	total += c.skip[skipCtx][b2i(b.skip)]
	if b.skip {
		n := len(best.blocks)
		if b.chroma {
			n += len(s.trials[3].blocks)
		}
		s.out.tx = s.out.tx[:len(s.out.tx)-n]
	}
	s.out.blocks = append(s.out.blocks, b)

	mode := b.yMode
	if mode == filterPred {
		mode = dcPred
	}
	t := &txDims[b.tx]
	for j := y; j < min(y+bh4, d.bh); j++ {
		row := s.e.cells[j*d.bw+x : j*d.bw+min(x+bw4, d.bw)]
		for i := range row {
			k := &row[i]
			k.mode, k.skip, k.txw, k.txh = mode, uint8(b2i(b.skip)), int8(t.lw), int8(t.lh)
		}
	}
	return total
}

// chroma chooses how to code the colour of a block whose luma is done. The
// result is in trial 3.
func (s *search) chroma(b *block, above, left *cell) *trial {
	d, c, o := s.d, s.c, &s.e.opt
	dim := &blockDimensions[b.bs]
	bw4, bh4 := int(dim[0]), int(dim[1])
	cw4, ch4 := (bw4+d.sx)>>d.sx, (bh4+d.sy)>>d.sy
	x, y := int(b.bx)&^d.sx, int(b.by)&^d.sy
	b.smoothC = isSmooth(s.at(x, y-1).uvMode) || isSmooth(s.at(x-1, y).uvMode)
	allowCFL := max(bw4, bh4) <= 8
	if d.h.allLossles {
		allowCFL = cw4 == 1 && ch4 == 1
	}
	yMode := int(b.yMode)
	if yMode == filterPred {
		yMode = dcPred
	}
	prices := &c.uv[b2i(allowCFL)][yMode]
	angled := dim[2]+dim[3] >= 2
	v := s.shape(b, 1)
	tx := int(b.uvtx)
	st := d.pl[1].Stride
	at := v.y*4*st + v.x*4
	price := func(mode, angle int) float32 {
		j := prices[mode]
		if angled && mode >= vertPred && mode <= vertLeftPred {
			j += c.angle[mode-vertPred][angle+3]
		}
		return j
	}
	s.cand = s.cand[:0]
	rank := func(mode, angle int) {
		j := price(mode, angle) * s.e.invRoot
		for p := 1; p < 3; p++ {
			s.predictAll(&v, p, tx, mode, angle)
			j += float32(diff.SATD(s.e.src[p].Pix[at:], st, d.pl[p].Pix[at:], st, cw4*4, ch4*4))
		}
		s.cand = append(s.cand, candidate{j, uint8(mode), int8(angle)})
	}
	rank(dcPred, 0)
	if yMode != dcPred {
		rank(yMode, int(b.yAngle))
	}
	for _, m := range o.uvModes {
		if int(m) != yMode {
			rank(int(m), 0)
		}
	}
	slices.SortStableFunc(s.cand, func(a, b candidate) int {
		switch {
		case a.score < b.score:
			return -1
		case a.score > b.score:
			return 1
		}
		return 0
	})

	cur, best := &s.trials[2], &s.trials[3]
	best.cost = float32(math.Inf(1))
	types := losslessTypes
	try := func(mode, angle int, cfl [2]int8, extra float32) {
		cur.reset()
		cur.mode, cur.angle, cur.cfl = uint8(mode), int8(angle), cfl
		cur.cost = extra
		m := mode
		if m == cflPred {
			m = dcPred
		}
		if !d.h.allLossles {
			types = plainTypes
			if txDims[tx].max < tx32x32 {
				types = allTypes[txtpFromUvmode[mode]:][:1]
			}
		}
		for p := 1; p < 3; p++ {
			s.code(cur, b, p, m, angle, tx, types, cfl[p-1], v.w > int(txDims[tx].w) || v.h > int(txDims[tx].h) || d.h.allLossles)
		}
		if cur.cost < best.cost {
			s.trials[2], s.trials[3] = s.trials[3], s.trials[2]
		}
	}
	for i, k := range s.cand[:min(o.fullUV, len(s.cand))] {
		if i > 0 && k.score > s.cand[0].score*o.margin {
			break
		}
		try(int(k.mode), int(k.angle), [2]int8{}, price(int(k.mode), int(k.angle)))
	}
	if allowCFL {
		tw, th := int(txDims[b.tx].w), int(txDims[b.tx].h)
		right := (v.w<<d.sx + tw - 1) &^ (tw - 1) >> d.sx * 4
		bottom := (v.h<<d.sy + th - 1) &^ (th - 1) >> d.sy * 4
		s.r.lumaAC(v.x, v.y, cw4*4, ch4*4, min(right, cw4*4), min(bottom, ch4*4))
		var cfl [2]int8
		for p := 1; p < 3; p++ {
			s.predictTx(&v, p, tx, dcPred, 0, 0, 0)
			cfl[p-1] = fitCFL(s.e.src[p].Pix[at:], d.pl[p].Pix[at], st, s.r.ac[:], cw4*4, ch4*4)
		}
		if cfl != [2]int8{} {
			u, w := signOf(cfl[0]), signOf(cfl[1])
			j := prices[cflPred] + c.cflSign[u*3+w-1]
			if u != 0 {
				j += c.cflAlpha[b2i(u == 2)*3+w][abs(int(cfl[0]))-1]
			}
			if w != 0 {
				j += c.cflAlpha[b2i(w == 2)*3+u][abs(int(cfl[1]))-1]
			}
			try(cflPred, 0, cfl, j)
		}
	}
	best = &s.trials[3]
	b.uvMode, b.uvAngle, b.cfl = best.mode, best.angle, best.cfl
	mode := int(best.mode)
	if mode == cflPred {
		mode = dcPred
	}
	blocks, levels := best.blocks, best.levels
	for p := 1; p < 3; p++ {
		blocks, levels = s.rebuild(b, p, mode, int(best.angle), tx, best.cfl[p-1], blocks, levels)
	}
	for j := y; j < min(y+ch4<<d.sy, d.bh); j++ {
		row := s.e.cells[j*d.bw+x : j*d.bw+min(x+cw4<<d.sx, d.bw)]
		for i := range row {
			row[i].uvMode = best.mode
		}
	}
	return best
}

var allTypes = [nTxTypes]uint8{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}

// fitCFL returns the scale of the luma detail that comes closest to the
// source, given a flat prediction.
func fitCFL(src []uint16, dc uint16, st int, ac []int16, w, h int) int8 {
	var xy, xx int64
	for y := range h {
		row := src[y*st:][:w]
		for x, a := range ac[y*w:][:w] {
			xy += int64(a) * int64(int32(row[x])-int32(dc))
			xx += int64(a) * int64(a)
		}
	}
	if xx == 0 {
		return 0
	}
	v := float64(xy) * 64 / float64(xx)
	return int8(min(max(math.Round(v), -16), 16))
}

// codeLossless adds a four by four block that is kept exactly.
func (s *search) codeLossless(t *trial, p, tx, skipCtx, o int) {
	pl, src := &s.d.pl[p], &s.e.src[p]
	var c [16]int32
	for y := range 4 {
		for x := range 4 {
			i := o + y*pl.Stride + x
			c[y*4+x] = int32(src.Pix[i]) - int32(pl.Pix[i])
			pl.Pix[i] = src.Pix[i]
		}
	}
	forwardWalsh(&c)
	scan := scans[tx4x4]
	at := len(t.levels)
	eob := -1
	k := s.c.bit
	cost := float32(0)
	for i, rc := range scan {
		v := c[rc>>2|rc&3<<2] // the scan counts down columns
		t.levels = append(t.levels, v)
		if v != 0 {
			eob = i
			cost += float32(log2(uint32(abs(int(v)))))*2 + 2.2
		} else {
			cost += 0.7
		}
	}
	t.levels = t.levels[:at+eob+1]
	t.blocks = append(t.blocks, encTx{eob: int16(eob), typ: whtWht})
	t.coded = t.coded || eob >= 0
	t.cost += cost * k
	_ = skipCtx
}

// forwardWalsh is the inverse of addWalsh up to its scale of four.
func forwardWalsh(c *[16]int32) {
	turn := func(o, s int) {
		a, b, d, e := c[o], c[o+s], c[o+2*s], c[o+3*s]
		a += b
		e -= d
		t := (a - e) >> 1
		b = t - b
		d = t - d
		a -= d
		e += b
		c[o], c[o+s], c[o+2*s], c[o+3*s] = a, d, e, b
	}
	for i := range 4 {
		turn(i, 4)
	}
	for i := range 4 {
		turn(i*4, 1)
	}
}
