package webp

import (
	"unsafe"

	"github.com/notnil/img/internal/par"
)

const nProbs = nPlane * nBand * nContext * nProb

// tokenCounts counts zeros and ones for every token probability.
type tokenCounts [nProbs][2]uint32

func index(probs *tokenProbs, p *uint8) int {
	return int(uintptr(unsafe.Pointer(p)) - uintptr(unsafe.Pointer(probs)))
}

// contexts returns the state of the neighbours before each row, which only
// depends on which blocks have levels, so that rows can be coded apart.
func (e *vp8Encoder) contexts() [][][9]uint8 {
	rows := make([][][9]uint8, e.mbh)
	all := make([][9]uint8, e.mbh*e.mbw)
	cur := make([][9]uint8, e.mbw)
	for y := range rows {
		rows[y] = all[y*e.mbw:][:e.mbw]
		copy(rows[y], cur)
		for x := range e.mbw {
			mb := &e.mbs[y*e.mbw+x]
			t := &cur[x]
			// Only the bottom blocks matter to the row below.
			keep := t[8]
			*t = [9]uint8{}
			if mb.skip {
				if mb.y == predB {
					t[8] = keep
				}
				continue
			}
			has := func(k, first int) uint8 {
				for n := first; n < 16; n++ {
					if mb.levels[k+int(scan[n])] != 0 {
						return 1
					}
				}
				return 0
			}
			first := 0
			t[8] = keep
			if mb.y != predB {
				first = 1
				t[8] = b2i(mb.dc != [16]int16{})
			}
			for i := range 4 {
				t[i] = has(3*stripLen+4*i, first)
				t[4+i] = has(5*stripLen+4*i, 0)
			}
		}
	}
	return rows
}

// adapt derives token probabilities from the levels, replacing defaults where
// that pays.
func (e *vp8Encoder) adapt() {
	ctx := e.contexts()
	parts := min(16, e.mbh)
	counts := make([]tokenCounts, parts)
	probs := &tokenProbs{}
	par.Each(parts, e.workers, func(k int) {
		n := &counts[k]
		var fn func(p *uint8, fixed uint8, b bool) bool
		fn = func(p *uint8, _ uint8, b bool) bool {
			if p != nil {
				n[index(probs, p)][b2i(b)]++
			}
			return b
		}
		c := new([16]int16)
		put := func(c *[16]int16, plane, ctx, first, end int) { putBlock(c, plane, ctx, first, end, probs, fn) }
		for y := e.mbh * k / parts; y < e.mbh*(k+1)/parts; y++ {
			var left [9]uint8
			for x := range e.mbw {
				e.mbs[y*e.mbw+x].walk(&ctx[y][x], &left, c, put)
			}
		}
	})
	e.probs = defaultProbs
	flat := (*[nProbs]uint8)(unsafe.Pointer(&e.probs))
	upd := (*[nProbs]uint8)(unsafe.Pointer(&updateProbs))
	for i := range flat {
		var n0, n1 int
		for k := range counts {
			n0 += int(counts[k][i][0])
			n1 += int(counts[k][i][1])
		}
		if n0+n1 == 0 {
			continue
		}
		p := uint8(clampInt((n0*256+(n0+n1)/2)/(n0+n1), 1, 255))
		cost := func(p uint8) int { return n0*bitCost(false, p) + n1*bitCost(true, p) }
		if cost(p)+bitCost(true, upd[i])+8*256 < cost(flat[i])+bitCost(false, upd[i]) {
			flat[i] = p
		}
	}
}

func (e *vp8Encoder) nParts() int {
	n := 1
	for n < 8 && n*4 <= e.mbh && e.mbw*e.mbh > 200*n {
		n *= 2
	}
	return n
}

// header writes the first partition: parameters and modes.
func (e *vp8Encoder) header() []byte {
	w := newBoolWriter(e.mbw*e.mbh*4 + 256)
	w.uint(0, 2) // colour space and clamping
	w.uint(0, 1) // no segments
	w.uint(0, 1) // normal loop filter
	level := clampInt(int(e.quant.y1[1])*3/10, 0, 63)
	if level < 2 {
		level = 0
	}
	w.uint(level, 6)
	w.uint(0, 3) // sharpness
	w.uint(0, 1) // no filter adjustments
	lg := 0
	for 1<<lg < e.nParts() {
		lg++
	}
	w.uint(lg, 2)
	w.uint(e.q, 7)
	w.uint(0, 5) // no quantizer deltas
	w.uint(0, 1) // refresh entropy
	for i := range e.probs {
		for j := range e.probs[i] {
			for k := range e.probs[i][j] {
				for l, p := range e.probs[i][j][k] {
					if w.bit(p != defaultProbs[i][j][k][l], updateProbs[i][j][k][l]) {
						w.uint(int(p), 8)
					}
				}
			}
		}
	}
	skips := 0
	for i := range e.mbs {
		if e.mbs[i].skip {
			skips++
		}
	}
	n := len(e.mbs)
	skipProb := uint8(clampInt((n-skips)*255/n, 1, 255))
	useSkip := skips > 0
	if w.uint(int(b2i(useSkip)), 1); useSkip {
		w.uint(int(skipProb), 8)
	}
	top := make([]uint8, 4*e.mbw)
	bit := w.bit
	for y := range e.mbh {
		var left [4]uint8
		for x := range e.mbw {
			mb := &e.mbs[y*e.mbw+x]
			if useSkip {
				w.bit(mb.skip, skipProb)
			}
			t := top[4*x : 4*x+4]
			if w.bit(mb.y != predB, 145) {
				if w.bit(mb.y == predHE || mb.y == predTM, 156) {
					w.bit(mb.y == predTM, 128)
				} else {
					w.bit(mb.y == predVE, 163)
				}
				for i := range 4 {
					t[i], left[i] = mb.y, mb.y
				}
			} else {
				for i, m := range mb.modes {
					putMode(m, &modeProbs[t[i&3]][left[i>>2]], bit)
					t[i&3], left[i>>2] = m, m
				}
			}
			if w.bit(mb.uv != predDC, 142) && w.bit(mb.uv != predVE, 114) {
				w.bit(mb.uv != predHE, 183)
			}
		}
	}
	return w.finish()
}

// partitions writes the levels. Rows are dealt out to the partitions in turn.
func (e *vp8Encoder) partitions() [][]byte {
	ctx := e.contexts()
	parts := make([][]byte, e.nParts())
	par.Each(len(parts), e.workers, func(k int) {
		w := newBoolWriter(e.mbw * e.mbh * 32 / len(parts))
		bit := func(p *uint8, fixed uint8, b bool) bool {
			if p != nil {
				fixed = *p
			}
			return w.bit(b, fixed)
		}
		c := new([16]int16)
		put := func(c *[16]int16, plane, ctx, first, end int) { putBlock(c, plane, ctx, first, end, &e.probs, bit) }
		for y := k; y < e.mbh; y += len(parts) {
			var left [9]uint8
			for x := range e.mbw {
				e.mbs[y*e.mbw+x].walk(&ctx[y][x], &left, c, put)
			}
		}
		parts[k] = w.finish()
	})
	return parts
}
