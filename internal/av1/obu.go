package av1

import "math/bits"

type bitReader struct {
	data []byte
	pos  int
	err  bool
}

func (r *bitReader) bit() int {
	i := r.pos >> 3
	if i >= len(r.data) {
		r.err = true
		return 0
	}
	v := r.data[i] >> (7 - r.pos&7) & 1
	r.pos++
	return int(v)
}

func (r *bitReader) flag() bool { return r.bit() != 0 }

func (r *bitReader) bits(n int) int {
	v := 0
	for ; n > 0; n-- {
		v = v<<1 | r.bit()
	}
	return v
}

// signed reads an n-bit two's complement value.
func (r *bitReader) signed(n int) int {
	v := r.bits(n)
	return v - v>>(n-1)<<n
}

func (r *bitReader) uniform(n int) int {
	l := bits.Len(uint(n))
	m := 1<<l - n
	v := r.bits(l - 1)
	if v < m {
		return v
	}
	return v<<1 - m + r.bit()
}

func (r *bitReader) align() { r.pos = (r.pos + 7) &^ 7 }

const adaptive = 2

type seqHeader struct {
	profile        int
	still, reduced bool
	decoderModel   bool
	equalInterval  bool
	removalLen     int
	presentLen     int
	opIdc          []int
	opModel        []bool
	wBits, hBits   int
	maxW, maxH     int
	frameIDs       bool
	deltaIDLen     int
	idLen          int
	sb128          bool
	filterIntra    bool
	intraEdge      bool
	screenContent  int
	intMV          int
	orderHintBits  int
	superRes       bool
	cdef           bool
	restoration    bool
	bitDepth       int
	mono           bool
	pri, trc, mtrx int
	fullRange      bool
	subX, subY     int
	separateUV     bool
	filmGrain      bool
}

func (h *seqHeader) layout() int {
	switch {
	case h.mono:
		return layout400
	case h.subY != 0:
		return layout420
	case h.subX != 0:
		return layout422
	}
	return layout444
}

func parseSeqHeader(data []byte) (*seqHeader, error) {
	r := &bitReader{data: data}
	h := new(seqHeader)
	h.profile = r.bits(3)
	if h.profile > 2 {
		return nil, errInvalid
	}
	h.still = r.flag()
	h.reduced = r.flag()
	if h.reduced {
		r.bits(5)
		h.opIdc, h.opModel = []int{0}, []bool{false}
	} else {
		delayLen := 0
		if r.flag() { // timing info
			r.bits(32)
			r.bits(32)
			if h.equalInterval = r.flag(); h.equalInterval {
				n := 0
				for !r.flag() && n < 32 && !r.err {
					n++
				}
				r.bits(n)
			}
			if h.decoderModel = r.flag(); h.decoderModel {
				delayLen = r.bits(5) + 1
				r.bits(32)
				h.removalLen = r.bits(5) + 1
				h.presentLen = r.bits(5) + 1
			}
		}
		display := r.flag()
		n := r.bits(5) + 1
		for range n {
			h.opIdc = append(h.opIdc, r.bits(12))
			if r.bits(5) > 7 {
				r.bit()
			}
			model := h.decoderModel && r.flag()
			if model {
				r.bits(delayLen)
				r.bits(delayLen)
				r.bit()
			}
			h.opModel = append(h.opModel, model)
			if display && r.flag() {
				r.bits(4)
			}
		}
	}
	h.wBits = r.bits(4) + 1
	h.hBits = r.bits(4) + 1
	h.maxW = r.bits(h.wBits) + 1
	h.maxH = r.bits(h.hBits) + 1
	if !h.reduced {
		if h.frameIDs = r.flag(); h.frameIDs {
			h.deltaIDLen = r.bits(4) + 2
			h.idLen = r.bits(3) + h.deltaIDLen + 1
		}
	}
	h.sb128 = r.flag()
	h.filterIntra = r.flag()
	h.intraEdge = r.flag()
	h.screenContent, h.intMV = adaptive, adaptive
	if !h.reduced {
		r.bits(4) // inter tools
		order := r.flag()
		if order {
			r.bits(2)
		}
		if !r.flag() {
			h.screenContent = r.bit()
		}
		if h.screenContent != 0 {
			if !r.flag() {
				h.intMV = r.bit()
			}
		}
		if order {
			h.orderHintBits = r.bits(3) + 1
		}
	}
	h.superRes = r.flag()
	h.cdef = r.flag()
	h.restoration = r.flag()

	h.bitDepth = 8
	if r.flag() {
		h.bitDepth = 10
		if h.profile == 2 && r.flag() {
			h.bitDepth = 12
		}
	}
	h.mono = h.profile != 1 && r.flag()
	h.pri, h.trc, h.mtrx = 2, 2, 2
	if r.flag() {
		h.pri, h.trc, h.mtrx = r.bits(8), r.bits(8), r.bits(8)
	}
	h.subX, h.subY = 1, 1
	switch {
	case h.mono:
		h.fullRange = r.flag()
	case h.pri == 1 && h.trc == 13 && h.mtrx == 0:
		h.subX, h.subY = 0, 0
		h.fullRange = true
		if h.profile == 0 || h.profile == 2 && h.bitDepth != 12 {
			return nil, errInvalid
		}
	default:
		h.fullRange = r.flag()
		switch {
		case h.profile == 1:
			h.subX, h.subY = 0, 0
		case h.profile == 2 && h.bitDepth == 12:
			h.subX = r.bit()
			h.subY = 0
			if h.subX != 0 {
				h.subY = r.bit()
			}
		case h.profile == 2:
			h.subY = 0
		}
		if h.subX&h.subY != 0 {
			r.bits(2)
		}
	}
	if !h.mono {
		h.separateUV = r.flag()
	}
	h.filmGrain = r.flag()
	if r.err {
		return nil, errShort
	}
	return h, nil
}

type segment struct {
	deltaQ int
	lf     [4]int
	skip   bool
}

type frameHeader struct {
	key           bool
	refresh       int
	w, h          int // coded size
	upW           int // width after super-resolution
	denom         int
	noCDFUpdate   bool
	screenContent bool
	intrabc       bool

	tileCols, tileRows int
	log2Cols, log2Rows int
	colStart, rowStart []int // in superblocks, with the end appended
	tileSizeBytes      int

	qidx  int
	qd    [3][2]int // per plane: DC and AC offsets
	useQM bool
	qm    [3]int

	segEnabled bool
	segPreskip bool
	segLast    int
	seg        [maxSegments]segment
	segQ       [maxSegments]int
	lossless   [maxSegments]bool
	allLossles bool

	deltaQ, deltaLF, deltaLFMulti bool
	deltaQRes, deltaLFRes         int

	lfLevel   [4]int // luma vertical, luma horizontal, U, V
	sharpness int
	lfDelta   bool
	lfIntra   int // level offset of intra blocks

	cdefDamping int
	cdefBits    int
	cdefY       [8]int
	cdefUV      [8]int

	lrType [3]int
	lrUnit [3]int // log2 of the unit size

	txSwitchable bool
	reducedTx    bool

	grain *filmGrain
}

type filmGrain struct {
	seed       uint32
	y          [][2]int
	uv         [2][][2]int
	fromLuma   bool
	scaleShift int
	lag        int
	arY        [24]int
	arUV       [2][25]int
	arShift    int
	grainShift int
	mult       [2]int
	lumaMult   [2]int
	offset     [2]int
	overlap    bool
	clip       bool
}

// errShowExisting marks a header that only shows an earlier frame.
type frameKind int

const (
	kindFrame frameKind = iota
	kindShowExisting
	kindInter
)

func parseFrameHeader(r *bitReader, s *seqHeader, tid, sid int) (*frameHeader, frameKind, error) {
	h := new(frameHeader)
	frameType, show, showable := 0, true, false
	resilient := true
	if !s.reduced {
		if r.flag() {
			return nil, kindShowExisting, nil
		}
		frameType = r.bits(2)
		show = r.flag()
		if show {
			if s.decoderModel && !s.equalInterval {
				r.bits(s.presentLen)
			}
			showable = frameType != 0
		} else {
			showable = r.flag()
		}
		if frameType&1 != 0 {
			return nil, kindInter, nil
		}
		if !(frameType == 0 && show) {
			resilient = r.flag()
		}
	}
	h.key = frameType == 0
	h.noCDFUpdate = r.flag()
	if s.screenContent == adaptive {
		h.screenContent = r.flag()
	} else {
		h.screenContent = s.screenContent != 0
	}
	if h.screenContent && s.intMV == adaptive {
		r.bit()
	}
	if s.frameIDs {
		r.bits(s.idLen)
	}
	sizeOverride := !s.reduced && r.flag()
	r.bits(s.orderHintBits)
	if s.decoderModel && r.flag() {
		for i, idc := range s.opIdc {
			if s.opModel[i] && (idc == 0 || idc>>tid&1 != 0 && idc>>(sid+8)&1 != 0) {
				r.bits(s.removalLen)
			}
		}
	}
	h.refresh = 0xff
	if !(h.key && show) {
		h.refresh = r.bits(8)
	}
	if h.refresh != 0xff && resilient {
		r.bits(8 * s.orderHintBits)
	}

	h.upW, h.h = s.maxW, s.maxH
	if sizeOverride {
		h.upW = r.bits(s.wBits) + 1
		h.h = r.bits(s.hBits) + 1
	}
	h.w, h.denom = h.upW, 8
	if s.superRes && r.flag() {
		h.denom = 9 + r.bits(3)
		h.w = max((h.upW*8+h.denom/2)/h.denom, min(16, h.upW))
	}
	if r.flag() { // render size
		r.bits(32)
	}
	if h.screenContent && h.w == h.upW {
		h.intrabc = r.flag()
	}
	if !s.reduced && !h.noCDFUpdate {
		r.bit()
	}
	if err := h.parseTiles(r, s); err != nil {
		return nil, 0, err
	}
	h.parseQuant(r, s)
	h.parseSegments(r)
	if h.qidx != 0 {
		if h.deltaQ = r.flag(); h.deltaQ {
			h.deltaQRes = r.bits(2)
			if !h.intrabc {
				if h.deltaLF = r.flag(); h.deltaLF {
					h.deltaLFRes = r.bits(2)
					h.deltaLFMulti = r.flag()
				}
			}
		}
	}
	noDelta := h.qd == [3][2]int{}
	h.allLossles = true
	for i := range h.segQ {
		h.segQ[i] = h.qidx
		if h.segEnabled {
			h.segQ[i] = clip(h.qidx+h.seg[i].deltaQ, 0, 255)
		}
		h.lossless[i] = h.segQ[i] == 0 && noDelta
		h.allLossles = h.allLossles && h.lossless[i]
	}
	h.parseFilters(r, s)
	h.txSwitchable = !h.allLossles && r.flag()
	h.reducedTx = r.flag()
	if s.filmGrain && (show || showable) {
		if err := h.parseGrain(r, s); err != nil {
			return nil, 0, err
		}
	}
	if r.err {
		return nil, 0, errShort
	}
	return h, kindFrame, nil
}

func tileLog2(size, target int) int {
	k := 0
	for size<<k < target {
		k++
	}
	return k
}

func (h *frameHeader) parseTiles(r *bitReader, s *seqHeader) error {
	shift := 6 + b2i(s.sb128)
	sbw := (h.w + 1<<shift - 1) >> shift
	sbh := (h.h + 1<<shift - 1) >> shift
	maxW := 4096 >> shift
	maxArea := 4096 * 2304 >> (2 * shift)
	minCols := tileLog2(maxW, sbw)
	maxCols := tileLog2(1, min(sbw, 64))
	maxRows := tileLog2(1, min(sbh, 64))
	minTiles := max(tileLog2(maxArea, sbw*sbh), minCols)
	if r.flag() {
		h.log2Cols = minCols
		for h.log2Cols < maxCols && r.flag() {
			h.log2Cols++
		}
		w := 1 + (sbw-1)>>h.log2Cols
		for x := 0; x < sbw; x += w {
			h.colStart = append(h.colStart, x)
		}
		h.log2Rows = max(minTiles-h.log2Cols, 0)
		for h.log2Rows < maxRows && r.flag() {
			h.log2Rows++
		}
		n := 1 + (sbh-1)>>h.log2Rows
		for y := 0; y < sbh; y += n {
			h.rowStart = append(h.rowStart, y)
		}
	} else {
		widest := 0
		for x := 0; x < sbw; {
			if len(h.colStart) == 64 {
				return errInvalid
			}
			n := 1
			if lim := min(sbw-x, maxW); lim > 1 {
				n = 1 + r.uniform(lim)
			}
			h.colStart = append(h.colStart, x)
			x += n
			widest = max(widest, n)
		}
		h.log2Cols = tileLog2(1, len(h.colStart))
		area := sbw * sbh
		if minTiles != 0 {
			area >>= minTiles + 1
		}
		maxH := max(area/widest, 1)
		for y := 0; y < sbh; {
			if len(h.rowStart) == 64 {
				return errInvalid
			}
			n := 1
			if lim := min(sbh-y, maxH); lim > 1 {
				n = 1 + r.uniform(lim)
			}
			h.rowStart = append(h.rowStart, y)
			y += n
		}
		h.log2Rows = tileLog2(1, len(h.rowStart))
	}
	h.tileCols, h.tileRows = len(h.colStart), len(h.rowStart)
	if h.tileCols > 64 || h.tileRows > 64 {
		return errInvalid
	}
	h.colStart = append(h.colStart, sbw)
	h.rowStart = append(h.rowStart, sbh)
	if h.log2Cols+h.log2Rows > 0 {
		if r.bits(h.log2Cols+h.log2Rows) >= h.tileCols*h.tileRows {
			return errInvalid
		}
		h.tileSizeBytes = r.bits(2) + 1
	}
	return nil
}

func (h *frameHeader) parseQuant(r *bitReader, s *seqHeader) {
	delta := func() int {
		if r.flag() {
			return r.signed(7)
		}
		return 0
	}
	h.qidx = r.bits(8)
	h.qd[0][0] = delta()
	if !s.mono {
		diff := s.separateUV && r.flag()
		h.qd[1][0] = delta()
		h.qd[1][1] = delta()
		h.qd[2] = h.qd[1]
		if diff {
			h.qd[2][0] = delta()
			h.qd[2][1] = delta()
		}
	}
	if h.useQM = r.flag(); h.useQM {
		h.qm[0] = r.bits(4)
		h.qm[1] = r.bits(4)
		h.qm[2] = h.qm[1]
		if s.separateUV {
			h.qm[2] = r.bits(4)
		}
	}
}

func (h *frameHeader) parseSegments(r *bitReader) {
	if h.segEnabled = r.flag(); !h.segEnabled {
		return
	}
	for i := range h.seg {
		g := &h.seg[i]
		if r.flag() {
			g.deltaQ = r.signed(9)
			h.segLast = i
		}
		for j := range g.lf {
			if r.flag() {
				g.lf[j] = r.signed(7)
				h.segLast = i
			}
		}
		if r.flag() { // reference frame
			r.bits(3)
			h.segLast, h.segPreskip = i, true
		}
		if g.skip = r.flag(); g.skip {
			h.segLast, h.segPreskip = i, true
		}
		if r.flag() { // global motion
			h.segLast, h.segPreskip = i, true
		}
	}
}

func (h *frameHeader) parseFilters(r *bitReader, s *seqHeader) {
	if !h.allLossles && !h.intrabc {
		h.lfLevel[0] = r.bits(6)
		h.lfLevel[1] = r.bits(6)
		if !s.mono && h.lfLevel[0]|h.lfLevel[1] != 0 {
			h.lfLevel[2] = r.bits(6)
			h.lfLevel[3] = r.bits(6)
		}
		h.sharpness = r.bits(3)
		h.lfDelta = r.flag()
		h.lfIntra = 1
		if h.lfDelta && r.flag() {
			for i := range 10 {
				if r.flag() {
					if v := r.signed(7); i == 0 {
						h.lfIntra = v
					}
				}
			}
		}
		if s.cdef {
			h.cdefDamping = r.bits(2) + 3
			h.cdefBits = r.bits(2)
			for i := range 1 << h.cdefBits {
				h.cdefY[i] = r.bits(6)
				if !s.mono {
					h.cdefUV[i] = r.bits(6)
				}
			}
		}
	}
	if h.allLossles && h.w == h.upW || !s.restoration || h.intrabc {
		return
	}
	any, chroma := false, false
	for p := range 3 {
		if p > 0 && s.mono {
			break
		}
		h.lrType[p] = r.bits(2)
		any = any || h.lrType[p] != 0
		chroma = chroma || p > 0 && h.lrType[p] != 0
	}
	if !any {
		return
	}
	u := 6
	if s.sb128 {
		u = 7 + r.bit()
	} else if r.flag() {
		u = 7 + r.bit()
	}
	h.lrUnit = [3]int{u, u, u}
	if chroma && s.subX&s.subY != 0 && r.flag() {
		h.lrUnit[1]--
		h.lrUnit[2]--
	}
}

func (h *frameHeader) parseGrain(r *bitReader, s *seqHeader) error {
	if !r.flag() {
		return nil
	}
	g := &filmGrain{seed: uint32(r.bits(16))}
	points := func(limit int) ([][2]int, bool) {
		n := r.bits(4)
		if n > limit {
			return nil, false
		}
		p := make([][2]int, n)
		for i := range p {
			p[i] = [2]int{r.bits(8), r.bits(8)}
			if i > 0 && p[i][0] <= p[i-1][0] {
				return nil, false
			}
		}
		return p, true
	}
	var ok bool
	if g.y, ok = points(14); !ok {
		return errInvalid
	}
	g.fromLuma = !s.mono && r.flag()
	if !s.mono && !g.fromLuma && (s.subX&s.subY == 0 || len(g.y) > 0) {
		for i := range g.uv {
			if g.uv[i], ok = points(10); !ok {
				return errInvalid
			}
		}
	}
	if s.subX&s.subY != 0 && (len(g.uv[0]) == 0) != (len(g.uv[1]) == 0) {
		return errInvalid
	}
	g.scaleShift = r.bits(2) + 8
	g.lag = r.bits(2)
	n := 2 * g.lag * (g.lag + 1)
	if len(g.y) > 0 {
		for i := range n {
			g.arY[i] = r.bits(8) - 128
		}
	}
	for p := range g.uv {
		if len(g.uv[p]) > 0 || g.fromLuma {
			for i := range n + b2i(len(g.y) > 0) {
				g.arUV[p][i] = r.bits(8) - 128
			}
		}
	}
	g.arShift = r.bits(2) + 6
	g.grainShift = r.bits(2)
	for p := range g.uv {
		if len(g.uv[p]) > 0 {
			g.mult[p] = r.bits(8) - 128
			g.lumaMult[p] = r.bits(8) - 128
			g.offset[p] = r.bits(9) - 256
		}
	}
	g.overlap = r.flag()
	g.clip = r.flag()
	if len(g.y) > 0 || len(g.uv[0]) > 0 || len(g.uv[1]) > 0 || g.clip && g.fromLuma {
		h.grain = g
	}
	return nil
}
