package hevc

import (
	"math"
	"sync"

	"github.com/notnil/img/internal/diff"
	"github.com/notnil/img/internal/mem"
)

// guess is a luma mode with an estimate of its cost.
type guess struct {
	score float32
	mode  uint8
}

// lead moves the k best guesses to the front in order.
func lead(g []guess, k int) {
	for i := range min(k, len(g)) {
		best := i
		for j := i + 1; j < len(g); j++ {
			if g[j].score < g[best].score {
				best = j
			}
		}
		g[i], g[best] = g[best], g[i]
	}
}

// search chooses how to code blocks.
type search struct {
	*worker // predicts and reconstructs
	e       *encoder
	k       *scales
	syn     writer
	p       prices

	out    treeOutput
	fwd    forwardBuf
	quant  quantScratch
	pred   [32 * 32]uint16
	res    [32 * 32]int32
	luma32 [32 * 32]int32 // luma residual of the unit when lossless
	follow bool           // chroma may take a share of that
	guess  []guess
	sao    [3]saoStats
	keep   [32 * 32]uint16
	saved  [6][3][32 * 32]uint16
	rank   float32 // the best one of the last unit, per sample
	hasTop bool
}

func newSearch(e *encoder) *search {
	w := newWorker(e.picture)
	w.seg, w.bypassed = e.seg, e.lossless
	s, _ := searches.Get().(*search)
	if s == nil {
		s = new(search)
	}
	s.worker, s.e = w, e
	s.syn = writer{picture: e.picture, seg: e.seg, targets: e.targets, coder: coder{out: s.syn.out[:0]}}
	return s
}

func (s *search) release() {
	s.worker.release()
	s.worker, s.e, s.k = nil, nil, nil
	s.syn = writer{coder: coder{out: s.syn.out}}
	searches.Put(s)
}

// Memory of earlier pictures. A search leaves nothing behind that the next one
// reads before it writes.
var (
	searches sync.Pool
	unitPool mem.Pool[unit]
)

// treeBlock searches the coding tree block at column x and row y.
func (s *search) treeBlock(x, y int) {
	s.ctbX, s.ctbY = x<<s.ctb, y<<s.ctb
	s.left, s.up = x > 0, y > 0
	s.upLeft, s.upRight = x > 0 && y > 0, y > 0 && x+1 < s.ctbW
	s.lumaQP = int(s.e.targets[y*s.ctbW+x])
	s.k = &s.e.scales[s.lumaQP]
	s.p.update(&s.syn.ctx)
	s.out.units, s.out.levels = s.out.units[:0], s.out.levels[:0]
	s.region(s.ctbX, s.ctbY, s.ctb, 0, float32(math.Inf(1)))

	// Keep what the units refer to.
	n := 0
	for i := range s.out.units {
		for c := range s.out.units[i].tx {
			for _, t := range s.out.units[i].tx[c] {
				n += int(t.n)
			}
		}
	}
	out := &s.e.trees[y*s.ctbW+x]
	out.units = unitPool.Get(len(s.out.units))
	copy(out.units, s.out.units)
	out.levels = mem.Int16.Get(n)[:0]
	for i := range out.units {
		for c := range out.units[i].tx {
			for k := range out.units[i].tx[c] {
				t := &out.units[i].tx[c][k]
				at := len(out.levels)
				out.levels = append(out.levels, s.out.levels[t.at:][:t.n]...)
				t.at = int32(at)
			}
		}
	}
	s.syn.treeBlock(x, y, out) // adapts the contexts
	next := 0
	s.outline(out.units, &next, s.ctbX, s.ctbY, s.ctb)
}

// outline marks the edges of all transforms for the deblocking filter.
func (s *search) outline(units []unit, next *int, x, y, lg int) {
	if x >= s.w || y >= s.h {
		return
	}
	size := 1 << lg
	half := size >> 1
	u := &units[*next]
	if int(u.lg) == lg {
		*next++
		s.edge(x, y, size)
		if u.split {
			for i := range 4 {
				s.edge(x+i&1*half, y+i>>1*half, half)
			}
		}
		return
	}
	for i := range 4 {
		s.outline(units, next, x+i&1*half, y+i>>1*half, lg-1)
	}
}

// eachPlane calls fn with the offset and size of a block in every plane.
func (s *search) eachPlane(x, y, size int, fn func(c, at, w, h int)) {
	for c := range s.frame.Count() {
		sx, sy := 0, 0
		if c > 0 {
			sx, sy = s.subX, s.subY
		}
		fn(c, y>>sy*s.frame.Planes[c].Stride+x>>sx, size>>sx, size>>sy)
	}
}

// region codes a square in the cheapest way found and returns the cost. It
// gives up and returns infinity once the cost passes the limit.
func (s *search) region(x, y, lg, depth int, limit float32) float32 {
	size := 1 << lg
	half := size >> 1
	children := func(j, limit float32) float32 {
		for i := range 4 {
			cx, cy := x+i&1*half, y+i>>1*half
			if cx < s.w && cy < s.h {
				if j += s.region(cx, cy, lg-1, depth+1, limit-j); j >= limit {
					return float32(math.Inf(1))
				}
			}
		}
		return j
	}
	if x+size > s.w || y+size > s.h {
		return children(0, limit)
	}
	if lg == s.minCb {
		return s.unit(x, y, lg, depth, limit)
	}
	o := &s.e.opt
	flag := s.p.bin[s.splitContext(x, y, depth, x > s.ctbX || s.left, y > s.ctbY || s.up)]
	mark := len(s.out.units)
	whole := flag[0] + s.unit(x, y, lg, depth, limit-flag[0])
	if s.rank < o.settled || whole < o.skipLimit {
		return whole
	}
	u := s.out.units[mark]
	s.out.units = s.out.units[:mark]
	save := &s.saved[lg]
	s.eachPlane(x, y, size, func(c, at, w, h int) {
		pl := &s.frame.Planes[c]
		for j := range h {
			copy(save[c][j*w:][:w], pl.Pix[at+j*pl.Stride:])
		}
	})
	if j := children(flag[1], min(whole, limit)); j < whole {
		return j
	}
	s.out.units = append(s.out.units[:mark], u)
	s.eachPlane(x, y, size, func(c, at, w, h int) {
		pl := &s.frame.Planes[c]
		for j := range h {
			copy(pl.Pix[at+j*pl.Stride:][:w], save[c][j*w:])
		}
	})
	fill(s.depth, s.w8, x>>3, y>>3, size>>3, size>>3, uint8(depth))
	fill(s.mode, s.w4, x>>2, y>>2, size>>2, size>>2, u.luma[0])
	return whole
}

// modeBits is the price of a luma mode.
func (s *search) modeBits(cand *[3]int, mode int) float32 {
	switch mode {
	case cand[0]:
		return s.p.bin[ctxPrevIntra][1] + 1
	case cand[1], cand[2]:
		return s.p.bin[ctxPrevIntra][1] + 2
	}
	return s.p.bin[ctxPrevIntra][0] + 5
}

// rankModes sorts the luma modes of a block by an estimate of their cost, the
// best first.
func (s *search) rankModes(x, y, lg int, cand *[3]int) []guess {
	n := 1 << lg
	src := &s.e.src[0]
	in := src.Pix[y*src.Stride+x:]
	pl := &s.frame.Planes[0]
	s.gather(pl.Pix[y*pl.Stride+x:], pl.Stride, x, y, n, 0, s.depthY)
	e := &s.edges
	if lg > 2 {
		e.smooth(n, s.strongSmoothing, s.depthY)
	}
	s.guess = s.guess[:0]
	var seen uint64
	try := func(mode int) float32 {
		if mode < 0 || mode > 34 || seen>>mode&1 != 0 {
			return float32(math.Inf(1))
		}
		seen |= 1 << mode
		top, left := &e.top, &e.left
		if smoothed(mode, lg) {
			top, left = &e.top2, &e.left2
		}
		e.render(s.pred[:], n, top, left, lg, mode, s.depthY, n < 32, s.e.lossless)
		j := float32(diff.SATD(in, src.Stride, s.pred[:], n, n, n))*s.k.root + s.modeBits(cand, mode)
		s.guess = append(s.guess, guess{j, uint8(mode)})
		return j
	}
	try(modePlanar)
	try(modeDC)
	from := len(s.guess)
	step := s.e.opt.step
	for m := 2; m <= 34; m += step {
		try(m)
	}
	lead(s.guess[from:], s.e.opt.around)
	var best [4]guess
	k := copy(best[:s.e.opt.around], s.guess[from:])
	for _, g := range best[:k] {
		for d := step / 2; d > 0; d /= 2 {
			m := int(g.mode)
			a, b := try(m-d), try(m+d)
			if a < g.score && a <= b {
				g = guess{a, uint8(m - d)}
			} else if b < g.score {
				g = guess{b, uint8(m + d)}
			}
		}
	}
	for _, m := range cand {
		try(m)
	}
	lead(s.guess, s.e.opt.full)
	return s.guess
}

// code prices the residual of a transform block at (x, y) of component c,
// whose prediction is in the frame, and appends its levels to the output.
// ctx is the context of the flag that tells whether there are any.
func (s *search) code(t *txBlock, x, y, lg, c, mode, ctx int) float32 {
	if s.e.lossless {
		return s.codeExact(t, x, y, lg, c, mode, ctx)
	}
	n := 1 << lg
	pl, src := &s.frame.Planes[c], &s.e.src[c]
	energy := diff.Residual(&s.fwd.res, src.Pix[y*src.Stride+x:], src.Stride, pl.Pix[y*pl.Stride+x:], pl.Stride, n, n)
	flag := &s.p.bin[ctx]
	at := len(s.out.levels)
	*t = txBlock{at: int32(at)}
	best := flag[0]
	scan := s.scanFor(lg, c, mode)
	skip := &s.p.bin[ctxSkipTx+min(c, 1)]
	plain := lg == 2 && s.pps.transformSkip
	try := func(skipped bool, extra float32) {
		k, j := s.quant.quantize(&s.p, s.fwd.co[:], lg, c, scan, s.k.step[c], s.k.inv[c], s.pps.signHiding)
		if j += extra; k > 0 && j < best {
			best = j
			t.n, t.skip = int16(k), skipped
			s.out.levels = append(s.out.levels[:at], s.quant.out[:k]...)
		}
	}
	extra := flag[1]
	if plain {
		s.fwd.flat()
		try(true, flag[1]+skip[1])
		extra += skip[0]
	}
	s.fwd.transform(lg, lg == 2 && c == 0)
	try(false, extra)
	return float32(float32(energy)*s.k.inv[c]) + best
}

// predictAt fills a transform block in the frame.
func (s *search) predictAt(x, y, lg, c, mode int) {
	pl := &s.frame.Planes[c]
	s.predict(pl.Pix[y*pl.Stride+x:], pl.Stride, x, y, lg, c, mode, s.depthY)
}

// rebuild adds the coded residual of a block to its prediction.
func (s *search) rebuild(t *txBlock, x, y, lg, c, mode int) {
	n := 1 << lg
	if s.e.lossless {
		s.rebuildExact(x, y, lg, c)
		return
	}
	if t.n == 0 {
		return
	}
	var sc scale
	q := s.quantizer(c)
	sc.shift = uint(s.depthY + lg - 5)
	sc.round = 1 << (sc.shift - 1)
	sc.mul = 16 * int64(levelScale[q%6]) << (q / 6)
	sc.lo, sc.hi = -1<<15, 1<<15-1
	b := &s.block
	*b = residual{lg: lg, skip: t.skip}
	for i, v := range s.out.levels[t.at:][:t.n] {
		if v != 0 {
			o := orders[s.scanFor(lg, c, mode)][lg-2][i]
			cx, cy := int(o)>>lg, int(o)&(n-1)
			b.maxX, b.maxY = max(b.maxX, cx), max(b.maxY, cy)
			s.coefs[cy<<lg|cx] = sc.level(int(v), 0)
		}
	}
	pl := &s.frame.Planes[c]
	s.addCoefs(pl.Pix[y*pl.Stride+x:], pl.Stride, lg, c, mode, 0)
}

// copyLuma copies a luma block between the frame and a buffer.
func (s *search) copyLuma(buf *[32 * 32]uint16, x, y, n int, back bool) {
	pl := &s.frame.Planes[0]
	for j := range n {
		row := pl.Pix[(y+j)*pl.Stride+x:][:n]
		if back {
			copy(row, buf[j*n:])
		} else {
			copy(buf[j*n:][:n], row)
		}
	}
}

// unit codes one coding unit, appends it to the output and returns its cost.
func (s *search) unit(x, y, lg, depth int, limit float32) float32 {
	o := &s.e.opt
	size := 1 << lg
	area := float32(size * size)
	fill(s.depth, s.w8, x>>3, y>>3, size>>3, size>>3, uint8(depth))
	left, up := x > s.ctbX || s.left, y > s.ctbY

	// Luma as a whole.
	cand := s.likely(x, y, left, up)
	guesses := s.rankModes(x, y, lg, &cand)
	s.rank = guesses[0].score / area
	var u unit
	if s.rank > o.rough && lg > s.minCb && !s.e.lossless {
		s.out.units = append(s.out.units, unit{lg: uint8(lg)})
		return float32(math.Inf(1))
	}
	extra := float32(0)
	if lg == s.minCb {
		extra = s.p.bin[ctxPart][1]
	}
	txFlag := [2]float32{}
	if s.maxDepthIntra > 0 {
		txFlag = s.p.bin[ctxSplitTx+5-lg]
	}
	best := float32(math.Inf(1))
	last := -1
	for i, g := range guesses[:min(o.full, len(guesses))] {
		if i > 0 && g.score > guesses[0].score*o.margin {
			break
		}
		m := int(g.mode)
		s.predictAt(x, y, lg, 0, m)
		var t txBlock
		mark := len(s.out.levels)
		last = m
		if j := extra + txFlag[0] + s.modeBits(&cand, m) + s.code(&t, x, y, lg, 0, m, ctxCbfLuma+1); j < best {
			best = j
			u = unit{lg: uint8(lg)}
			u.luma = [4]uint8{g.mode, g.mode, g.mode, g.mode}
			u.tx[0][0] = t
		} else {
			s.out.levels = s.out.levels[:mark]
		}
	}
	if last != int(u.luma[0]) {
		s.predictAt(x, y, lg, 0, int(u.luma[0]))
	}
	s.rebuild(&u.tx[0][0], x, y, lg, 0, int(u.luma[0]))
	fill(s.mode, s.w4, x>>2, y>>2, size>>2, size>>2, u.luma[0])

	// Luma in quarters, with one mode or with four.
	half := size >> 1
	four := func(v unit, j float32) {
		s.copyLuma(&s.keep, x, y, size, false)
		var residual [32 * 32]int32
		if s.e.lossless {
			residual = s.luma32
		}
		old := u.luma
		mark := len(s.out.levels)
		v.lg, v.split = uint8(lg), true
		for i := range 4 {
			px, py := x+i&1*half, y+i>>1*half
			if v.parts {
				cand := s.likely(px, py, px > s.ctbX || s.left, py > s.ctbY)
				guesses := s.rankModes(px, py, lg-1, &cand)
				least, last := float32(math.Inf(1)), -1
				for k, g := range guesses[:min(o.full, len(guesses))] {
					if k > 0 && g.score > guesses[0].score*o.margin {
						break
					}
					m := int(g.mode)
					s.predictAt(px, py, lg-1, 0, m)
					var t txBlock
					from := len(s.out.levels)
					last = m
					if j := s.modeBits(&cand, m) + s.code(&t, px, py, lg-1, 0, m, ctxCbfLuma); j < least {
						least = j
						v.luma[i], v.tx[0][i] = g.mode, t
					} else {
						s.out.levels = s.out.levels[:from]
					}
				}
				j += least
				if last != int(v.luma[i]) {
					s.predictAt(px, py, lg-1, 0, int(v.luma[i]))
				}
				fill(s.mode, s.w4, px>>2, py>>2, half>>2, half>>2, v.luma[i])
			} else {
				s.predictAt(px, py, lg-1, 0, int(v.luma[i]))
				j += s.code(&v.tx[0][i], px, py, lg-1, 0, int(v.luma[i]), ctxCbfLuma)
			}
			if j >= best {
				break
			}
			s.rebuild(&v.tx[0][i], px, py, lg-1, 0, int(v.luma[i]))
		}
		if j < best {
			best, u = j, v
			return
		}
		s.out.levels = s.out.levels[:mark]
		s.copyLuma(&s.keep, x, y, size, true)
		if s.e.lossless {
			s.luma32 = residual
		}
		for i, m := range old {
			fill(s.mode, s.w4, (x+i&1*half)>>2, (y+i>>1*half)>>2, half>>2, half>>2, m)
		}
	}
	if o.splitTx && u.tx[0][0].n > 0 {
		four(unit{luma: u.luma}, extra+txFlag[1]+s.modeBits(&cand, int(u.luma[0])))
	}
	if lg == s.minCb && best > o.parts*area {
		four(unit{parts: true}, s.p.bin[ctxPart][0])
	}
	if best < limit && s.chroma != 0 {
		best += s.colour(&u, x, y, lg)
	}
	s.out.units = append(s.out.units, u)
	if best >= limit {
		return float32(math.Inf(1))
	}
	return best
}

// colour codes the chroma of a unit and returns the cost.
func (s *search) colour(u *unit, x, y, lg int) float32 {
	x, y = x>>s.subX, y>>s.subY
	clg := lg - s.subX
	split := u.split && clg > 2
	groups := 1
	if s.chroma == 3 && u.parts {
		groups = 4
	}
	total := float32(0)
	for g := range groups {
		gx, gy, glg := x, y, clg
		if groups == 4 {
			glg--
			gx, gy = x+g&1<<glg, y+g>>1<<glg
		}
		// Rank the modes on the whole block.
		var order [5]guess
		n := 1 << glg
		for i := range order {
			code := uint8(derivedMode - i)
			m := chromaOf(code, u.luma[g])
			j := s.p.bin[ctxChroma][1] + 2
			if code == derivedMode {
				j = s.p.bin[ctxChroma][0]
			}
			for c := 1; c <= 2; c++ {
				s.predictAt(gx, gy, glg, c, m)
				pl, src := &s.frame.Planes[c], &s.e.src[c]
				j += float32(diff.SATD(src.Pix[gy*src.Stride+gx:], src.Stride, pl.Pix[gy*pl.Stride+gx:], pl.Stride, n, n)) * s.k.root
			}
			order[i] = guess{j, code}
		}
		lead(order[:], s.e.opt.fullUV)
		tries := s.e.opt.fullUV
		best := float32(math.Inf(1))
		var kept [2][4]txBlock
		last := uint8(0)
		run := func(code uint8, final bool) float32 {
			m := chromaOf(code, u.luma[g])
			last = code
			j := s.p.bin[ctxChroma][1] + 2
			if code == derivedMode {
				j = s.p.bin[ctxChroma][0]
			}
			for c := 1; c <= 2; c++ {
				any := false
				parts, plg := 1, glg
				if split && groups == 1 {
					parts, plg = 4, glg-1
				}
				ctx := ctxCbfChroma
				if u.split && s.chroma == 3 || parts == 4 {
					ctx++
				}
				for i := range parts {
					px, py := gx+i&1<<plg, gy+i>>1<<plg
					t := &u.tx[c][g+i]
					s.predictAt(px, py, plg, c, m)
					if !final {
						s.follow = s.pps.crossComponent && code == derivedMode && u.tx[0][g+i].n > 0
						j += s.code(t, px, py, plg, c, m, ctx)
					}
					s.follow = false
					s.rebuild(t, px, py, plg, c, m)
					any = any || t.n > 0
				}
				if ctx > ctxCbfChroma {
					j += s.p.bin[ctxCbfChroma][b2u(any)]
				}
			}
			return j
		}
		var choice uint8
		for i := range tries {
			if i > 0 && order[i].score > order[0].score*s.e.opt.margin {
				break
			}
			mark := len(s.out.levels)
			if j := run(order[i].mode, false); j < best {
				best, choice = j, order[i].mode
				kept = [2][4]txBlock{u.tx[1], u.tx[2]}
			} else {
				s.out.levels = s.out.levels[:mark]
			}
		}
		u.tx[1], u.tx[2] = kept[0], kept[1]
		if last != choice {
			run(choice, true)
		}
		for i := g; i < 4; i++ {
			u.chroma[i] = choice
		}
		total += best
	}
	return total
}
