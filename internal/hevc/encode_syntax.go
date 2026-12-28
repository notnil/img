package hevc

import "math/bits"

// derived is the chroma mode that follows luma. The other codes are indices
// of chromaModes.
const derivedMode = 4

// unit is a coding unit as the encoder decided on it.
type unit struct {
	lg     uint8
	split  bool // into four transforms
	parts  bool // that have a luma mode each
	luma   [4]uint8
	chroma [4]uint8 // codes
	tx     [3][4]txBlock
}

// txBlock tells where the levels of a transform block are.
type txBlock struct {
	at    int32
	n     int16 // up to and with the last one that is not zero
	skip  bool  // no transform
	scale int8  // share of luma to add, in eighths
}

// chromaOf resolves a chroma mode code.
func chromaOf(code, luma uint8) int {
	if code == derivedMode {
		return int(luma)
	}
	if m := chromaModes[code&3]; m != int(luma) {
		return m
	}
	return 34
}

// treeOutput is a coded tree block before entropy coding.
type treeOutput struct {
	units  []unit
	levels []int16 // in scan order
}

// writer turns decisions into syntax. It reads modes and depths from the
// picture, which the search has filled.
type writer struct {
	coder
	*picture
	seg        *segment
	rice       [4]uint8
	ctbX, ctbY int
	left, up   bool
	in         *treeOutput
	targets    []int8 // quantization parameters by coding tree block
	target     int
	lastQP     int
	qpCoded    bool
	next       int
}

func b2u(v bool) uint32 {
	if v {
		return 1
	}
	return 0
}

// treeBlock writes the coding tree block at column x and row y.
func (w *writer) treeBlock(x, y int, in *treeOutput) {
	w.ctbX, w.ctbY = x<<w.ctb, y<<w.ctb
	w.left, w.up = x > 0, y > 0
	w.in, w.next = in, 0
	w.qpCoded = !w.pps.cuDelta
	w.target = int(w.targets[y*w.ctbW+x])
	if x == 0 {
		w.lastQP = w.seg.qp
	}
	if w.sao && !w.dry {
		w.saoSyntax(y*w.ctbW + x)
	}
	w.quadtree(w.ctbX, w.ctbY, w.ctb, 0)
}

// splitContext returns the context of the split flag of a block.
func (p *picture) splitContext(x, y, depth int, left, up bool) int {
	ctx := ctxSplit
	at := y>>3*p.w8 + x>>3
	if left && int(p.depth[at-1]) > depth {
		ctx++
	}
	if up && int(p.depth[at-p.w8]) > depth {
		ctx++
	}
	return ctx
}

func (w *writer) quadtree(x, y, lg, depth int) {
	size := 1 << lg
	split := int(w.in.units[w.next].lg) < lg
	if lg > w.minCb && x+size <= w.w && y+size <= w.h {
		w.bin(w.splitContext(x, y, depth, x > w.ctbX || w.left, y > w.ctbY || w.up), b2u(split))
	}
	if !split {
		w.unit(x, y, &w.in.units[w.next])
		if w.dry {
			fill(w.qp, w.w8, x>>3, y>>3, size>>3, size>>3, int8(w.lastQP))
		}
		w.next++
		return
	}
	half := size >> 1
	for i := range 4 {
		cx, cy := x+i&1*half, y+i>>1*half
		if cx < w.w && cy < w.h {
			w.quadtree(cx, cy, lg-1, depth+1)
		}
	}
}

// likely returns the candidate modes of the luma block at (x, y).
func (p *picture) likely(x, y int, left, up bool) [3]int {
	a, b := modeDC, modeDC
	at := y>>2*p.w4 + x>>2
	if left {
		a = int(p.mode[at-1])
	}
	if up {
		b = int(p.mode[at-p.w4])
	}
	return candidates(a, b)
}

func (w *writer) unit(x, y int, u *unit) {
	lg := int(u.lg)
	if w.pps.bypass {
		w.bin(ctxBypass, 1)
	}
	if lg == w.minCb {
		w.bin(ctxPart, b2u(!u.parts))
	}
	parts, size := 1, 1<<lg
	if u.parts {
		parts, size = 4, size>>1
	}
	var place [4]int // among the candidates, or -1
	var cand [4][3]int
	for i := range parts {
		px, py := x+i&1*size, y+i>>1*size
		cand[i] = w.likely(px, py, px > w.ctbX || w.left, py > w.ctbY)
		place[i] = -1
		for k, m := range cand[i] {
			if m == int(u.luma[i]) {
				place[i] = k
			}
		}
		w.bin(ctxPrevIntra, b2u(place[i] >= 0))
	}
	for i := range parts {
		switch place[i] {
		case -1:
			m := int(u.luma[i])
			for _, c := range cand[i] {
				if c < int(u.luma[i]) {
					m--
				}
			}
			w.raw(uint32(m), 5)
		case 0:
			w.raw(0, 1)
		default:
			w.raw(uint32(1+place[i]), 2)
		}
	}
	kind := w.arrayType()
	if kind != 0 {
		if kind != 3 {
			parts = 1
		}
		for i := range parts {
			w.bin(ctxChroma, b2u(u.chroma[i] != derivedMode))
			if u.chroma[i] != derivedMode {
				w.raw(uint32(u.chroma[i]), 2)
			}
		}
	}

	if lg <= w.maxTb && !u.parts && w.maxDepthIntra > 0 {
		w.bin(ctxSplitTx+5-lg, b2u(u.split))
	}
	var cbf [3]bool
	if kind != 0 {
		for c := 1; c <= 2; c++ {
			for i := range u.tx[c] {
				cbf[c] = cbf[c] || u.tx[c][i].n > 0
			}
			w.bin(ctxCbfChroma, b2u(cbf[c]))
		}
	}
	if !u.split {
		w.bin(ctxCbfLuma+1, b2u(u.tx[0][0].n > 0))
		w.deltaQP(u.tx[0][0].n > 0 || cbf[1] || cbf[2])
		w.blocks(u, 0, lg, true)
		return
	}
	lg--
	for i := range 4 {
		if kind == 3 || kind != 0 && lg > 2 {
			for c := 1; c <= 2; c++ {
				if cbf[c] {
					w.bin(ctxCbfChroma+1, b2u(u.tx[c][i].n > 0))
				}
			}
		}
		w.bin(ctxCbfLuma, b2u(u.tx[0][i].n > 0))
		coded := cbf[1] || cbf[2]
		if kind == 3 || lg > 2 {
			coded = u.tx[1][i].n|u.tx[2][i].n > 0
		}
		w.deltaQP(coded || u.tx[0][i].n > 0)
		w.blocks(u, i, lg, kind == 3 || lg > 2 || i == 3)
	}
}

// deltaQP writes the quantization parameter along with the first coefficients
// of a coding tree block.
func (w *writer) deltaQP(coded bool) {
	if w.qpCoded || !coded {
		return
	}
	w.qpCoded = true
	d := w.target - w.lastQP
	w.lastQP = w.target
	n := max(d, -d)
	for i := range min(n+1, 5) {
		w.bin(ctxQPDelta+min(i, 1), b2u(i < n))
	}
	if n >= 5 {
		v := n - 5 + 1
		k := bits.Len(uint(v)) - 1
		w.raw(1<<(k+1)-2, k+1)
		w.raw(uint32(v-1<<k), k)
	}
	if n > 0 {
		w.raw(b2u(d < 0), 1)
	}
}

// blocks writes the coefficients of transform i of a unit.
func (w *writer) blocks(u *unit, i, lg int, chroma bool) {
	part := 0
	if u.parts {
		part = i
	}
	if t := &u.tx[0][i]; t.n > 0 {
		w.coefs(w.in.levels[t.at:][:t.n], lg, 0, int(u.luma[part]), t.skip)
	}
	kind := w.arrayType()
	if kind == 0 || !chroma {
		return
	}
	if kind != 3 {
		part = 0
		if lg > 2 {
			lg--
		} else {
			i = 0 // one block for all four of luma
		}
	}
	mode := chromaOf(u.chroma[part], u.luma[part])
	for c := 1; c <= 2; c++ {
		t := &u.tx[c][i]
		if w.pps.crossComponent && u.tx[0][i].n > 0 && u.chroma[part] == derivedMode {
			w.crossScale(c-1, int(t.scale))
		}
		if t.n > 0 {
			w.coefs(w.in.levels[t.at:][:t.n], lg, c, mode, t.skip)
		}
	}
}

func (w *writer) crossScale(c, v int) {
	n := bits.Len(uint(max(v, -v)))
	for i := range min(n+1, 4) {
		w.bin(ctxResScale+4*c+i, b2u(i < n))
	}
	if n > 0 {
		w.bin(ctxResSign+c, b2u(v < 0))
	}
}

// lastOf splits a coordinate of the last coefficient into a prefix and the
// suffix with its length.
func lastOf(v int) (prefix, suffix, n int) {
	if v < 4 {
		return v, 0, 0
	}
	l := bits.Len(uint(v)) - 1
	n = l - 1
	return 2*l + v>>n&1, v & (1<<n - 1), n
}

func lastContext(lg, c int) (offset, shift int) {
	if c == 0 {
		return 3*(lg-2) + (lg-1)>>2, (lg + 1) >> 2
	}
	return 15, lg - 2
}

// remaining writes the part of a level that the flags do not cover.
func (w *writer) remaining(v, rice int) {
	n := v >> rice
	if n < 4 {
		w.raw(1<<(n+1)-2, n+1)
		w.raw(uint32(v&(1<<rice-1)), rice)
		return
	}
	k := bits.Len(uint(n-2)) - 1
	n = k + 3
	v -= (1<<k + 2) << rice
	w.raw(1<<(n+1)-2, n+1)
	w.raw(uint32(v), k+rice)
}

// coefs writes the levels of a transform block, which are in scan order and end
// with one that is not zero.
func (w *writer) coefs(lv []int16, lg, c, mode int, skip bool) {
	s, p := w.sps, w.pps
	ch := min(c, 1)
	if p.transformSkip && !p.bypass && lg == 2 {
		w.bin(ctxSkipTx+ch, b2u(skip))
	}
	scan := s.scanFor(lg, c, mode)
	groups, inner := scans[scan][lg-2], (*[16]uint8)(scans[scan][2])
	end := len(lv) - 1
	last, first := end>>4, end&15
	lx := int(groups[last]&15)<<2 + int(inner[first]&15)
	ly := int(groups[last]>>4)<<2 + int(inner[first]>>4)
	if scan == scanVer {
		lx, ly = ly, lx
	}
	px, sx, nx := lastOf(lx)
	py, sy, ny := lastOf(ly)
	offset, shift := lastContext(lg, c)
	for k, n := range [2]int{px, py} {
		base := [2]int{ctxLastX, ctxLastY}[k] + offset
		for i := range n {
			w.bin(base+i>>shift, 1)
		}
		if n < 2*lg-1 {
			w.bin(base+n>>shift, 0)
		}
	}
	w.raw(uint32(sx), nx)
	w.raw(uint32(sy), ny)

	straight := s.implicitRdpcm && (skip || p.bypass) && (mode == modeHor || mode == modeVer)
	hiding := p.signHiding && !p.bypass && !straight
	flat := s.skipContext && (skip || p.bypass)
	stat := 2 - 2*ch
	if skip || p.bypass {
		stat++
	}
	groupBase, g1Base, g2Base := ctxGroup+2*ch, ctxGreater1+16*ch, ctxGreater2+4*ch
	var coded [9][9]uint8
	carry := 1
	for i := last; i >= 0; i-- {
		gx, gy := int(groups[i]&15), int(groups[i]>>4)
		near := coded[gy][gx+1] | coded[gy+1][gx]<<1
		group := lv[16*i : min(16*i+16, len(lv))]
		k := len(group) - 1
		var at [16]uint8
		n := 0
		for j := k; j >= 0; j-- {
			if group[j] != 0 {
				at[n&15] = uint8(j)
				n++
			}
		}
		infer := false
		if i < last && i > 0 {
			w.bin(groupBase+int(b2u(near != 0)), b2u(n > 0))
			if n == 0 {
				continue
			}
			infer = true
		}
		coded[gy][gx] = 1
		if i == last {
			k--
		}
		base, tab := sigContexts(scan, lg, c, i, int(near), flat)
		for ; k > 0; k-- {
			w.bin(base+int(tab[k]), b2u(group[k] != 0))
		}
		if k == 0 && !(infer && at[0] == 0) {
			ctx := base + int(tab[0])
			if i == 0 && !flat {
				ctx = ctxSig + 27*ch
			}
			w.bin(ctx, b2u(group[0] != 0))
		}
		if n == 0 {
			continue
		}
		set := 0
		if i > 0 && c == 0 {
			set = 2
		}
		if i != last && carry == 0 {
			set++
		}
		carry = 1
		big := -1
		var sign uint32
		sum := 0
		for j := range n {
			v := int(group[at[j]])
			sign <<= 1
			if v < 0 {
				sign |= 1
				v = -v
			}
			sum += v
			if j >= 8 {
				continue
			}
			w.bin(g1Base+4*set+carry, b2u(v > 1))
			if v > 1 {
				carry = 0
				if big < 0 {
					big = j
				}
			} else if carry > 0 && carry < 3 {
				carry++
			}
		}
		if big >= 0 {
			v := group[at[big]]
			w.bin(g2Base+set, b2u(max(v, -v) > 2))
		}
		if hiding && int(at[0])-int(at[n-1]) > 3 {
			w.raw(sign>>1, n-1)
		} else {
			w.raw(sign, n)
		}
		rice := 0
		if s.riceAdaptation {
			rice = int(w.rice[stat] >> 2)
		}
		fresh := true
		for j := range n {
			v := int(group[at[j]])
			v = max(v, -v)
			most := 1
			if j < 8 {
				most = 2
				if j == big {
					most = 3
				}
			}
			if v < most {
				continue
			}
			r := v - most
			w.remaining(r, rice)
			if v > 3<<rice && (rice < 4 || s.riceAdaptation) {
				rice++
			}
			if fresh && s.riceAdaptation {
				st := &w.rice[stat]
				if r >= 3<<(*st>>2) {
					*st++
				} else if 2*r < 1<<(*st>>2) && *st > 0 {
					*st--
				}
			}
			fresh = false
		}
	}
}

// sigContexts returns the contexts of the significance flags of a group by
// position. That of the very first coefficient is different.
func sigContexts(scan, lg, c, group, near int, flat bool) (base int, tab *[16]uint8) {
	base, tab = ctxSig, &sigCtxAt[scan][near&3]
	if c > 0 {
		base += 27
	}
	switch {
	case flat:
		return ctxSig + 42 + min(c, 1), &noOffsets
	case lg == 2:
		tab = &sigCtx4[scan]
	case c == 0:
		if group > 0 {
			base += 3
		}
		if lg > 3 {
			base += 21
		} else if scan == scanDiag {
			base += 9
		} else {
			base += 15
		}
	case lg == 3:
		base += 9
	default:
		base += 12
	}
	return base, tab
}

// saoSyntax writes the sample adaptive offsets of a coding tree block.
func (w *writer) saoSyntax(rs int) {
	p := &w.params[rs]
	if w.left {
		same := *p == w.params[rs-1]
		w.bin(ctxSaoMerge, b2u(same))
		if same {
			return
		}
	}
	if w.up {
		same := *p == w.params[rs-w.ctbW]
		w.bin(ctxSaoMerge, b2u(same))
		if same {
			return
		}
	}
	for c := range w.frame.Count() {
		s := &p[c]
		if c < 2 {
			w.bin(ctxSaoType, b2u(s.kind != saoOff))
			if s.kind != saoOff {
				w.raw(uint32(s.kind-saoBand), 1)
			}
		}
		if s.kind == saoOff {
			continue
		}
		depth := w.depthY
		if c > 0 {
			depth = w.depthC
		}
		most := 1<<(min(depth, 10)-5) - 1
		for _, v := range s.offset {
			v := int(max(v, -v))
			for range v {
				w.raw(1, 1)
			}
			if v < most {
				w.raw(0, 1)
			}
		}
		if s.kind == saoBand {
			for _, v := range s.offset {
				if v != 0 {
					w.raw(b2u(v < 0), 1)
				}
			}
			w.raw(uint32(s.class), 5)
		} else if c != 2 {
			w.raw(uint32(s.class), 2)
		}
	}
}
