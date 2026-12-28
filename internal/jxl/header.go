package jxl

// Info describes an image: what the headers of the codestream say.
type Info struct {
	Width, Height int
	Orientation   int
	Depth         Depth
	Extra         []Extra
	// XYB tells that colors are stored in the lossy, perceptual color space.
	XYB       bool
	Color     Color
	Intensity float32

	animated    bool
	ticks       [2]uint32
	loops       uint32
	timecodes   bool
	preview     [2]int
	opsin       opsin
	upWeights   [3][]float32
	narrowInts  bool
	minNits     float32
	relativeMax bool
	linearBelow float32
}

// Depth is a sample format. ExpBits is zero for integers.
type Depth struct{ Bits, ExpBits int }

// The kinds of extra channels.
const (
	ExtraAlpha = iota
	ExtraDepth
	ExtraSpot
	ExtraSelection
	ExtraBlack
	ExtraCFA
	ExtraThermal
)

// Extra describes a channel other than color.
type Extra struct {
	Kind          int
	Depth         Depth
	shift         uint
	Premultiplied bool
	Spot          [4]float32
}

// The color spaces, transfer functions and so on of Color. The values are
// those of CICP.
const (
	SpaceRGB  = 0
	SpaceGray = 1

	WhiteD65    = 1
	WhiteCustom = 2
	WhiteE      = 10
	WhiteDCI    = 11

	PrimariesSRGB   = 1
	PrimariesCustom = 2
	Primaries2100   = 9
	PrimariesP3     = 11

	Transfer709    = 1
	TransferLinear = 8
	TransferSRGB   = 13
	TransferPQ     = 16
	TransferDCI    = 17
	TransferHLG    = 18
	TransferGamma  = -1
)

// Color describes the color space of the samples.
type Color struct {
	Space       int
	White       int
	WhitePoint  [2]float32
	Primaries   int
	PrimaryList [3][2]float32
	Transfer    int
	Gamma       float32
	Intent      int
	HasICC      bool
	ICC         []byte
}

func (i *Info) gray() bool { return i.Color.Space == SpaceGray }

func (i *Info) colors() int {
	if i.gray() {
		return 1
	}
	return 3
}

// Alpha is the index of the first alpha channel, or -1.
func (i *Info) Alpha() int {
	for k := range i.Extra {
		if i.Extra[k].Kind == ExtraAlpha {
			return k
		}
	}
	return -1
}

// opsin holds what turns XYB into linear light.
type opsin struct {
	matrix [9]float32
	bias   [3]float32
	quant  [4]float32
}

var defaultOpsin = opsin{
	matrix: [9]float32{
		11.031566901960783, -9.866943921568629, -0.16462299647058826,
		-3.254147380392157, 4.418770392156863, -0.16462299647058826,
		-3.6588512862745097, 2.7129230470588235, 1.9459282392156863,
	},
	bias: [3]float32{-0.0037930732552754493, -0.0037930732552754493, -0.0037930732552754493},
	quant: [4]float32{
		1.0 - 0.05465007330715401, 1.0 - 0.07005449891748593, 1.0 - 0.049935103337343655, 0.145,
	},
}

func ratioWidth(h int, ratio uint32) int {
	switch ratio {
	case 1:
		return h
	case 2:
		return h * 12 / 10
	case 3:
		return h * 4 / 3
	case 4:
		return h * 3 / 2
	case 5:
		return h * 16 / 9
	case 6:
		return h * 5 / 4
	}
	return h * 2
}

func readSize(r *bitReader) (w, h int) {
	small := r.flag()
	dim := func() int {
		if small {
			return int(r.bits(5)+1) * 8
		}
		return int(r.u32(wide(9), wide(13), wide(18), wide(30))) + 1
	}
	h = dim()
	if ratio := r.bits(3); ratio != 0 {
		return ratioWidth(h, ratio), h
	}
	return dim(), h
}

func readPreviewSize(r *bitReader) (w, h int) {
	eighths := r.flag()
	dim := func() int {
		if eighths {
			return int(r.u32(val(16), val(32), from(5, 1), from(9, 33))) * 8
		}
		return int(r.u32(wide(6), from(8, 64), from(10, 320), from(12, 1344))) + 1
	}
	h = dim()
	if ratio := r.bits(3); ratio != 0 {
		return ratioWidth(h, ratio), h
	}
	return dim(), h
}

func (d *Depth) read(r *bitReader) {
	if !r.flag() {
		*d = Depth{Bits: int(r.u32(val(8), val(10), val(12), from(6, 1)))}
		if d.Bits > 31 {
			fail("bad bit depth")
		}
		return
	}
	d.Bits = int(r.u32(val(32), val(16), val(24), from(6, 1)))
	d.ExpBits = int(r.bits(4)) + 1
	if m := d.Bits - d.ExpBits - 1; d.ExpBits < 2 || d.ExpBits > 8 || m < 2 || m > 23 {
		fail("bad bit depth")
	}
}

func skipName(r *bitReader) {
	r.skip(8 * int(r.u32(val(0), wide(4), from(5, 16), from(10, 48))))
}

func skipExtensions(r *bitReader) {
	set := r.u64()
	total := 0
	for i := range 64 {
		if set>>i&1 != 0 {
			n := r.u64()
			if n > uint64(len(r.data))*8 {
				fail("truncated data")
			}
			total += int(n)
		}
	}
	if total > 0 {
		r.skip(total)
	}
}

func (e *Extra) read(r *bitReader) {
	*e = Extra{Depth: Depth{Bits: 8}}
	if r.flag() {
		return
	}
	e.Kind = int(r.enum())
	if e.Kind > 16 || e.Kind > ExtraThermal && e.Kind < 15 {
		fail("bad extra channel")
	}
	e.Depth.read(r)
	e.shift = uint(r.u32(val(0), val(3), val(4), from(3, 1)))
	if e.shift > 3 {
		fail("bad extra channel")
	}
	skipName(r)
	switch e.Kind {
	case ExtraAlpha:
		e.Premultiplied = r.flag()
	case ExtraSpot:
		r.halves(e.Spot[:])
	case ExtraCFA:
		r.u32(val(1), wide(2), from(4, 3), from(8, 19))
	}
}

func readPoint(r *bitReader) (p [2]float32) {
	for i := range p {
		p[i] = float32(float64(signed(r.u32(wide(19), from(19, 1<<19), from(20, 1<<20), from(21, 1<<21)))) / 1e6)
	}
	return p
}

func (c *Color) read(r *bitReader) {
	*c = Color{White: WhiteD65, Primaries: PrimariesSRGB, Transfer: TransferSRGB, Intent: 1}
	if r.flag() {
		return
	}
	c.HasICC = r.flag()
	c.Space = int(r.enum())
	const xyb, unknown = 2, 3
	if c.Space > unknown || c.Space >= xyb && !c.HasICC {
		fail("bad color space")
	}
	if c.HasICC {
		// Files with an ICC profile in another space are decoded as they are.
		if c.Space >= xyb {
			c.Space = SpaceRGB
		}
		return
	}
	c.White = int(r.enum())
	switch c.White {
	case WhiteCustom:
		c.WhitePoint = readPoint(r)
	case WhiteD65, WhiteE, WhiteDCI:
	default:
		fail("bad white point")
	}
	if c.Space != SpaceGray {
		c.Primaries = int(r.enum())
		switch c.Primaries {
		case PrimariesCustom:
			for i := range c.PrimaryList {
				c.PrimaryList[i] = readPoint(r)
			}
		case PrimariesSRGB, Primaries2100, PrimariesP3:
		default:
			fail("bad primaries")
		}
	}
	if r.flag() {
		g := r.bits(24)
		if g > 1e7 || uint64(g)*8192 < 1e7 {
			fail("bad gamma")
		}
		c.Transfer, c.Gamma = TransferGamma, float32(float64(g)/1e7)
	} else {
		c.Transfer = int(r.enum())
		switch c.Transfer {
		case Transfer709, TransferLinear, TransferSRGB, TransferPQ, TransferDCI, TransferHLG:
		default:
			fail("bad transfer function")
		}
	}
	if c.Intent = int(r.enum()); c.Intent > 3 {
		fail("bad rendering intent")
	}
}

// Limits of level 10 on the size of an image.
const (
	maxSide   = 1 << 30
	maxPixels = 1 << 40
)

// readInfo reads everything before the first frame.
func readInfo(r *bitReader) *Info {
	if r.bits(16) != 0x0aff {
		fail("not a JPEG XL codestream")
	}
	m := &Info{
		Orientation: 1, Depth: Depth{Bits: 8}, XYB: true, Intensity: 255, narrowInts: true,
		Color: Color{White: WhiteD65, Primaries: PrimariesSRGB, Transfer: TransferSRGB, Intent: 1},
	}
	m.Width, m.Height = readSize(r)
	if !r.flag() {
		m.read(r)
	}
	m.opsin = defaultOpsin
	m.upWeights = [3][]float32{upsample2[:], upsample4[:], upsample8[:]}
	if !r.flag() {
		if m.XYB && !r.flag() {
			r.halves(m.opsin.matrix[:])
			r.halves(m.opsin.bias[:])
			r.halves(m.opsin.quant[:])
		}
		mask := r.bits(3)
		for i, w := range m.upWeights {
			if mask>>i&1 != 0 {
				m.upWeights[i] = make([]float32, len(w))
				r.halves(m.upWeights[i])
			}
		}
	}
	r.check()
	if m.Width == 0 || m.Width > maxSide || m.Height > maxSide || int64(m.Width)*int64(m.Height) > maxPixels {
		fail("bad image size")
	}
	return m
}

func (m *Info) read(r *bitReader) {
	more := r.flag()
	if more {
		m.Orientation = int(r.bits(3)) + 1
		if r.flag() {
			readSize(r)
		}
		if r.flag() {
			m.preview[0], m.preview[1] = readPreviewSize(r)
		}
		if m.animated = r.flag(); m.animated {
			m.ticks[0] = r.u32(val(100), val(1000), from(10, 1), from(30, 1))
			m.ticks[1] = r.u32(val(1), val(1001), from(8, 1), from(10, 1))
			m.loops = r.u32(val(0), wide(3), wide(16), wide(32))
			m.timecodes = r.flag()
		}
	}
	m.Depth.read(r)
	m.narrowInts = r.flag()
	n := int(r.u32(val(0), val(1), from(4, 2), from(12, 1)))
	if n > 256 || n > r.left() {
		fail("too many extra channels")
	}
	m.Extra = make([]Extra, n)
	for i := range m.Extra {
		m.Extra[i].read(r)
	}
	m.XYB = r.flag()
	m.Color.read(r)
	if more && !r.flag() {
		m.Intensity = r.half()
		m.minNits = r.half()
		m.relativeMax = r.flag()
		m.linearBelow = r.half()
		if m.Intensity <= 0 || m.minNits < 0 || m.minNits > m.Intensity ||
			m.linearBelow < 0 || m.relativeMax && m.linearBelow > 1 {
			fail("bad tone mapping")
		}
	}
	skipExtensions(r)
}

const (
	frameRegular = iota
	frameDC
	frameReference
	frameSkipProgressive
)

const (
	flagNoise     = 1
	flagPatches   = 2
	flagSplines   = 16
	flagUseDC     = 32
	flagNoSmooth  = 128
	maxGroupTasks = 1 << 24
)

const (
	blendReplace = iota
	blendAdd
	blendOver
	blendWeightedAdd
	blendMultiply
)

type blending struct {
	mode, alpha, source int
	clamp               bool
}

func (b *blending) read(r *bitReader, extra int, full bool) {
	b.mode = int(r.u32(val(0), val(1), val(2), from(2, 3)))
	if b.mode > blendMultiply {
		fail("bad blend mode")
	}
	usesAlpha := b.mode == blendOver || b.mode == blendWeightedAdd
	if extra > 0 && usesAlpha {
		if b.alpha = int(r.u32(val(0), val(1), val(2), from(3, 3))); b.alpha >= extra {
			fail("bad blend mode")
		}
	}
	if extra > 0 && usesAlpha || b.mode == blendMultiply {
		b.clamp = r.flag()
	}
	if !full || b.mode != blendReplace {
		b.source = int(r.bits(2))
	}
}

type frameHeader struct {
	kind       int
	modular    bool
	flags      uint64
	ycbcr      bool
	sub        [3]uint32 // chroma subsampling codes of Cb, Y and Cr
	up         int
	extraUp    []int
	groupShift uint
	xScale     uint32
	bScale     uint32

	passes     int
	passShift  []uint
	downsample [][2]int // factor and last pass

	dcLevel       uint
	x0, y0        int
	w, h          int // on the canvas
	full          bool
	blend         blending
	extraBlend    []blending
	duration      uint32
	last          bool
	saveAs        int
	saveBefore    bool
	referenceable bool

	gab        bool
	gabWeights [3][2]float32
	epf        int
	epfSharp   [8]float32
	epfScale   [3]float32
	epfQuant   float32
	epfSigma0  float32
	epfSigma2  float32
	epfBorder  float32
	epfModular float32

	hs, vs           [3]uint // log2 of how much smaller each channel is
	hsMax, vsMax     uint
	cw, ch           int // coded size
	bw, bh           int // size in blocks
	groupDim         int
	gx, gy, dcx, dcy int
}

func readFrameHeader(r *bitReader, m *Info, imgW, imgH int) *frameHeader {
	r.align()
	f := &frameHeader{
		up: 1, groupShift: 1, xScale: 3, bScale: 2, passes: 1,
		w: imgW, h: imgH, full: true, last: true,
		extraUp: make([]int, len(m.Extra)), extraBlend: make([]blending, len(m.Extra)),
		gab: true, epf: 2, epfScale: [3]float32{40, 5, 3.5}, epfQuant: 0.46,
		epfSigma0: 0.9, epfSigma2: 6.5, epfBorder: 2.0 / 3, epfModular: 1,
	}
	for i := range f.gabWeights {
		f.gabWeights[i] = [2]float32{0.115169525, 0.061248592}
	}
	for i := range f.epfSharp {
		f.epfSharp[i] = float32(i) / 7
	}
	for i := range f.extraUp {
		f.extraUp[i] = 1
	}
	if !r.flag() {
		f.read(r, m, imgW, imgH)
	}
	r.check()
	for i, e := range m.Extra {
		f.extraUp[i] <<= e.shift
		if f.extraUp[i] < f.up || f.extraUp[i] > 8 {
			fail("bad upsampling")
		}
	}
	f.layout()
	return f
}

func (f *frameHeader) read(r *bitReader, m *Info, imgW, imgH int) {
	f.kind = int(r.bits(2))
	f.modular = r.flag()
	f.flags = r.u64()
	if !m.XYB {
		f.ycbcr = r.flag()
	}
	useDC := f.flags&flagUseDC != 0
	if f.ycbcr && !useDC {
		for i := range f.sub {
			f.sub[i] = r.bits(2)
		}
	}
	if !useDC {
		f.up = 1 << r.bits(2)
		for i := range f.extraUp {
			f.extraUp[i] = 1 << r.bits(2)
		}
	}
	if f.modular {
		f.groupShift = uint(r.bits(2))
	}
	f.xScale = 2
	if !f.modular && m.XYB {
		f.xScale, f.bScale = r.bits(3), r.bits(3)
	}
	if f.kind != frameReference {
		f.passes = int(r.u32(val(1), val(2), val(3), from(3, 4)))
		if f.passes > 1 {
			n := int(r.u32(val(0), val(1), val(2), from(1, 3)))
			for range f.passes - 1 {
				f.passShift = append(f.passShift, uint(r.bits(2)))
			}
			f.downsample = make([][2]int, n)
			for i := range f.downsample {
				f.downsample[i][0] = 1 << r.bits(2)
			}
			for i := range f.downsample {
				last := int(r.u32(val(0), val(1), val(2), wide(3)))
				if last >= f.passes {
					fail("bad passes")
				}
				f.downsample[i][1] = last
			}
		}
	}
	if f.kind == frameDC {
		f.dcLevel = uint(r.bits(2)) + 1
	} else if r.flag() {
		dim := func() uint32 { return r.u32(wide(8), from(11, 256), from(14, 2304), from(30, 18688)) }
		if f.kind != frameReference {
			f.x0, f.y0 = int(signed(dim())), int(signed(dim()))
		}
		f.w, f.h = int(dim()), int(dim())
		if f.w == 0 || f.h == 0 || int64(f.w)*int64(f.h) > maxPixels {
			fail("bad frame size")
		}
		f.full = f.x0 <= 0 && f.y0 <= 0 && f.w+f.x0 >= imgW && f.h+f.y0 >= imgH
	}
	f.last = false
	normal := f.kind == frameRegular || f.kind == frameSkipProgressive
	if normal {
		f.blend.read(r, len(m.Extra), f.full)
		for i := range f.extraBlend {
			f.extraBlend[i].read(r, len(m.Extra), f.full)
		}
		if m.animated {
			f.duration = r.u32(val(0), val(1), wide(8), wide(32))
			if m.timecodes {
				r.bits(32)
			}
		}
		f.last = r.flag()
	}
	if f.kind != frameDC && !f.last {
		f.saveAs = int(r.bits(2))
	}
	f.referenceable = !f.last && f.kind != frameDC && (f.duration == 0 || f.saveAs != 0)
	f.saveBefore = f.kind == frameDC
	if f.kind == frameReference || f.referenceable && f.blend.mode == blendReplace && f.full && normal {
		f.saveBefore = r.flag()
	}
	skipName(r)
	if !r.flag() {
		f.readFilters(r)
	}
	skipExtensions(r)
}

func (f *frameHeader) readFilters(r *bitReader) {
	if f.gab = r.flag(); f.gab && r.flag() {
		for i := range f.gabWeights {
			r.halves(f.gabWeights[i][:])
			if s := 1 + 4*(f.gabWeights[i][0]+f.gabWeights[i][1]); s < 1e-8 && s > -1e-8 {
				fail("bad filter")
			}
		}
	}
	if f.epf = int(r.bits(2)); f.epf > 0 {
		if !f.modular && r.flag() {
			r.halves(f.epfSharp[:])
		}
		if r.flag() {
			r.halves(f.epfScale[:])
			r.half()
			r.half()
		}
		if r.flag() {
			if !f.modular {
				f.epfQuant = r.half()
			}
			f.epfSigma0, f.epfSigma2, f.epfBorder = r.half(), r.half(), r.half()
		}
		if f.modular {
			if f.epfModular = r.half(); f.epfModular < 1e-8 {
				fail("bad filter")
			}
		}
	}
	skipExtensions(r)
}

func (f *frameHeader) layout() {
	var h, v [3]uint
	for i, s := range f.sub {
		h[i], v[i] = [4]uint{0, 1, 1, 0}[s], [4]uint{0, 1, 0, 1}[s]
		f.hsMax, f.vsMax = max(f.hsMax, h[i]), max(f.vsMax, v[i])
	}
	for i := range h {
		f.hs[i], f.vs[i] = f.hsMax-h[i], f.vsMax-v[i]
	}
	w, hh := f.canvasSize()
	f.cw, f.ch = ceilDiv(w, f.up), ceilDiv(hh, f.up)
	f.bw = shiftUp(f.cw, 3+f.hsMax) << f.hsMax
	f.bh = shiftUp(f.ch, 3+f.vsMax) << f.vsMax
	f.groupDim = 128 << f.groupShift
	f.gx, f.gy = ceilDiv(f.cw, f.groupDim), ceilDiv(f.ch, f.groupDim)
	f.dcx, f.dcy = ceilDiv(f.bw, f.groupDim), ceilDiv(f.bh, f.groupDim)
	if f.gx*f.gy > maxGroupTasks {
		fail("too many groups")
	}
}

// canvasSize is the size after upsampling.
func (f *frameHeader) canvasSize() (w, h int) {
	return shiftUp(f.w, 3*f.dcLevel), shiftUp(f.h, 3*f.dcLevel)
}

func (f *frameHeader) groups() int   { return f.gx * f.gy }
func (f *frameHeader) dcGroups() int { return f.dcx * f.dcy }

func (f *frameHeader) sections() int {
	if f.groups() == 1 && f.passes == 1 {
		return 1
	}
	return 2 + f.dcGroups() + f.groups()*f.passes
}

// shifts is the range of channel shifts that a pass holds.
func (f *frameHeader) shifts(pass int) (lo, hi int) {
	lo, hi = 3, 2
	for i := range pass + 1 {
		for _, d := range f.downsample {
			if d[1] == i {
				lo = int(log2ceil(d[0]))
			}
		}
		if i+1 == f.passes {
			lo = 0
		}
		if i != pass {
			hi = max(lo-1, 0)
		}
	}
	return lo, hi
}

// visible tells whether the frame is shown.
func (f *frameHeader) visible() bool {
	return (f.last || f.duration > 0) && (f.kind == frameRegular || f.kind == frameSkipProgressive)
}

// readSections reads the table of contents and cuts the frame up. A nil
// entry is missing when partial is set and the data ends early.
func readSections(r *bitReader, n int) []*bitReader {
	permuted := r.flag()
	if n > r.left()+16 {
		fail("truncated frame")
	}
	var order []uint32
	if permuted {
		c := readCode(r, 8, true)
		s := newSymbols(c, r, 0)
		order = readPermutation(r, s, n, 0)
		s.finish(r)
	}
	r.align()
	sizes := make([]int, n)
	for i := range sizes {
		sizes[i] = int(r.u32(wide(10), from(14, 1024), from(22, 17408), from(30, 4211712)))
	}
	r.align()
	out := make([]*bitReader, n)
	for i, size := range sizes {
		out[i] = r.section(size)
	}
	if order != nil {
		sorted := make([]*bitReader, n)
		for i, k := range order {
			sorted[i] = out[k]
		}
		out = sorted
	}
	return out
}
