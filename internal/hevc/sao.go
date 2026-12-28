package hevc

import (
	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
)

const (
	saoOff = iota
	saoBand
	saoEdge
)

// saoParams are the sample adaptive offsets of a coding tree block.
type saoParams [3]saoComponent

type saoComponent struct {
	kind   uint8
	class  uint8 // direction of an edge offset, or the first band
	offset [4]int16
}

func (w *worker) readSao(rs int) {
	if w.left && w.bin(ctxSaoMerge) != 0 {
		w.params[rs] = w.params[rs-1]
		return
	}
	if w.up && w.bin(ctxSaoMerge) != 0 {
		w.params[rs] = w.params[rs-w.ctbW]
		return
	}
	p := &w.params[rs]
	for c := range w.frame.Count() {
		s := &p[c]
		if !w.seg.sao[min(c, 1)] {
			continue
		}
		if c == 2 {
			s.kind, s.class = p[1].kind, p[1].class
		} else if w.bin(ctxSaoType) != 0 {
			s.kind = saoBand + uint8(w.bypass())
		}
		if s.kind == saoOff {
			continue
		}
		depth := w.depthY
		if c > 0 {
			depth = w.depthC
		}
		most := 1<<(min(depth, 10)-5) - 1
		for i := range s.offset {
			v := 0
			for v < most && w.bypass() != 0 {
				v++
			}
			s.offset[i] = int16(v << w.pps.saoShift[min(c, 1)])
		}
		if s.kind == saoBand {
			for i, v := range s.offset {
				if v != 0 && w.bypass() != 0 {
					s.offset[i] = -v
				}
			}
			s.class = uint8(w.bypassBits(5))
			continue
		}
		s.offset[2], s.offset[3] = -s.offset[2], -s.offset[3]
		if c != 2 {
			s.class = uint8(w.bypassBits(2))
		}
	}
}

// offset applies the sample adaptive offsets.
func (p *picture) offset(workers int) {
	if !p.sao {
		return
	}
	restricted := false // some block may not look at its neighbors
	for _, h := range p.slices {
		restricted = restricted || !h.across
	}
	restricted = restricted || !p.pps.acrossTiles
	for c := range p.frame.Count() {
		on := make([]bool, p.ctbH)
		any := false
		for i := range p.params {
			if p.params[i][c].kind != saoOff {
				on[i/p.ctbW], any = true, true
			}
		}
		if !any {
			continue
		}
		pl := &p.frame.Planes[c]
		lg := p.ctb
		if c > 0 {
			lg -= p.subY
		}
		// The lines next to a row, before that row changes them.
		stride := pl.W
		near := mem.Uint16.Zeroed(2 * p.ctbH * stride)
		for r := range p.ctbH {
			if !on[r] {
				continue
			}
			if r > 0 {
				copy(near[2*r*stride:][:stride], pl.Row(r<<lg-1))
			}
			if (r+1)<<lg < pl.H {
				copy(near[(2*r+1)*stride:][:stride], pl.Row((r+1)<<lg))
			}
		}
		par.Rows(p.ctbH, 1, workers, func(lo, hi int) {
			st := pl.W + 32
			buf := mem.Uint16.Zeroed(st * (1<<lg + 2))
			defer mem.Uint16.Put(buf)
			for r := lo; r < hi; r++ {
				if !on[r] {
					continue
				}
				h := min(1<<lg, pl.H-r<<lg)
				copy(buf[1:], near[2*r*stride:][:stride])
				for y := range h {
					copy(buf[(y+1)*st+1:], pl.Row(r<<lg+y))
				}
				copy(buf[(h+1)*st+1:], near[(2*r+1)*stride:][:stride])
				p.offsetRow(c, r, h, buf, st, restricted)
			}
		})
		mem.Uint16.Put(near)
	}
}

// offsetRow filters a row of coding tree blocks. src holds the samples before
// the filter with a margin of one on each side.
func (p *picture) offsetRow(c, r, h int, src []uint16, st int, restricted bool) {
	pl := &p.frame.Planes[c]
	sx, sy, depth := 0, 0, p.depthY
	if c > 0 {
		sx, sy, depth = p.subX, p.subY, p.depthC
	}
	size := 1 << p.ctb >> sx
	top := r << p.ctb >> sy
	for i := range p.ctbW {
		rs := r*p.ctbW + i
		s := &p.params[rs][c]
		if s.kind == saoOff {
			continue
		}
		x0 := i * size
		w := min(size, pl.W-x0)
		dst := pl.Pix[top*pl.Stride+x0:]
		in := src[st+1+x0:]
		if s.kind == saoBand {
			for y := range h {
				saoBands(dst[y*pl.Stride:][:w], in[y*st:], &s.offset, int(s.class), depth)
			}
		} else {
			d := [4]int{1, st, st + 1, st - 1}[s.class]
			offsets := [5]int16{s.offset[0], s.offset[1], 0, s.offset[2], s.offset[3]}
			for y := range h {
				o := st + 1 + x0 + y*st
				saoEdges(dst[y*pl.Stride:][:w], src[o:], src[o-d:], src[o+d:], &offsets, 1<<depth-1)
			}
			// Put back the samples that compare with one out of reach. On a
			// diagonal, a corner looks past the corner of the block only.
			keep := func(dx, dy, x, y, w, h int) {
				if p.reach(rs, i+dx, r+dy, restricted) {
					return
				}
				for j := range h {
					copy(dst[(y+j)*pl.Stride+x:][:w], in[(y+j)*st+x:])
				}
			}
			switch s.class {
			case 0:
				keep(-1, 0, 0, 0, 1, h)
				keep(1, 0, w-1, 0, 1, h)
			case 1:
				keep(0, -1, 0, 0, w, 1)
				keep(0, 1, 0, h-1, w, 1)
			case 2:
				keep(-1, 0, 0, 1, 1, h-1)
				keep(1, 0, w-1, 0, 1, h-1)
				keep(0, -1, 1, 0, w-1, 1)
				keep(0, 1, 0, h-1, w-1, 1)
				keep(-1, -1, 0, 0, 1, 1)
				keep(1, 1, w-1, h-1, 1, 1)
			default:
				keep(-1, 0, 0, 0, 1, h-1)
				keep(1, 0, w-1, 1, 1, h-1)
				keep(0, -1, 0, 0, w-1, 1)
				keep(0, 1, 1, h-1, w-1, 1)
				keep(1, -1, w-1, 0, 1, 1)
				keep(-1, 1, 0, h-1, 1, 1)
			}
		}
		if p.pcmNoFilter || p.pps.bypass {
			bw, bh := 4>>sx, 4>>sy
			for y := 0; y < h; y += bh {
				flags := p.flags[(top+y)<<sy>>2*p.w4+x0<<sx>>2:]
				for x := 0; x < w; x += bw {
					if flags[x<<sx>>2]&noFilter == 0 {
						continue
					}
					for j := range bh {
						copy(dst[(y+j)*pl.Stride+x:][:bw], in[(y+j)*st+x:])
					}
				}
			}
		}
	}
}

// reach reports whether the block at raster address rs may use samples of the
// one at column x and row y.
func (p *picture) reach(rs, x, y int, restricted bool) bool {
	if x < 0 || y < 0 || x >= p.ctbW || y >= p.ctbH {
		return false
	}
	o := y*p.ctbW + x
	if !restricted {
		return true
	}
	if a, b := p.slices[rs], p.slices[o]; a != b {
		late := a
		if b.start > a.start {
			late = b
		}
		if !late.across {
			return false
		}
	}
	return p.pps.acrossTiles || p.pps.tileOf[rs] == p.pps.tileOf[o]
}

// saoBandsScalar adds an offset to the samples in four of the thirty-two bands
// of values, from the given first one on.
func saoBandsScalar(dst, src []uint16, offset *[4]int16, first, depth int) {
	var table [32]int32
	for i, v := range offset {
		table[(first+i)&31] = int32(v)
	}
	shift, maxv := uint(depth-5), int32(1)<<depth-1
	src = src[:len(dst)]
	for i, v := range src {
		dst[i] = uint16(min(max(int32(v)+table[v>>shift&31], 0), maxv))
	}
}

// saoEdgesScalar compares each sample with a neighbor on both sides. offsets
// holds what to add for a valley, a concave corner, nothing, a convex corner
// and a peak.
func saoEdgesScalar(dst, src, a, b []uint16, offsets *[5]int16, maxv int32) {
	src, a, b = src[:len(dst)], a[:len(dst)], b[:len(dst)]
	for i, v := range src {
		k := 2 + sign(v, a[i]) + sign(v, b[i])
		dst[i] = uint16(min(max(int32(v)+int32(offsets[k]), 0), maxv))
	}
}

func sign(a, b uint16) int {
	switch {
	case a > b:
		return 1
	case a < b:
		return -1
	}
	return 0
}
