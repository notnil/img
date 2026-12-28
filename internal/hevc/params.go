package hevc

import (
	"errors"

	"github.com/notnil/img/internal/yuv"
)

var (
	// ErrInvalid reports a stream that breaks the rules of the format.
	ErrInvalid = errors.New("hevc: invalid data")
	// ErrUnsupported reports a feature that this package does not decode.
	ErrUnsupported = errors.New("hevc: unsupported feature")
)

// scalingList holds the quantization matrices by transform size and matrix
// index, with the lists of the larger sizes at eight by eight.
type scalingList struct {
	list [4][6][64]uint8
	dc   [4][6]uint8
}

// matrices are the scaling factors of every transform size and matrix index
// in raster order.
type matrices [4][6][]uint8

// sps is a sequence parameter set.
type sps struct {
	chroma         int // 0 monochrome, 1 4:2:0, 2 4:2:2, 3 4:4:4
	separate       bool
	subX, subY     int
	w, h           int
	crop           [4]int // left, right, top, bottom in luma samples
	depthY, depthC int
	pocBits        int

	minCb, ctb, minTb, maxTb int // log2 sizes
	maxDepthIntra            int
	ctbW, ctbH               int // picture size in coding tree blocks

	lists *matrices // nil for flat scaling
	sao   bool

	pcm                  bool
	pcmDepthY, pcmDepthC int
	pcmMin, pcmMax       int
	pcmNoFilter          bool

	refSets   []int // number of pictures in each short term reference set
	longTerm  bool
	longCount int
	temporal  bool

	strongSmoothing bool

	// Range extensions.
	skipRotation, skipContext, implicitRdpcm, explicitRdpcm bool
	extended, noSmoothing, riceAdaptation, bypassAlign      bool

	fullRange                   bool
	primaries, transfer, matrix int
}

// pps is a picture parameter set.
type pps struct {
	sps *sps

	dependentSlices, outputFlag, signHiding  bool
	extraBits                                int
	initQP                                   int
	transformSkip                            bool
	maxSkip                                  int // log2 size
	cuDelta                                  bool
	deltaDepth                               int
	qpOffset                                 [3]int
	sliceQPOffsets, bypass, tiles, wavefront bool
	colBd, rowBd                             []int // tile boundaries in coding tree blocks
	acrossTiles, acrossSlices                bool
	deblockOverride, noDeblock               bool
	beta, tc                                 int // offsets
	lists                                    *matrices
	headerExtension                          bool

	crossComponent bool
	chromaOffsets  bool
	chromaDepth    int
	chromaOffset   [][3]int
	saoShift       [2]int
	toTile, toRast []int32 // coding tree block address conversions
	tileOf         []int32 // tile of a raster address
}

// arrayType is the chroma format as far as decoding is concerned.
func (s *sps) arrayType() int {
	if s.separate {
		return 0
	}
	return s.chroma
}

func (r *bitReader) profile(subLayers int) {
	r.skip(88) // profile and constraint flags
	r.skip(8)
	if subLayers == 0 {
		return
	}
	n := 0
	for range subLayers {
		if r.bit() {
			n += 88
		}
		if r.bit() {
			n += 8
		}
	}
	r.skip(2 * (8 - subLayers))
	r.skip(n)
}

func parseSPS(b []byte) (*sps, error) {
	r := &bitReader{b: b}
	s := &sps{primaries: 2, transfer: 2, matrix: 2}
	r.bits(4)
	layers := r.bits(3)
	r.bit()
	r.profile(layers)
	r.upTo(15)
	s.chroma = r.upTo(3)
	if s.chroma == 3 {
		s.separate = r.bit()
	}
	if s.chroma == 1 || s.chroma == 2 {
		s.subX = 1
	}
	if s.chroma == 1 {
		s.subY = 1
	}
	s.w, s.h = r.upTo(1<<16), r.upTo(1<<16)
	if r.bit() {
		s.crop = [4]int{r.upTo(s.w) << s.subX, r.upTo(s.w) << s.subX, r.upTo(s.h) << s.subY, r.upTo(s.h) << s.subY}
	}
	if s.crop[0]+s.crop[1] >= s.w || s.crop[2]+s.crop[3] >= s.h {
		return nil, ErrInvalid
	}
	s.depthY, s.depthC = 8+r.upTo(8), 8+r.upTo(8)
	s.pocBits = 4 + r.upTo(12)
	first := layers
	if r.bit() {
		first = 0
	}
	for ; first <= layers; first++ {
		r.ue()
		r.ue()
		r.ue()
	}
	s.minCb = 3 + r.upTo(3)
	s.ctb = s.minCb + r.upTo(3)
	s.minTb = 2 + r.upTo(3)
	s.maxTb = s.minTb + r.upTo(3)
	r.ue()
	s.maxDepthIntra = r.upTo(4)
	if r.over || s.ctb < 4 || s.ctb > 6 || s.minTb >= s.minCb || s.maxTb > min(s.ctb, 5) ||
		(s.w|s.h)&(1<<s.minCb-1) != 0 {
		return nil, ErrInvalid
	}
	s.ctbW, s.ctbH = (s.w+1<<s.ctb-1)>>s.ctb, (s.h+1<<s.ctb-1)>>s.ctb
	if r.bit() {
		l := defaultLists()
		if r.bit() {
			l.parse(r, s.chroma)
		}
		s.lists = l.expand(s.chroma)
	}
	r.bit() // asymmetric motion partitions
	s.sao = r.bit()
	if s.pcm = r.bit(); s.pcm {
		s.pcmDepthY, s.pcmDepthC = 1+r.bits(4), 1+r.bits(4)
		s.pcmMin = 3 + r.upTo(2)
		s.pcmMax = s.pcmMin + r.upTo(2)
		s.pcmNoFilter = r.bit()
		if s.pcmDepthY > s.depthY || s.pcmDepthC > s.depthC || s.pcmMax > min(s.ctb, 5) {
			return nil, ErrInvalid
		}
	}
	n := r.upTo(64)
	for i := range n {
		s.refSets = append(s.refSets, r.refSet(i, n, s.refSets))
		if r.over {
			return nil, ErrInvalid
		}
	}
	if s.longTerm = r.bit(); s.longTerm {
		s.longCount = r.upTo(32)
		r.skip(s.longCount * (s.pocBits + 1))
	}
	s.temporal = r.bit()
	s.strongSmoothing = r.bit()
	if r.bit() {
		s.usability(r, layers)
	}
	if r.bit() {
		ranged, other := r.bit(), r.bits(3)
		r.bits(4)
		if other&1 != 0 { // screen content coding
			return nil, ErrUnsupported
		}
		if ranged {
			s.skipRotation, s.skipContext = r.bit(), r.bit()
			s.implicitRdpcm, s.explicitRdpcm = r.bit(), r.bit()
			s.extended, s.noSmoothing = r.bit(), r.bit()
			r.bit() // high precision weighted prediction
			s.riceAdaptation, s.bypassAlign = r.bit(), r.bit()
		}
	}
	if r.over {
		return nil, ErrInvalid
	}
	return s, nil
}

// refSet skips a short term reference picture set and returns its size.
func (r *bitReader) refSet(i, count int, sets []int) int {
	if i > 0 && r.bit() {
		back := 1
		if i == count {
			back += r.ue()
		}
		if back > i {
			r.over = true
			return 0
		}
		r.bit()
		r.ue()
		n := 0
		for range sets[i-back] + 1 {
			// Used by this picture, or else kept for later ones.
			used := r.bit()
			if used || r.bit() {
				n++
			}
		}
		return n
	}
	n := r.upTo(16) + r.upTo(16)
	for range n {
		r.ue()
		r.bit()
	}
	return n
}

// usability reads the video usability information for its color description.
func (s *sps) usability(r *bitReader, layers int) {
	if r.bit() && r.bits(8) == 255 {
		r.bits(32)
	}
	if r.bit() {
		r.bit()
	}
	if r.bit() {
		r.bits(3)
		s.fullRange = r.bit()
		if r.bit() {
			s.primaries, s.transfer, s.matrix = r.bits(8), r.bits(8), r.bits(8)
		}
	}
	if r.bit() {
		r.ue()
		r.ue()
	}
	r.bits(3)
	if r.bit() { // default display window
		for range 4 {
			r.ue()
		}
	}
	if r.bit() {
		r.skip(64)
		if r.bit() {
			r.ue()
		}
		if r.bit() {
			r.hrd(layers)
		}
	}
	if r.bit() {
		r.bits(3)
		for range 5 {
			r.ue()
		}
	}
}

// hrd skips the parameters of the hypothetical reference decoder.
func (r *bitReader) hrd(layers int) {
	nal, vcl, sub := r.bit(), r.bit(), false
	if nal || vcl {
		if sub = r.bit(); sub {
			r.skip(19)
		}
		r.skip(8)
		if sub {
			r.skip(4)
		}
		r.skip(15)
	}
	for range layers + 1 {
		fixed, low, n := r.bit(), false, 1
		if !fixed {
			fixed = r.bit()
		}
		if fixed {
			r.ue()
		} else {
			low = r.bit()
		}
		if !low {
			n += r.upTo(31)
		}
		for _, on := range [2]bool{nal, vcl} {
			if !on {
				continue
			}
			for range n {
				r.ue()
				r.ue()
				if sub {
					r.ue()
					r.ue()
				}
				r.bit()
			}
		}
	}
}

// parsePPS returns the set, its number and that of its sequence.
func parsePPS(b []byte, seqs *[16]*sps) (*pps, int, error) {
	r := &bitReader{b: b}
	p := &pps{}
	id := r.upTo(63)
	p.sps = seqs[r.upTo(15)]
	s := p.sps
	if s == nil || r.over {
		return nil, 0, ErrInvalid
	}
	p.dependentSlices, p.outputFlag = r.bit(), r.bit()
	p.extraBits = r.bits(3)
	p.signHiding = r.bit()
	r.bit()
	r.ue()
	r.ue()
	p.initQP = 26 + r.within(-(26+6*(s.depthY-8)), 25)
	r.bit() // constrained intra prediction, which changes nothing without inter
	p.transformSkip = r.bit()
	p.maxSkip = 2
	if p.cuDelta = r.bit(); p.cuDelta {
		p.deltaDepth = r.upTo(s.ctb - s.minCb)
	}
	p.qpOffset[1], p.qpOffset[2] = r.within(-12, 12), r.within(-12, 12)
	p.sliceQPOffsets = r.bit()
	r.bits(2)
	p.bypass, p.tiles, p.wavefront = r.bit(), r.bit(), r.bit()
	p.colBd, p.rowBd = []int{0, s.ctbW}, []int{0, s.ctbH}
	p.acrossTiles = true
	if p.tiles {
		cols, rows := 1+r.upTo(min(s.ctbW, 64)-1), 1+r.upTo(min(s.ctbH, 64)-1)
		uniform := r.bit()
		p.colBd, p.rowBd = r.bounds(cols, s.ctbW, uniform), r.bounds(rows, s.ctbH, uniform)
		p.acrossTiles = r.bit()
		if r.over {
			return nil, 0, ErrInvalid
		}
	}
	p.acrossSlices = r.bit()
	if r.bit() {
		p.deblockOverride, p.noDeblock = r.bit(), r.bit()
		if !p.noDeblock {
			p.beta, p.tc = 2*r.within(-6, 6), 2*r.within(-6, 6)
		}
	}
	p.lists = s.lists
	if r.bit() {
		l := defaultLists()
		l.parse(r, s.chroma)
		if s.lists != nil {
			p.lists = l.expand(s.chroma)
		}
	}
	r.bit()
	r.ue()
	p.headerExtension = r.bit()
	if r.bit() {
		ranged, other := r.bit(), r.bits(3)
		r.bits(4)
		if other&1 != 0 {
			return nil, 0, ErrUnsupported
		}
		if ranged {
			if p.transformSkip {
				p.maxSkip = 2 + r.upTo(3)
			}
			p.crossComponent = r.bit() && s.arrayType() == 3
			if p.chromaOffsets = r.bit(); p.chromaOffsets {
				p.chromaDepth = r.upTo(s.ctb - s.minCb)
				for range 1 + r.upTo(5) {
					p.chromaOffset = append(p.chromaOffset, [3]int{0, r.within(-12, 12), r.within(-12, 12)})
				}
			}
			p.saoShift = [2]int{r.upTo(max(s.depthY-10, 0)), r.upTo(max(s.depthC-10, 0))}
		}
	}
	if r.over {
		return nil, 0, ErrInvalid
	}
	p.scan()
	return p, id, nil
}

// bounds reads the widths or heights of n tiles that cover size blocks.
func (r *bitReader) bounds(n, size int, uniform bool) []int {
	b := make([]int, n+1)
	for i := 1; i < n; i++ {
		if uniform {
			b[i] = i * size / n
		} else if b[i] = b[i-1] + 1 + r.upTo(size); b[i] >= size {
			r.over = true
			b[i] = size
		}
	}
	b[n] = size
	return b
}

// scan works out the order that tiles put the coding tree blocks in.
func (p *pps) scan() {
	s := p.sps
	n := s.ctbW * s.ctbH
	p.toTile, p.toRast, p.tileOf = make([]int32, n), make([]int32, n), make([]int32, n)
	ts, tile := 0, 0
	for j := range len(p.rowBd) - 1 {
		for i := range len(p.colBd) - 1 {
			for y := p.rowBd[j]; y < p.rowBd[j+1]; y++ {
				for x := p.colBd[i]; x < p.colBd[i+1]; x++ {
					rs := y*s.ctbW + x
					p.toTile[rs], p.toRast[ts], p.tileOf[rs] = int32(ts), int32(rs), int32(tile)
					ts++
				}
			}
			tile++
		}
	}
}

func defaultLists() *scalingList {
	l := &scalingList{}
	for size := range l.list {
		for m := range l.list[size] {
			l.dc[size][m] = 16
			for i := range l.list[size][m] {
				l.list[size][m][i] = 16
			}
			if size > 0 {
				l.list[size][m] = defaultMatrix[m/3]
			}
		}
	}
	return l
}

func (l *scalingList) parse(r *bitReader, chroma int) {
	base := *defaultLists()
	for size := range l.list {
		step := 1
		if size == 3 {
			step = 3
		}
		for m := 0; m < 6; m += step {
			if !r.bit() {
				if d := r.ue() * step; d > m || d < 0 {
					r.over = true
				} else if d == 0 {
					l.list[size][m], l.dc[size][m] = base.list[size][m], 16
				} else {
					l.list[size][m], l.dc[size][m] = l.list[size][m-d], l.dc[size][m-d]
				}
				continue
			}
			next := 8
			if size > 1 {
				next += r.within(-7, 247)
				l.dc[size][m] = uint8(next)
			}
			lg := 3
			if size == 0 {
				lg = 2
			}
			for _, pos := range scans[scanDiag][lg] {
				next += r.within(-128, 127)
				l.list[size][m][int(pos>>4)<<lg+int(pos&15)] = uint8(next)
			}
			if r.over {
				return
			}
		}
	}
	if chroma == 3 {
		for _, m := range [4]int{1, 2, 4, 5} {
			l.list[3][m], l.dc[3][m] = l.list[2][m], l.dc[2][m]
		}
	}
}

func (l *scalingList) expand(chroma int) *matrices {
	out := &matrices{}
	for size := range out {
		lg := size + 2
		for m := range out[size] {
			f := make([]uint8, 1<<(2*lg))
			if size == 0 {
				copy(f, l.list[0][m][:])
			} else {
				for i := range f {
					y, x := i>>lg, i&(1<<lg-1)
					f[i] = l.list[size][m][y>>(lg-3)<<3+x>>(lg-3)]
				}
				if size > 1 {
					f[0] = l.dc[size][m]
				}
			}
			out[size][m] = f
		}
	}
	return out
}

// shape returns an empty frame of the kind that pictures of s decode to.
func (s *sps) shape() *yuv.Frame {
	f := &yuv.Frame{
		W: s.w - s.crop[0] - s.crop[1], H: s.h - s.crop[2] - s.crop[3],
		BitDepth: max(s.depthY, s.depthC), SubX: s.subX, SubY: s.subY, Mono: s.arrayType() == 0,
		FullRange: s.fullRange, Primaries: s.primaries, Transfer: s.transfer, Matrix: s.matrix,
	}
	if f.Mono {
		f.BitDepth, f.SubX, f.SubY = s.depthY, 0, 0
	}
	return f
}
