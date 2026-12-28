package hevc

import "sync"

const (
	modePlanar = 0
	modeDC     = 1
	modeHor    = 10
	modeVer    = 26
)

// worker decodes substreams.
type worker struct {
	arith
	*picture
	seg  *segment
	rice [4]uint8 // statistics of the coefficient sizes

	// Contexts at the end of the last slice segment.
	savedCtx  contexts
	savedRice [4]uint8

	ctbX, ctbY int  // position of the coding tree block in samples
	left, up   bool // whether the neighbouring coding tree blocks can be used
	upLeft     bool
	upRight    bool

	lumaQP     int // of the current coding unit
	predQP     int
	lastQP     int // of the coding unit before
	deltaCoded bool
	adjCoded   bool
	adj        [3]int
	bypassed   bool // the coding unit skips transform and quantization
	chromaMode [4]uint8
	derived    [4]bool // the chroma mode is that of luma

	edges  edges
	coefs  [32 * 32]int32
	block  residual
	luma   [32 * 32]int32 // luma residual for cross component prediction
	inputs lanesBuf
}

// Workers are large, so they serve one picture after another.
var workers sync.Pool

func newWorker(p *picture) *worker {
	w, _ := workers.Get().(*worker)
	if w == nil {
		w = new(worker)
	}
	w.picture = p
	return w
}

func (w *worker) release() {
	w.arith = arith{}
	w.picture, w.seg = nil, nil
	w.bypassed, w.deltaCoded, w.adjCoded, w.adj = false, false, false, [3]int{}
	workers.Put(w)
}

// span decodes one substream.
func (w *worker) span(sp span) bool {
	w.seg = sp.seg
	w.start(sp.data, 0)
	h, p := sp.seg.sliceHeader, w.pps
	first := sp.from == sp.seg.addr // of the segment
	var row, col, above int
	if w.rows != nil {
		row, col = w.row(sp.from)
		above = row - (len(p.colBd) - 1)
	}
	switch {
	case !first || sp.from == 0 || w.boundary(sp.from):
		w.ctx.init(h.qp)
		w.rice = [4]uint8{}
		w.lumaQP, w.lastQP = h.qp, h.qp
		if w.rows != nil {
			x, y := w.locate(sp.from)
			// The contexts carry on from the second block of the row above.
			if y > p.rowBd[rowOf(p.rowBd, y)] && x == p.colBd[col] {
				w.rows[above].wait(min(2, p.colBd[col+1]-x))
				if x+1 < p.colBd[col+1] && w.sameSlice(sp.from, (y-1)*w.ctbW+x+1) {
					w.ctx, w.rice = w.rows[above].ctx, w.rows[above].rice
				}
			}
		}
		if first && sp.seg.dependent {
			break
		}
		if first {
			w.adj = [3]int{}
		}
	case sp.seg.dependent:
		w.ctx, w.rice = w.savedCtx, w.savedRice
	default:
		w.ctx.init(h.qp)
		w.rice = [4]uint8{}
		w.lumaQP, w.lastQP = h.qp, h.qp
		w.adj = [3]int{}
	}
	ready := 0
	for ts := sp.from; ts < sp.to; ts++ {
		x, y := w.locate(ts)
		if w.rows != nil {
			if need := min(x+2, p.colBd[col+1]) - p.colBd[col]; y > p.rowBd[rowOf(p.rowBd, y)] && ready < need {
				ready = w.rows[above].wait(need)
			}
		}
		if !w.treeBlock(ts, x, y) || w.overrun() {
			return false
		}
		if w.rows != nil {
			done := x + 1 - p.colBd[col]
			if done == 2 {
				w.rows[row].ctx, w.rows[row].rice = w.ctx, w.rice
			}
			w.rows[row].advance(done)
		}
		if end := w.terminate(); end != (ts+1 == sp.seg.end) {
			return false
		}
	}
	if sp.to < sp.seg.end {
		return w.terminate()
	}
	w.savedCtx, w.savedRice = w.ctx, w.rice
	return true
}

// locate turns an address in tile order into coordinates in blocks.
func (p *picture) locate(ts int) (x, y int) {
	rs := int(p.pps.toRast[ts])
	return rs % p.ctbW, rs / p.ctbW
}

func rowOf(bounds []int, v int) int {
	i := 0
	for bounds[i+1] <= v {
		i++
	}
	return i
}

// sameSlice reports whether the block at raster address rs belongs to the
// slice and tile of the one at ts.
func (p *picture) sameSlice(ts, rs int) bool {
	cur := p.pps.toRast[ts]
	return p.slices[rs] == p.slices[cur] && p.pps.tileOf[rs] == p.pps.tileOf[cur]
}

func (w *worker) treeBlock(ts, x, y int) bool {
	rs := y*w.ctbW + x
	w.ctbX, w.ctbY = x<<w.ctb, y<<w.ctb
	w.left = x > 0 && w.sameSlice(ts, rs-1)
	w.up = y > 0 && w.sameSlice(ts, rs-w.ctbW)
	w.upLeft = x > 0 && y > 0 && w.sameSlice(ts, rs-w.ctbW-1)
	w.upRight = y > 0 && x+1 < w.ctbW && w.sameSlice(ts, rs-w.ctbW+1)
	h := w.seg.sliceHeader
	if h.sao[0] || h.sao[1] {
		w.readSao(rs)
	}
	return w.quadtree(w.ctbX, w.ctbY, w.ctb, 0)
}

// usable reports whether the 4x4 block at luma position (nx, ny) has been
// decoded before the one at (x, y) and may be used to predict it. ny is at
// most the last line of the coding tree block.
func (w *worker) usable(x, y, nx, ny int) bool {
	size := 1 << w.ctb
	if nx < 0 || ny < 0 || nx >= w.w || ny >= w.h {
		return false
	}
	dx, dy := nx-w.ctbX, ny-w.ctbY
	switch {
	case dy >= size:
		return false
	case dy < 0:
		if dx < 0 {
			return w.upLeft
		}
		if dx >= size {
			return w.upRight
		}
		return w.up
	case dx < 0:
		return w.left
	case dx >= size:
		return false
	}
	return zorder[dy>>2][dx>>2] < zorder[(y-w.ctbY)>>2][(x-w.ctbX)>>2]
}

// zorder numbers the 4x4 blocks of a coding tree block.
var zorder = func() (t [16][16]uint8) {
	for y := range 16 {
		for x := range 16 {
			for b := range 4 {
				t[y][x] |= uint8(x>>b&1<<(2*b) | y>>b&1<<(2*b+1))
			}
		}
	}
	return t
}()

func (w *worker) quadtree(x, y, lg, depth int) bool {
	size := 1 << lg
	split := lg > w.minCb
	if split && x+size <= w.w && y+size <= w.h {
		ctx := ctxSplit
		at := y>>3*w.w8 + x>>3
		if (x > w.ctbX || w.left) && int(w.depth[at-1]) > depth {
			ctx++
		}
		if (y > w.ctbY || w.up) && int(w.depth[at-w.w8]) > depth {
			ctx++
		}
		split = w.bin(ctx) != 0
	}
	if w.pps.cuDelta && lg >= w.ctb-w.pps.deltaDepth {
		w.deltaCoded = false
		a, b := w.lastQP, w.lastQP
		at := y>>3*w.w8 + x>>3
		if x > w.ctbX {
			a = int(w.qp[at-1])
		}
		if y > w.ctbY {
			b = int(w.qp[at-w.w8])
		}
		w.predQP = (a + b + 1) >> 1
		w.lumaQP = w.predQP
	}
	if w.seg.chromaAdj && lg >= w.ctb-w.pps.chromaDepth {
		w.adjCoded = false
	}
	if !split {
		return w.codingUnit(x, y, lg, depth)
	}
	half := size >> 1
	for i := range 4 {
		cx, cy := x+i&1*half, y+i>>1*half
		if cx < w.w && cy < w.h && !w.quadtree(cx, cy, lg-1, depth+1) {
			return false
		}
	}
	return true
}

func fill[T any](p []T, stride, x, y, w, h int, v T) {
	for j := range h {
		row := p[(y+j)*stride+x:][:w]
		for i := range row {
			row[i] = v
		}
	}
}

func (w *worker) codingUnit(x, y, lg, depth int) bool {
	size := 1 << lg
	fill(w.depth, w.w8, x>>3, y>>3, size>>3, size>>3, uint8(depth))
	w.bypassed = w.pps.bypass && w.bin(ctxBypass) != 0
	split := lg == w.minCb && w.bin(ctxPart) == 0
	ok := false
	untouched := w.bypassed
	if !split && w.pcm && lg >= w.pcmMin && lg <= w.pcmMax && w.terminate() {
		untouched = untouched || w.pcmNoFilter
		fill(w.mode, w.w4, x>>2, y>>2, size>>2, size>>2, modeDC)
		w.edge(x, y, size)
		ok = w.raw(x, y, lg)
	} else {
		w.modes(x, y, lg, split)
		ok = w.transformTree(x, y, x, y, lg, 0, 0, split, [2]uint8{3, 3})
	}
	if untouched {
		for j := range size >> 2 {
			row := w.flags[(y>>2+j)*w.w4+x>>2:][:size>>2]
			for i := range row {
				row[i] |= noFilter
			}
		}
	}
	fill(w.qp, w.w8, x>>3, y>>3, size>>3, size>>3, int8(w.lumaQP))
	w.lastQP = w.lumaQP
	return ok
}

// modes reads the prediction modes of a coding unit.
func (w *worker) modes(x, y, lg int, split bool) {
	parts, size := 1, 1<<lg
	if split {
		parts, size = 4, size>>1
	}
	var given [4]bool
	for i := range parts {
		given[i] = w.bin(ctxPrevIntra) != 0
	}
	var luma [4]int
	for i := range parts {
		px, py := x+i&1*size, y+i>>1*size
		at := py>>2*w.w4 + px>>2
		a, b := modeDC, modeDC
		if px > w.ctbX || w.left {
			a = int(w.mode[at-1])
		}
		if py > w.ctbY { // the row above does not count
			b = int(w.mode[at-w.w4])
		}
		cand := candidates(a, b)
		m := 0
		if given[i] {
			if w.bypass() != 0 {
				m = 1 + int(w.bypass())
			}
			m = cand[m]
		} else {
			m = unlisted(cand, int(w.bypassBits(5)))
		}
		luma[i] = m
		fill(w.mode, w.w4, px>>2, py>>2, size>>2, size>>2, uint8(m))
	}
	if w.arrayType() == 0 {
		return
	}
	if w.chroma != 3 {
		parts = 1
	}
	for i := range parts {
		m := luma[i]
		if w.derived[i] = w.bin(ctxChroma) == 0; !w.derived[i] {
			if c := chromaModes[w.bypassBits(2)]; c == m {
				m = 34
			} else {
				m = c
			}
		}
		if w.chroma == 2 {
			m = int(mode422[m])
		}
		w.chromaMode[i] = uint8(m)
	}
	if parts == 1 {
		for i := 1; i < 4; i++ {
			w.chromaMode[i], w.derived[i] = w.chromaMode[0], w.derived[0]
		}
	}
}

var chromaModes = [4]int{modePlanar, modeVer, modeHor, modeDC}

// candidates are the likely modes of a block between neighbours with modes a
// and b.
func candidates(a, b int) [3]int {
	if a == b {
		if a < 2 {
			return [3]int{modePlanar, modeDC, modeVer}
		}
		return [3]int{a, 2 + (a+29)&31, 2 + (a-1)&31}
	}
	switch {
	case a != modePlanar && b != modePlanar:
		return [3]int{a, b, modePlanar}
	case a != modeDC && b != modeDC:
		return [3]int{a, b, modeDC}
	}
	return [3]int{a, b, modeVer}
}

// unlisted returns mode number i of those that are not candidates.
func unlisted(c [3]int, i int) int {
	if c[0] > c[1] {
		c[0], c[1] = c[1], c[0]
	}
	if c[0] > c[2] {
		c[0], c[2] = c[2], c[0]
	}
	if c[1] > c[2] {
		c[1], c[2] = c[2], c[1]
	}
	for _, v := range c {
		if i >= v {
			i++
		}
	}
	return i
}

// raw reads a coding unit of plain samples.
func (w *worker) raw(x, y, lg int) bool {
	at := w.bytePos()
	if at >= len(w.data) {
		return false
	}
	r := bitReader{b: w.data[at:]}
	for c := range w.frame.Count() {
		sx, sy, depth, full := 0, 0, w.pcmDepthY, w.depthY
		if c > 0 {
			sx, sy, depth, full = w.subX, w.subY, w.pcmDepthC, w.depthC
		}
		pl := &w.frame.Planes[c]
		for j := range 1 << lg >> sy {
			row := pl.Pix[(y>>sy+j)*pl.Stride+x>>sx:][:1<<lg>>sx]
			for i := range row {
				row[i] = uint16(r.bits(depth) << (full - depth))
			}
		}
	}
	w.start(w.data, at+(r.pos+7)>>3)
	return !r.over
}

// edge marks the outline of a block for the deblocking filter.
func (w *worker) edge(x, y, size int) {
	h := w.seg.sliceHeader
	if h.noDeblock {
		return
	}
	at, n := y>>2*w.w4+x>>2, size>>2
	if x&7 == 0 && x > 0 && (x > w.ctbX || w.crossing(y>>w.ctb*w.ctbW+x>>w.ctb, -1)) {
		for i := range n {
			w.flags[at+i*w.w4] |= edgeV
		}
	}
	if y&7 == 0 && y > 0 && (y > w.ctbY || w.crossing(y>>w.ctb*w.ctbW+x>>w.ctb, -w.ctbW)) {
		row := w.flags[at:][:n]
		for i := range row {
			row[i] |= edgeH
		}
	}
}

// crossing reports whether the deblocking filter works across the edge of the
// coding tree block at rs with an earlier one.
func (p *picture) crossing(rs, d int) bool {
	a, b := p.slices[rs], p.slices[rs+d]
	if a != b && b != nil {
		// The later of the two slices decides.
		late := a
		if b.start > a.start {
			late = b
		}
		if !late.across {
			return false
		}
	}
	return p.pps.acrossTiles || p.pps.tileOf[rs] == p.pps.tileOf[rs+d]
}

// transformTree decodes the residual quadtree below (x, y). The bits of cbf
// tell which chroma blocks of the parent have coefficients.
func (w *worker) transformTree(x, y, bx, by, lg, depth, idx int, parts bool, cbf [2]uint8) bool {
	limit := w.maxDepthIntra
	if parts {
		limit++
	}
	var split bool
	switch {
	case lg > w.maxTb, parts && depth == 0:
		split = true
	case lg > w.minTb && depth < limit:
		split = w.bin(ctxSplitTx+5-lg) != 0
	}
	kind := w.arrayType()
	if kind == 0 {
		cbf = [2]uint8{}
	} else if lg > 2 || kind == 3 {
		for c := range cbf {
			if cbf[c] == 0 {
				continue
			}
			v := uint8(w.bin(ctxCbfChroma + depth))
			if kind == 2 && (!split || lg == 3) {
				v |= uint8(w.bin(ctxCbfChroma+depth)) << 1
			}
			cbf[c] = v
		}
	}
	if split {
		half := 1 << (lg - 1)
		for i := range 4 {
			if !w.transformTree(x+i&1*half, y+i>>1*half, x, y, lg-1, depth+1, i, parts, cbf) {
				return false
			}
		}
		return true
	}
	ctx := ctxCbfLuma
	if depth == 0 {
		ctx++
	}
	luma := w.bin(ctx) != 0
	chroma := cbf[0]|cbf[1] != 0
	if luma || chroma {
		if w.pps.cuDelta && !w.deltaCoded {
			w.deltaQP()
		}
		if chroma && w.seg.chromaAdj && !w.bypassed && !w.adjCoded {
			w.adjCoded = true
			w.adj = [3]int{}
			if w.bin(ctxChromaAdj) != 0 {
				i := 0
				for i < len(w.pps.chromaOffset)-1 && w.bin(ctxChromaAdjIdx) != 0 {
					i++
				}
				w.adj = w.pps.chromaOffset[i]
			}
		}
	}
	size := 1 << lg
	w.edge(x, y, size)
	mode := int(w.mode[y>>2*w.w4+x>>2])
	if !w.reconstruct(x, y, lg, 0, mode, luma, 0) {
		return false
	}
	if kind == 0 {
		return true
	}
	part := 0
	if kind == 3 {
		if parts {
			// The quarter of the coding unit that the block lies in.
			half := 1 << (w.minCb - 1)
			part = x&half>>(w.minCb-1) | y&half>>(w.minCb-1)<<1
		}
	} else if lg == 2 {
		if idx != 3 {
			return true
		}
		x, y = bx, by
	} else {
		lg--
	}
	mode = int(w.chromaMode[part])
	x, y = x>>w.subX, y>>w.subY
	for c := 1; c <= 2; c++ {
		scale := 0
		if w.pps.crossComponent && luma && w.derived[part] {
			scale = w.crossScale(c - 1)
		}
		if !w.reconstruct(x, y, lg, c, mode, cbf[c-1]&1 != 0, scale) {
			return false
		}
		if kind == 2 && !w.reconstruct(x, y+1<<lg, lg, c, mode, cbf[c-1]&2 != 0, 0) {
			return false
		}
	}
	return true
}

func (w *worker) crossScale(c int) int {
	n := 0
	for n < 4 && w.bin(ctxResScale+4*c+n) != 0 {
		n++
	}
	if n == 0 {
		return 0
	}
	if w.bin(ctxResSign+c) != 0 {
		return -1 << (n - 1)
	}
	return 1 << (n - 1)
}

func (w *worker) deltaQP() {
	w.deltaCoded = true
	n := 0
	for n < 5 && w.bin(ctxQPDelta+min(n, 1)) != 0 {
		n++
	}
	if n == 5 {
		k := 0
		for k < 6 && w.bypass() != 0 {
			k++
		}
		n += 1<<k - 1 + int(w.bypassBits(k))
	}
	if n != 0 && w.bypass() != 0 {
		n = -n
	}
	off := 6 * (w.depthY - 8)
	m := 52 + off
	w.lumaQP = ((w.predQP+n+m+off)%m+m)%m - off
}
