package hevc

import "github.com/notnil/img/internal/par"

// deblock smooths the edges between blocks: all vertical ones first, then the
// horizontal ones.
func (p *picture) deblock(workers int) {
	any := false
	var last *sliceHeader
	for _, h := range p.slices {
		if h != last {
			any, last = any || !h.noDeblock, h
		}
	}
	if !any {
		return
	}
	rows := p.ctbH
	par.Rows(rows, 1, workers, func(lo, hi int) {
		for r := lo; r < hi; r++ {
			p.deblockRow(r, edgeV)
		}
	})
	par.Rows(rows, 1, workers, func(lo, hi int) {
		for r := lo; r < hi; r++ {
			p.deblockRow(r, edgeH)
		}
	})
}

// deblockRow filters the edges of one direction in a row of coding tree
// blocks.
func (p *picture) deblockRow(r int, dir uint8) {
	size := 1 << p.ctb
	y0, y1 := r<<p.ctb, min((r+1)<<p.ctb, p.h)
	chroma := p.arrayType() != 0
	luma := &p.frame.Planes[0]
	dx, dy := 2, 1 // spacing of the edges in 4x4 blocks
	stepC := 0
	if dir == edgeH {
		dx, dy = 1, 2
	}
	if chroma { // chroma edges lie on a grid of eight chroma samples
		stepC = 8<<p.subX - 1
		if dir == edgeH {
			stepC = 8<<p.subY - 1
		}
	}
	for y := y0 >> 2; y < y1>>2; y += dy {
		flags := p.flags[y*p.w4:][:p.w4]
		for x := 0; x < p.w4; x += dx {
			if flags[x]&dir == 0 {
				continue
			}
			h := p.slices[r*p.ctbW+x<<2/size]
			px, py := x-1, y
			at, across, along := y<<2*luma.Stride+x<<2, 1, luma.Stride
			if dir == edgeH {
				px, py = x, y-1
				across, along = along, across
			}
			keepP := p.flags[py*p.w4+px]&noFilter != 0
			keepQ := flags[x]&noFilter != 0
			qp := (int(p.qp[y>>1*p.w8+x>>1]) + int(p.qp[py>>1*p.w8+px>>1]) + 1) >> 1
			beta := int(betaTable[min(max(qp+h.beta, 0), 51)]) << (p.depthY - 8)
			tc := int(tcTable[min(max(qp+2+h.tc, 0), 53)]) << (p.depthY - 8)
			if beta != 0 {
				deblockLuma(luma.Pix, at, across, along, beta, tc, 1<<p.depthY-1, keepP, keepQ)
			}
			pos := x << 2
			if dir == edgeH {
				pos = y << 2
			}
			if !chroma || pos&stepC != 0 {
				continue
			}
			for c := 1; c <= 2; c++ {
				q := chromaQuantizer(qp+p.pps.qpOffset[c], p.arrayType())
				tc := int(tcTable[min(max(q+2+h.tc, 0), 53)]) << (p.depthC - 8)
				if tc == 0 {
					continue
				}
				pl := &p.frame.Planes[c]
				at, across, along, n := y<<2>>p.subY*pl.Stride+x<<2>>p.subX, 1, pl.Stride, 4>>p.subY
				if dir == edgeH {
					across, along, n = along, across, 4>>p.subX
				}
				deblockChroma(pl.Pix, at, across, along, n, tc, 1<<p.depthC-1, keepP, keepQ)
			}
		}
	}
}

func clip3(v, lo, hi int) int { return min(max(v, lo), hi) }

// deblockLuma filters four lines across an edge. The samples of a line are s
// apart, the lines st.
func deblockLuma(pix []uint16, at, s, st, beta, tc, maxv int, keepP, keepQ bool) {
	pix = pix[at-4*s:]
	_ = pix[3*st+7*s]
	at = 4 * s
	second := func(o, d int) int {
		return distance(int(pix[o+2*d])+int(pix[o]), 2*int(pix[o+d]))
	}
	end := at + 3*st
	dp0, dp3 := second(at-s, -s), second(end-s, -s)
	dq0, dq3 := second(at, s), second(end, s)
	if dp0+dp3+dq0+dq3 >= beta {
		return
	}
	strong := func(o, d int) bool {
		p0, q0 := int(pix[o-s]), int(pix[o])
		return 2*d < beta>>2 && distance(int(pix[o-4*s]), p0)+distance(int(pix[o+3*s]), q0) < beta>>3 &&
			distance(p0, q0) < (5*tc+1)>>1
	}
	if strong(at, dp0+dq0) && strong(end, dp3+dq3) {
		t := 2 * tc
		for range 4 {
			p3, p2, p1, p0 := int(pix[at-4*s]), int(pix[at-3*s]), int(pix[at-2*s]), int(pix[at-s])
			q0, q1, q2, q3 := int(pix[at]), int(pix[at+s]), int(pix[at+2*s]), int(pix[at+3*s])
			if !keepP {
				pix[at-s] = uint16(clip3((p2+2*p1+2*p0+2*q0+q1+4)>>3, p0-t, p0+t))
				pix[at-2*s] = uint16(clip3((p2+p1+p0+q0+2)>>2, p1-t, p1+t))
				pix[at-3*s] = uint16(clip3((2*p3+3*p2+p1+p0+q0+4)>>3, p2-t, p2+t))
			}
			if !keepQ {
				pix[at] = uint16(clip3((p1+2*p0+2*q0+2*q1+q2+4)>>3, q0-t, q0+t))
				pix[at+s] = uint16(clip3((p0+q0+q1+q2+2)>>2, q1-t, q1+t))
				pix[at+2*s] = uint16(clip3((p0+q0+q1+3*q2+2*q3+4)>>3, q2-t, q2+t))
			}
			at += st
		}
		return
	}
	side := (beta + beta>>1) >> 3
	moreP, moreQ := dp0+dp3 < side && !keepP, dq0+dq3 < side && !keepQ
	for range 4 {
		p2, p1, p0 := int(pix[at-3*s]), int(pix[at-2*s]), int(pix[at-s])
		q0, q1, q2 := int(pix[at]), int(pix[at+s]), int(pix[at+2*s])
		d := (9*(q0-p0) - 3*(q1-p1) + 8) >> 4
		if max(d, -d) < 10*tc {
			d = clip3(d, -tc, tc)
			if !keepP {
				pix[at-s] = uint16(clip3(p0+d, 0, maxv))
			}
			if !keepQ {
				pix[at] = uint16(clip3(q0-d, 0, maxv))
			}
			if moreP {
				pix[at-2*s] = uint16(clip3(p1+clip3(((p2+p0+1)>>1-p1+d)>>1, -(tc>>1), tc>>1), 0, maxv))
			}
			if moreQ {
				pix[at+s] = uint16(clip3(q1+clip3(((q2+q0+1)>>1-q1-d)>>1, -(tc>>1), tc>>1), 0, maxv))
			}
		}
		at += st
	}
}

func deblockChroma(pix []uint16, at, s, st, n, tc, maxv int, keepP, keepQ bool) {
	for range n {
		p1, p0, q0, q1 := int(pix[at-2*s]), int(pix[at-s]), int(pix[at]), int(pix[at+s])
		d := clip3((4*(q0-p0)+p1-q1+4)>>3, -tc, tc)
		if !keepP {
			pix[at-s] = uint16(clip3(p0+d, 0, maxv))
		}
		if !keepQ {
			pix[at] = uint16(clip3(q0-d, 0, maxv))
		}
		at += st
	}
}
