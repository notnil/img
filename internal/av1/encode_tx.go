package av1

import (
	"math"
	"math/bits"

	"github.com/notnil/img/internal/diff"
	"github.com/notnil/img/internal/fdct"
)

// fwdScratch is the working memory of the forward transforms.
type fwdScratch struct {
	res  [8]fdct.Lanes // res[x/8][y][x%8]
	cols [8]fdct.Lanes
	rows [4]fdct.Lanes
	co   [nTxTypes][32*32 + 8]float32 // orthonormal coefficients by position
}

// forward transforms the residual into s.co[typ]. For a side of 64 only the lower
// half of the frequencies is kept.
func (s *fwdScratch) forward(tx, typ int) {
	d := &txDims[tx]
	lw, lh := int(d.lw)+2, int(d.lh)+2
	w, h := 1<<lw, 1<<lh
	kinds := &txKinds[typ]
	for x := 0; x < w; x += 8 {
		c := &s.cols[x>>3]
		copy(c[:h], s.res[x>>3][:h])
		switch kinds[0] {
		case kindDCT:
			fdct.Forward(c, lh, min(w, 8))
		case kindADST:
			fdct.Sine(c, lh, min(w, 8))
		}
		for y := 0; y < min(h, 32); y += 8 {
			fdct.Turn((*[8][8]float32)(s.rows[y>>3][x:]), (*[8][8]float32)(c[y:]))
		}
	}
	sh := min(lh, 5)
	co := &s.co[typ]
	for y := 0; y < min(h, 32); y += 8 {
		r := &s.rows[y>>3]
		switch kinds[1] {
		case kindDCT:
			fdct.Forward(r, lw, min(h, 8))
		case kindADST:
			fdct.Sine(r, lw, min(h, 8))
		}
		for x := range min(w, 32) {
			*(*[8]float32)(co[x<<sh+y:]) = r[x]
		}
	}
}

// quantizer holds the steps of one plane.
type quantizer struct {
	dc, ac         int32
	stepDC, stepAC float32 // on the orthonormal scale
	invDC, invAC   float32
}

func newQuantizer(dc, ac uint16) quantizer {
	q := quantizer{dc: int32(dc), ac: int32(ac), stepDC: float32(dc) / 8, stepAC: float32(ac) / 8}
	q.invDC, q.invAC = 1/q.stepDC, 1/q.stepAC
	return q
}

type quantScratch struct {
	levels [34 * 34]uint8
	near   [1024]int32 // nearest levels by position
	out    [1024]int32 // signed levels in scan order
}

// quantize picks levels for coefficients so that distortion plus lambda times
// rate is small, going from the last coefficient to the first as the coder
// does, and leaves them in w.out. It returns the index of the last nonzero
// level and the cost, relative to the energy of the coefficients. A result
// that costs more than an empty block becomes one.
func (w *quantScratch) quantize(co []float32, q *quantizer, c *costs, tx, ch, skipCtx, dcCtx int, extra float32) (int, float32) {
	d := &txDims[tx]
	lw, lh := min(int(d.lw), 3), min(int(d.lh), 3)
	size := lw + lh
	shift := lh + 2
	stride := 1 << shift
	mask := stride - 1
	scan, off := scans[tx], loCtxOff[tx]
	off = off[:len(scan)]
	base, high := &c.base[d.ctx][ch], &c.high[min(d.ctx, 3)][ch]
	eobBase, eobHi, eobBin := &c.eobBase[d.ctx][ch], &c.eobHi[d.ctx][ch], &c.eobBin[size][ch]
	empty := c.txSkip[d.ctx][skipCtx][1]

	lv := w.levels[:]
	span := min(len(scan)+2*stride+2, len(lv))
	clear(lv[:span])
	co = co[:len(scan)]
	near := w.near[:len(scan)]
	diff.Levels(near, co, q.invAC)
	near[0] = int32(float32(max(co[0], -co[0])*q.invDC) + 0.5)
	eob := len(scan) - 1
	for ; eob >= 0; eob-- {
		if near[scan[eob]] != 0 {
			break
		}
	}
	if eob < 0 {
		return -1, empty
	}
	last := eob
	eob = -1
	cost := float32(0)
	for i := last; i >= 0; i-- {
		rc := int(scan[i])
		n := near[rc]
		p := lv[rc : rc+2*stride+1]
		var ctx, hctx uint
		if eob >= 0 {
			mag := uint(p[1]) + uint(p[stride]) + uint(p[stride+1])
			if i > 0 {
				ctx = uint(off[i]) + min((mag+uint(p[2])+uint(p[2*stride])+64)>>7, 4)
			}
			if n == 0 {
				cost += base[ctx][0]
				w.out[i&1023] = 0
				continue
			}
			hctx = min((mag&63+1)>>1, 6)
		} else if n == 0 {
			continue
		}
		a, step := co[rc], q.stepAC
		neg := math.Float32bits(a) >> 31
		a = max(a, -a)
		sign := c.bit
		far := uint(0)
		if i > 0 {
			far = 7
			if rc>>shift|rc&mask > 1 {
				far = 14
			}
		} else {
			step = q.stepDC
			sign = c.dcSign[ch][dcCtx][neg]
		}
		// Rate and distortion of a level above the base cost.
		rest := func(n int32, h uint) float32 {
			v := float32(n) * step
			r := float32(v*(v-2*a)) + sign
			if n >= 3 {
				r += high[h][min(n, 15)-3]
				if n >= 15 {
					r += float32(float32(2*bits.Len32(uint32(n-14))-1) * c.bit)
				}
			}
			return r
		}
		best := n
		if eob >= 0 {
			hctx += far
			j := base[ctx][min(n, 3)] + rest(n, hctx)
			k := base[ctx][min(n-1, 3)]
			if n > 1 {
				k += rest(n-1, hctx)
			}
			if k < j {
				j, best = k, n-1
			}
			if n == 2 {
				if z := base[ctx][0]; z < j {
					j, best = z, 0
				}
			}
			cost += j
		}
		// The alternative of stopping here, dropping everything after.
		ctxE := 0
		if i > 0 {
			ctxE = 1 + b2i(i > 2<<size) + b2i(i > 4<<size)
		}
		pos := eobBin[i&1]
		if i > 1 {
			b := bits.Len(uint(i))
			pos = eobBin[b] + eobHi[b-2][i>>(b-2)&1] + float32(float32(b-2)*c.bit)
		}
		j := pos + eobBase[ctxE][min(n, 3)-1] + rest(n, far)
		m := n
		if n > 1 {
			if k := pos + eobBase[ctxE][min(n-1, 3)-1] + rest(n-1, far); k < j {
				j, m = k, n-1
			}
		}
		if eob < 0 || j < cost {
			if eob >= 0 {
				clear(lv[:span])
			}
			eob, cost, best = i, j, m
		}
		w.out[i&1023] = (best ^ -int32(neg)) + int32(neg)
		tok := min(best, 15)
		p[0] = uint8(tok + min(tok, 3)<<6)
	}
	cost += c.txSkip[d.ctx][skipCtx][0] + extra
	if eob < 0 || cost >= empty {
		return -1, empty
	}
	return eob, cost
}

// unquantize turns levels into the form addTransform takes.
func (q *quantizer) unquantize(out []uint64, levels []int32, tx, depth int) []uint64 {
	scan := scans[tx]
	shift := max(0, int(txDims[tx].ctx)-2)
	limit := int32(128)<<depth - 1
	step := q.dc
	for i, v := range levels {
		if v != 0 {
			neg := v >> 31
			v = min(int32(uint32(step)*uint32(v^neg-neg)&0xffffff>>shift), limit-neg)
			out = append(out, packCoef(int(scan[i]), v^neg-neg))
		}
		step = q.ac
	}
	return out
}
