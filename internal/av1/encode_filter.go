package av1

import (
	"math"

	"github.com/notnil/img/internal/diff"
	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
)

// chooseFilters picks the strengths of the loop filters that bring the
// picture closest to the source.
func (e *encoder) chooseFilters() {
	e.chooseDeblocking()
	e.chooseCDEF()
}

// chooseDeblocking looks for the best deblocking levels on a part of the
// picture and then filters all of it.
func (e *encoder) chooseDeblocking() {
	d, h := e.d, e.d.h
	const band = 16 // in units of four samples
	var bands []int
	for y := 0; y < d.bh; y += band {
		bands = append(bands, y)
	}
	for len(bands) > 12 {
		k := 0
		for i := 0; i < len(bands); i += 2 {
			bands[k] = bands[i]
			k++
		}
		bands = bands[:k]
	}
	for i := range d.lim {
		d.lim[i] = limitsOf(i, 0, d.s.bitDepth)
	}
	trial := *d
	// The memory for trials serves chooseCDEF later.
	for p := range e.planes {
		d.cdefPl[p] = d.pl[p]
		d.cdefPl[p].Pix = mem.Uint16.Get(len(d.pl[p].Pix))
	}
	trial.pl = d.cdefPl
	hdr := *h
	trial.h = &hdr
	measure := func(p, level int) int64 {
		hdr.lfLevel = [4]int{level, level, level, level}
		trial.flatLvl = [4]uint8{uint8(level), uint8(level), uint8(level), uint8(level)}
		pl, src := &trial.pl[p], &e.src[p]
		sub := subOf(p, d.sy)
		sums := make([]int64, len(bands))
		par.Each(len(bands), d.workers, func(i int) {
			y0, y1 := bands[i]>>sub, min(bands[i]+band, d.bh)>>sub
			o, end := y0*4*pl.Stride, y1*4*pl.Stride
			copy(pl.Pix[o:end], d.pl[p].Pix[o:end])
			trial.deblock(p, y0, y1, true)
			if y1-y0 > 2 {
				trial.deblock(p, y0+2, y1, false)
			}
			// The first and last lines lack a neighbour.
			o += 4 * pl.Stride
			lines := (y1-y0)*4 - 8
			sums[i] = diff.SSE(pl.Pix[o:], src.Pix[o:], pl.Stride, src.Stride, pl.W, max(lines, 0))
		})
		t := int64(0)
		for _, v := range sums {
			t += v
		}
		return t
	}
	guess := int(e.quant[0].ac)
	switch d.s.bitDepth {
	case 8:
		guess = (guess*17563 - 421574 + 1<<17) >> 18
	default:
		guess = (guess*20723 + 4060632 + 1<<19) >> 20
		if d.s.bitDepth == 10 {
			guess -= 4
		}
	}
	guess = clip(guess, 0, 63)
	search := func(p, start int) int {
		best, bestSSE := 0, measure(p, 0)
		seen := map[int]int64{0: bestSSE}
		at := func(l int) {
			l = clip(l, 0, 63)
			if _, ok := seen[l]; ok {
				return
			}
			seen[l] = measure(p, l)
			if v := seen[l]; v < bestSSE {
				best, bestSSE = l, v
			}
		}
		at(start)
		for step := max(start/2, 1); step > 0; step /= 2 {
			b := best
			at(b - step)
			at(b + step)
		}
		return best
	}
	y := search(0, max(guess, 1))
	h.lfLevel = [4]int{y, y, 0, 0}
	if y > 0 {
		for p := 1; p < e.planes; p++ {
			h.lfLevel[1+p] = search(p, y)
		}
	}
	for i, v := range h.lfLevel {
		d.flatLvl[i] = uint8(v)
	}
	for _, vertical := range [2]bool{true, false} {
		for p := range e.planes {
			par.Rows(d.bh>>subOf(p, d.sy), 8, d.workers, func(lo, hi int) { d.deblock(p, lo, hi, vertical) })
		}
	}
}

// Strengths worth trying: the strength across the direction of an edge is
// above the two bits of the other.
var cdefChoices = []int{0, 1<<2 | 0, 2<<2 | 1, 4<<2 | 1, 7<<2 | 2, 1, 1<<2 | 1, 2 << 2, 3<<2 | 2, 5<<2 | 1, 10<<2 | 3, 2}

// chooseCDEF picks a few strengths of the directional filter for the picture
// and one of them for each block of 64x64.
func (e *encoder) chooseCDEF() {
	d, h := e.d, e.d.h
	n := d.w64 * d.h64
	h.cdefDamping = clip(3+h.qidx>>6, 3, 6)
	defer func() {
		for p := range e.planes {
			mem.Uint16.Put(d.cdefPl[p].Pix)
		}
	}()
	// cost returns the error of luma and chroma in a block after filtering.
	cost := func(tmp *cdefBlock, i, ys, cs int) (sums [2]int64) {
		sx, sy := i%d.w64, i/d.w64
		out := &d.cdefPl
		if ys|cs != 0 {
			// The filter passes over blocks that it does not change.
			for p := range e.planes {
				pl, bx, by := &d.pl[p], subOf(p, d.sx), subOf(p, d.sy)
				for y := sy * 64 >> by; y < min((sy+1)*64, d.bh*4)>>by; y++ {
					o := y * pl.Stride
					copy(d.cdefPl[p].Pix[o+sx*64>>bx:][:min(64, d.bw*4-sx*64)>>bx], pl.Pix[o+sx*64>>bx:])
				}
			}
			w := cdefWork{src: d.pl, dst: d.cdefPl}
			d.cdefBlocks(&w, tmp, sx, sy, ys, cs)
		}
		for y := sy * 16; y < min((sy+1)*16, d.bh); y += 2 {
			for x := sx * 16; x < min((sx+1)*16, d.bw); x += 2 {
				if !d.coded[y>>1*d.bw>>1+x>>1] {
					continue
				}
				for p := range e.planes {
					from := out
					if p == 0 && ys == 0 || p > 0 && cs == 0 {
						from = &d.pl
					}
					bx, by := subOf(p, d.sx), subOf(p, d.sy)
					o := y*4>>by*d.pl[p].Stride + x*4>>bx
					sums[min(p, 1)] += diff.SSE(from[p].Pix[o:], e.src[p].Pix[o:], d.pl[p].Stride, e.src[p].Stride, 8>>bx, 8>>by)
				}
			}
		}
		return
	}
	step := 1
	if n > e.opt.cdefSample {
		step = 2
	}
	for n/step > e.opt.cdefSample {
		step++
	}
	var sample []int
	for i := 0; i < n; i += step {
		sample = append(sample, i)
	}
	k := e.opt.cdefChoices
	luma, chroma := make([][]int64, len(sample)), make([][]int64, len(sample))
	par.Each(len(sample), d.workers, func(j int) {
		var tmp cdefBlock
		luma[j], chroma[j] = make([]int64, k), make([]int64, k)
		for c, v := range cdefChoices[:k] {
			s := cost(&tmp, sample[j], v, v)
			luma[j][c], chroma[j][c] = s[0], s[1]
		}
	})
	// Add pairs of strengths one at a time while they pay for their bits.
	type pair struct{ y, c int }
	var picked []pair
	total := math.Inf(1)
	now := make([]int64, len(sample))
	fill(now, math.MaxInt64)
	for size := 1; size <= min(k, 8); size *= 2 {
		trial := append([]pair(nil), picked...)
		for len(trial) < size {
			best, bestSum := pair{}, int64(math.MaxInt64)
			for y := range k {
				for c := range k {
					if e.planes == 1 && c != y {
						continue
					}
					sum := int64(0)
					for j := range sample {
						sum += min(now[j], luma[j][y]+chroma[j][c])
					}
					if sum < bestSum {
						best, bestSum = pair{y, c}, sum
					}
				}
			}
			trial = append(trial, best)
			for j := range sample {
				now[j] = min(now[j], luma[j][best.y]+chroma[j][best.c])
			}
		}
		sum := float64(e.lambda) * float64(log2(uint32(size))*len(sample))
		for _, v := range now {
			sum += float64(v)
		}
		if sum >= total {
			break
		}
		total, picked = sum, trial
	}
	h.cdefBits = log2(uint32(len(picked)))
	for i, p := range picked {
		h.cdefY[i], h.cdefUV[i] = cdefChoices[p.y], cdefChoices[p.c]
	}
	d.cdefIdx = make([]int8, n)
	if len(picked) == 1 {
		return
	}
	par.Each(n, d.workers, func(i int) {
		var tmp cdefBlock
		best := int64(math.MaxInt64)
		for j := range picked {
			s := cost(&tmp, i, h.cdefY[j], h.cdefUV[j])
			if v := s[0] + s[1]; v < best {
				best = v
				d.cdefIdx[i] = int8(j)
			}
		}
	})
}
