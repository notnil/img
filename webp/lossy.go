package webp

import (
	"encoding/binary"
	"image"
	"io"
	"math/bits"

	"github.com/notnil/img/internal/par"
)

// boolReader is the arithmetic decoder of section 7. The bits being compared
// are at the top of value, of which count bits have been read from src.
type boolReader struct {
	src   []byte
	p     int
	value uint64
	rng   uint32 // less one
	count int
}

func (b *boolReader) init(src []byte) {
	*b = boolReader{src: src, rng: 254}
}

// fill leaves at least 57 bits in value. Past the end of the input the decoder
// sees zeros.
func (b *boolReader) fill() {
	if b.p+8 <= len(b.src) {
		b.value |= binary.BigEndian.Uint64(b.src[b.p:]) >> b.count // count can be 64
		n := (64 - b.count) >> 3
		b.p += n
		b.count += 8 * n
		return
	}
	for b.count <= 56 {
		if b.p < len(b.src) {
			b.value |= uint64(b.src[b.p]) << (56 - b.count)
		}
		b.p++
		b.count += 8
	}
}

// over reports whether more was consumed than there is.
func (b *boolReader) over() bool { return 8*b.p-b.count > 8*len(b.src)+16 }

// After each bit the range is doubled until it is at least 128. These tables
// have the number of times and the result, for ranges less one.
var shifts, ranges = func() (n, r [256]uint8) {
	for i := range n[:255] {
		n[i] = uint8(bits.LeadingZeros8(uint8(i + 1)))
		r[i] = uint8((i+1)<<n[i] - 1)
	}
	return
}()

// step decodes one bit. It is kept small enough to be inlined.
func step(value uint64, rng uint32, count int, prob uint8) (uint64, uint32, int, bool) {
	split := rng * uint32(prob) >> 8
	bit := value>>56 > uint64(split)
	if bit {
		value += uint64(^split) << 56
		split = rng - split - 1
	}
	value, split, count = normalize(value, split, count)
	return value, split, count, bit
}

func normalize(value uint64, rng uint32, count int) (uint64, uint32, int) {
	s := shifts[uint8(rng)]
	return value << (s & 63), uint32(ranges[uint8(rng)]), count - int(s)
}

func (b *boolReader) bit(prob uint8) (v bool) {
	if b.count < 8 {
		b.fill()
	}
	b.value, b.rng, b.count, v = step(b.value, b.rng, b.count, prob)
	return v
}

func (b *boolReader) uint(n int) int {
	v := 0
	for range n {
		v <<= 1
		if b.bit(128) {
			v |= 1
		}
	}
	return v
}

func (b *boolReader) flag() bool { return b.bit(128) }

// signed reads an optional value of n bits and a sign.
func (b *boolReader) signed(n int) int {
	if !b.flag() {
		return 0
	}
	v := b.uint(n)
	if b.flag() {
		return -v
	}
	return v
}

const (
	predDC = iota
	predTM
	predVE
	predHE
	predRD
	predVR
	predLD
	predVL
	predHD
	predHU
	predB // the macroblock has a mode for every 4x4 block
)

// A macroblock's 24 blocks of coefficients are kept in strips of four blocks,
// the four luma rows and then two rows holding U and V side by side. Within a
// strip a row of coefficients of all four blocks is contiguous.
const (
	stripLen = 64
	mbCoeffs = 6 * stripLen
)

// scan maps the coding order of coefficients to their place in a strip.
var scan = [16]uint8{0, 1, 16, 32, 17, 2, 3, 18, 33, 48, 49, 34, 19, 35, 50, 51}

type macroblock struct {
	y, uv   uint8
	segment uint8
	skip    bool
	modes   [16]uint8
	nz      uint32 // which of the 24 blocks have coefficients
	filter  filterParam
}

type filterParam struct {
	limit, ilimit, hev uint8 // limit is 0 when the filter is off
	inner              bool
}

type quant struct{ y1, y2, uv [2]int32 }

type vp8Row struct {
	mbs    []macroblock
	coeffs []int16
}

type vp8Decoder struct {
	w, h, mbw, mbh int
	first          boolReader
	parts          [8]boolReader
	nParts         int

	useSegments, updateMap, relative bool
	segQuant, segFilter              [4]int
	segProb                          [3]uint8

	simple     bool
	level      int
	sharpness  int
	useDelta   bool
	refDelta   [4]int
	modeDelta  [4]int
	filters    [4][2]filterParam
	quants     [4]quant
	probs      tokenProbs
	places     [4]placeProbs // the same by the position of the coefficient
	useSkip    bool
	skipProb   uint8
	topModes   []uint8 // 4 per macroblock
	leftModes  [4]uint8
	topNZ      [][9]uint8 // luma, U, V, and the second luma level
	leftNZ     [9]uint8
	img        *image.YCbCr
	corner     uint8
	yTop, cTop []uint8 // unfiltered bottom rows of the macroblocks above
}

func lossyHeader(b []byte) (w, h int, err error) {
	if len(b) < 10 {
		return 0, 0, io.ErrUnexpectedEOF
	}
	if b[0]&1 != 0 {
		return 0, 0, FormatError("not a key frame")
	}
	if b[3] != 0x9D || b[4] != 0x01 || b[5] != 0x2A {
		return 0, 0, FormatError("bad lossy signature")
	}
	w, h = int(b[6])|int(b[7]&0x3F)<<8, int(b[8])|int(b[9]&0x3F)<<8
	if w == 0 || h == 0 {
		return 0, 0, FormatError("empty image")
	}
	return w, h, nil
}

func decodeLossy(b []byte) (*image.YCbCr, error) {
	w, h, err := lossyHeader(b)
	if err != nil {
		return nil, err
	}
	d := &vp8Decoder{w: w, h: h, mbw: (w + 15) / 16, mbh: (h + 15) / 16}
	// Every macroblock costs a few bits even when it is skipped.
	if d.mbw*d.mbh > 1<<16 && len(b) < d.mbw*d.mbh/64 {
		return nil, FormatError("image too large for the file")
	}
	n := int(b[0])>>5 | int(b[1])<<3 | int(b[2])<<11
	b = b[10:]
	if n > len(b) {
		return nil, io.ErrUnexpectedEOF
	}
	d.first.init(b[:n])
	if err := d.headers(b[n:]); err != nil {
		return nil, err
	}
	stride := 16 * d.mbw
	ys, cs := stride*16*d.mbh, stride/2*8*d.mbh
	buf := make([]byte, ys+2*cs)
	d.img = &image.YCbCr{
		Y: buf[:ys:ys], Cb: buf[ys : ys+cs : ys+cs], Cr: buf[ys+cs:],
		YStride: stride, CStride: stride / 2,
		SubsampleRatio: image.YCbCrSubsampleRatio420,
		Rect:           image.Rect(0, 0, w, h),
	}
	d.topModes = make([]uint8, 4*d.mbw)
	d.topNZ = make([][9]uint8, d.mbw)
	d.yTop, d.cTop = make([]uint8, stride+4), make([]uint8, stride)
	d.run()
	over := d.first.over()
	for i := range d.nParts {
		over = over || d.parts[i].over()
	}
	if over {
		return nil, io.ErrUnexpectedEOF
	}
	// WebP stores luma in 16 to 235 and chroma in 16 to 240, but image.YCbCr
	// uses the full range of a byte.
	workers := 0
	if w*h < 1<<17 {
		workers = 1
	}
	par.Rows(d.mbh, 4, workers, func(lo, hi int) {
		expandLuma(d.img.Y[lo*16*stride : hi*16*stride])
		expandChroma(d.img.Cb[lo*4*stride : hi*4*stride])
		expandChroma(d.img.Cr[lo*4*stride : hi*4*stride])
	})
	return d.img, nil
}

func expandLumaScalar(p []uint8) {
	for i, v := range p {
		t := uint32(max(v, 16)-16) << 8
		p[i] = uint8(min((t*38155>>16+64)>>7, 255)) // 255/219
	}
}

func expandChromaScalar(p []uint8) {
	for i, v := range p {
		t := (int32(v) - 128) << 8
		p[i] = clip8((t*18651>>16+32)>>6 + 128) // 255/224
	}
}

func clampInt(v, lo, hi int) int { return min(max(v, lo), hi) }

func (d *vp8Decoder) headers(rest []byte) error {
	r := &d.first
	r.flag() // color space
	r.flag() // clamping hint
	d.segProb = [3]uint8{255, 255, 255}
	if d.useSegments = r.flag(); d.useSegments {
		d.updateMap = r.flag()
		if r.flag() {
			d.relative = !r.flag()
			for i := range d.segQuant {
				d.segQuant[i] = r.signed(7)
			}
			for i := range d.segFilter {
				d.segFilter[i] = r.signed(6)
			}
		}
		if d.updateMap {
			for i := range d.segProb {
				if r.flag() {
					d.segProb[i] = uint8(r.uint(8))
				}
			}
		}
	}
	d.simple = r.flag()
	d.level = r.uint(6)
	d.sharpness = r.uint(3)
	if d.useDelta = r.flag(); d.useDelta && r.flag() {
		for i := range d.refDelta {
			d.refDelta[i] = r.signed(6)
		}
		for i := range d.modeDelta {
			d.modeDelta[i] = r.signed(6)
		}
	}
	d.nParts = 1 << r.uint(2)
	sizes := 3 * (d.nParts - 1)
	if len(rest) < sizes {
		return io.ErrUnexpectedEOF
	}
	data := rest[sizes:]
	for i := range d.nParts {
		n := len(data)
		if i < d.nParts-1 {
			n = int(rest[3*i]) | int(rest[3*i+1])<<8 | int(rest[3*i+2])<<16
			if n > len(data) {
				return io.ErrUnexpectedEOF
			}
		}
		d.parts[i].init(data[:n])
		data = data[n:]
	}

	base := r.uint(7)
	y1dc, y2dc, y2ac, uvdc, uvac := r.signed(4), r.signed(4), r.signed(4), r.signed(4), r.signed(4)
	for i := range d.quants {
		q := base
		if d.useSegments {
			q = d.segQuant[i]
			if d.relative {
				q += base
			}
		}
		d.quants[i] = newQuant(q, y1dc, y2dc, y2ac, uvdc, uvac)
	}
	d.filterParams()
	r.flag() // refresh entropy
	for i := range d.probs {
		for j := range d.probs[i] {
			for k := range d.probs[i][j] {
				for l := range d.probs[i][j][k] {
					if r.bit(updateProbs[i][j][k][l]) {
						d.probs[i][j][k][l] = uint8(r.uint(8))
					} else {
						d.probs[i][j][k][l] = defaultProbs[i][j][k][l]
					}
				}
			}
		}
	}
	for i := range d.places {
		for n := range bands {
			d.places[i][n] = d.probs[i][bands[n]]
		}
	}
	if d.useSkip = r.flag(); d.useSkip {
		d.skipProb = uint8(r.uint(8))
	}
	if r.over() {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func newQuant(q, y1dc, y2dc, y2ac, uvdc, uvac int) quant {
	at := func(t *[128]uint16, i, hi int) int32 { return int32(t[clampInt(i, 0, hi)]) }
	return quant{
		y1: [2]int32{at(&dcSteps, q+y1dc, 127), at(&acSteps, q, 127)},
		y2: [2]int32{2 * at(&dcSteps, q+y2dc, 127), max(8, at(&acSteps, q+y2ac, 127)*155/100)},
		// The chroma step stops at 132, the value at index 117.
		uv: [2]int32{at(&dcSteps, q+uvdc, 117), at(&acSteps, q+uvac, 127)},
	}
}

func (d *vp8Decoder) filterParams() {
	if d.level == 0 {
		return
	}
	for s := range d.filters {
		base := d.level
		if d.useSegments {
			base = d.segFilter[s]
			if d.relative {
				base += d.level
			}
		}
		for i := range d.filters[s] {
			level := base
			if d.useDelta {
				level += d.refDelta[0]
				if i == 1 {
					level += d.modeDelta[0]
				}
			}
			d.filters[s][i] = newFilterParam(level, d.sharpness)
			d.filters[s][i].inner = i == 1
		}
	}
}

func newFilterParam(level, sharpness int) (f filterParam) {
	level = min(level, 63)
	if level <= 0 {
		return f
	}
	il := level
	if sharpness > 0 {
		il >>= 1
		if sharpness > 4 {
			il >>= 1
		}
		il = min(il, 9-sharpness)
	}
	il = max(il, 1)
	f.ilimit = uint8(il)
	f.limit = uint8(2*level + il)
	switch {
	case level >= 40:
		f.hev = 2
	case level >= 15:
		f.hev = 1
	}
	return f
}

// run decodes all macroblocks. Entropy decoding, luma reconstruction, luma
// filtering and chroma are independent apart from their order, so each runs
// on its own goroutine for larger images.
func (d *vp8Decoder) run() {
	newRow := func() *vp8Row {
		return &vp8Row{make([]macroblock, d.mbw), make([]int16, d.mbw*mbCoeffs)}
	}
	yf := func(y int, r *vp8Row) {
		if d.level != 0 {
			d.filterLuma(y, r.mbs)
		}
	}
	cf := func(y int, r *vp8Row) {
		d.reconChroma(y, r)
		if d.level != 0 && !d.simple {
			d.filterChroma(y, r.mbs)
		}
	}
	if d.mbw*d.mbh < 300 || par.Workers(0) == 1 {
		r := newRow()
		for y := range d.mbh {
			d.parseModes(y, r)
			d.parseRow(y, r)
			d.reconLuma(y, r)
			yf(y, r)
			cf(y, r)
			clear(r.coeffs)
		}
		return
	}
	const depth = 8
	free := make(chan *vp8Row, depth)
	for range depth {
		free <- newRow()
	}
	// The modes come first, then the coefficients, which take the longest. Luma
	// is reconstructed and filtered next, while chroma goes its own way.
	toParse := make(chan *vp8Row, depth)
	toLuma, toFilter, toChroma := make(chan *vp8Row, depth), make(chan *vp8Row, depth), make(chan *vp8Row, depth)
	done := make(chan *vp8Row, 2*depth)
	fin := make(chan struct{}, 3)
	stage := func(in chan *vp8Row, fn func(y int, r *vp8Row), out chan *vp8Row, last bool) {
		y := 0
		for r := range in {
			fn(y, r)
			y++
			out <- r
		}
		if !last {
			close(out)
		}
		fin <- struct{}{}
	}
	go stage(toLuma, d.reconLuma, toFilter, false)
	go stage(toFilter, yf, done, true)
	go stage(toChroma, cf, done, true)
	go func() {
		// A row is reused once luma and chroma have both let go of it.
		half := map[*vp8Row]bool{}
		for r := range done {
			if !half[r] {
				half[r] = true
				continue
			}
			delete(half, r)
			clear(r.coeffs)
			free <- r
		}
	}()
	go func() {
		for y := range d.mbh {
			r := <-free
			d.parseModes(y, r)
			toParse <- r
		}
		close(toParse)
	}()
	for y := range d.mbh {
		r := <-toParse
		d.parseRow(y, r)
		toLuma <- r
		toChroma <- r
	}
	close(toLuma)
	close(toChroma)
	for range 3 {
		<-fin
	}
	close(done)
}

// parseModes reads how the macroblocks of a row are predicted. It only needs
// the first partition, so it can run ahead of parseRow.
func (d *vp8Decoder) parseModes(_ int, row *vp8Row) {
	r := &d.first
	d.leftModes = [4]uint8{}
	for x := range row.mbs {
		mb := &row.mbs[x]
		seg := 0
		if d.updateMap {
			if !r.bit(d.segProb[0]) {
				if r.bit(d.segProb[1]) {
					seg = 1
				}
			} else if seg = 2; r.bit(d.segProb[2]) {
				seg = 3
			}
		}
		mb.segment, mb.skip = uint8(seg), d.useSkip && r.bit(d.skipProb)
		top := d.topModes[4*x : 4*x+4 : 4*x+4]
		if r.bit(145) {
			m := uint8(predDC)
			switch {
			case !r.bit(156):
				if r.bit(163) {
					m = predVE
				}
			case !r.bit(128):
				m = predHE
			default:
				m = predTM
			}
			mb.y = m
			for i := range 4 {
				top[i], d.leftModes[i] = m, m
			}
		} else {
			mb.y = predB
			for j := range 4 {
				l := d.leftModes[j]
				for i := range 4 {
					l = readMode(r, &modeProbs[top[i]][l])
					top[i] = l
					mb.modes[4*j+i] = l
				}
				d.leftModes[j] = l
			}
		}
		switch {
		case !r.bit(142):
			mb.uv = predDC
		case !r.bit(114):
			mb.uv = predVE
		case !r.bit(183):
			mb.uv = predHE
		default:
			mb.uv = predTM
		}
	}
}

// parseRow reads the coefficients of a row, after parseModes.
func (d *vp8Decoder) parseRow(y int, row *vp8Row) {
	part := &d.parts[y&(d.nParts-1)]
	d.leftNZ = [9]uint8{}
	for x := range row.mbs {
		mb := &row.mbs[x]
		mb.nz = 0
		if !mb.skip {
			d.residuals(part, x, mb, (*[mbCoeffs]int16)(row.coeffs[x*mbCoeffs:]), &d.quants[mb.segment])
		} else {
			// The second-level context survives macroblocks without one.
			keepT, keepL := d.topNZ[x][8], d.leftNZ[8]
			d.topNZ[x], d.leftNZ = [9]uint8{}, [9]uint8{}
			if mb.y == predB {
				d.topNZ[x][8], d.leftNZ[8] = keepT, keepL
			}
		}
		mb.filter = d.filters[mb.segment][b2i(mb.y == predB)]
		mb.filter.inner = mb.filter.inner || mb.nz != 0
	}
}

func readMode(r *boolReader, p *[9]uint8) uint8 {
	switch {
	case !r.bit(p[0]):
		return predDC
	case !r.bit(p[1]):
		return predTM
	case !r.bit(p[2]):
		return predVE
	case !r.bit(p[3]):
		if !r.bit(p[4]) {
			return predHE
		}
		if !r.bit(p[5]) {
			return predRD
		}
		return predVR
	case !r.bit(p[6]):
		return predLD
	case !r.bit(p[7]):
		return predVL
	case !r.bit(p[8]):
		return predHD
	}
	return predHU
}

const (
	planeYNoDC = iota // luma whose DC is in the second level
	planeY2
	planeUV
	planeY
)

// residuals reads the coefficients of a macroblock and dequantizes them.
func (d *vp8Decoder) residuals(r *boolReader, x int, mb *macroblock, c *[mbCoeffs]int16, q *quant) {
	top, left := &d.topNZ[x], &d.leftNZ
	first, plane := 0, planeY
	if mb.y != predB {
		var dc [stripLen]int16
		n := r.coeffs(&d.places[planeY2], int(top[8]+left[8]), &q.y2, 0, dc[:])
		nz := uint8(0)
		if n > 0 {
			nz = 1
		}
		top[8], left[8] = nz, nz
		if n > 0 {
			inverseWHT(&dc, c, n > 1)
			mb.nz = 0xFFFF
		}
		first, plane = 1, planeYNoDC
	}
	for j := range 4 {
		l := left[j]
		for i := range 4 {
			n := r.coeffs(&d.places[plane], int(top[i]+l), &q.y1, first, c[j*stripLen+4*i:])
			l = 0
			if n > first {
				l = 1
				mb.nz |= 1 << (4*j + i)
			}
			top[i] = l
		}
		left[j] = l
	}
	for ch := range 2 {
		t, le := top[4+2*ch:6+2*ch], left[4+2*ch:6+2*ch]
		for j := range 2 {
			l := le[j]
			for i := range 2 {
				n := r.coeffs(&d.places[planeUV], int(t[i]+l), &q.uv, 0, c[(4+j)*stripLen+8*ch+4*i:])
				l = 0
				if n > 0 {
					l = 1
					mb.nz |= 1 << (16 + 4*j + 2*ch + i)
				}
				t[i] = l
			}
			le[j] = l
		}
	}
}

var bands = [17]uint8{0, 1, 2, 3, 6, 4, 5, 6, 6, 6, 6, 6, 6, 6, 6, 7, 0}

var catProbs = [4][]uint8{
	{173, 148, 140},
	{176, 155, 140, 135},
	{180, 157, 141, 134, 130},
	{254, 254, 243, 230, 196, 177, 153, 140, 133, 130, 129},
}

// placeProbs has probabilities for the coefficients 0 to 15, and room for one
// after the last.
type placeProbs [32][nContext][nProb]uint8

// coeffs reads one block starting at coefficient n and returns the position
// after its last nonzero one, or the starting n if there is none.
func (b *boolReader) coeffs(probs *placeProbs, ctx int, q *[2]int32, n int, out []int16) int {
	c := (*[52]int16)(out)
	p := &probs[n&31][ctx]
	// The state lives in local variables, which stay in registers.
	val, rng, cnt, pos := b.value, b.rng, b.count, b.p
	src := b.src
	last := n
	scale := q[min(n, 1)]
	for n < 16 {
		// A bit takes at most 7 places, so this is enough for the seven bits
		// of a small coefficient.
		if cnt < 50 {
			if pos+8 <= len(src) {
				val |= binary.BigEndian.Uint64(src[pos:]) >> (cnt & 63)
				k := (64 - cnt) >> 3
				pos += k
				cnt += 8 * k
			} else {
				b.value, b.count, b.p = val, cnt, pos
				b.fill()
				val, cnt, pos = b.value, b.count, b.p
			}
		}
		// Each decision below is step written out, so that there is a single
		// branch for the compiler to emit.
		split := rng * uint32(p[0]) >> 8
		if val>>56 <= uint64(split) {
			val, rng, cnt = normalize(val, split, cnt)
			break
		}
		val, rng, cnt = normalize(val+uint64(^split)<<56, rng-split-1, cnt)
		for {
			split = rng * uint32(p[1]) >> 8
			if val>>56 > uint64(split) {
				val, rng, cnt = normalize(val+uint64(^split)<<56, rng-split-1, cnt)
				break
			}
			val, rng, cnt = normalize(val, split, cnt)
			n++
			scale = q[1]
			if n == 16 {
				goto done
			}
			p = &probs[n&31][0]
			if cnt < 50 {
				b.value, b.count, b.p = val, cnt, pos
				b.fill()
				val, cnt, pos = b.value, b.count, b.p
			}
		}
		next := &probs[(n+1)&31]
		v := int32(1)
		split = rng * uint32(p[2]) >> 8
		if val>>56 <= uint64(split) {
			val, rng, cnt = normalize(val, split, cnt)
			p = &next[1]
		} else {
			val, rng, cnt = normalize(val+uint64(^split)<<56, rng-split-1, cnt)
			split = rng * uint32(p[3]) >> 8
			if val>>56 <= uint64(split) {
				val, rng, cnt = normalize(val, split, cnt)
				split = rng * uint32(p[4]) >> 8
				if val>>56 <= uint64(split) {
					val, rng, cnt = normalize(val, split, cnt)
					v = 2
				} else {
					val, rng, cnt = normalize(val+uint64(^split)<<56, rng-split-1, cnt)
					split = rng * uint32(p[5]) >> 8
					if val>>56 <= uint64(split) {
						val, rng, cnt = normalize(val, split, cnt)
						v = 3
					} else {
						val, rng, cnt = normalize(val+uint64(^split)<<56, rng-split-1, cnt)
						v = 4
					}
				}
			} else {
				val, rng, cnt = normalize(val+uint64(^split)<<56, rng-split-1, cnt)
				b.value, b.rng, b.count, b.p = val, rng, cnt, pos
				v = b.large(p)
				b.fill()
				val, rng, cnt, pos = b.value, b.rng, b.count, b.p
			}
			p = &next[2]
		}
		// The sign is a coin toss, so avoid branching on it.
		split = rng >> 1
		big := uint64(split+1) << 56
		_, borrow := bits.Sub64(val, big, 0)
		neg := borrow - 1 // all ones if the bit is set
		val, rng, cnt = normalize(val-big&neg, split+(rng-2*split-1)&uint32(neg), cnt)
		v = v ^ int32(neg) - int32(neg)
		c[scan[n&15]] = int16(v * scale)
		scale = q[1]
		n++
		last = n
	}
done:
	b.p, b.value, b.rng, b.count = pos, val, rng, cnt
	return last
}

// large reads the rest of a coefficient of 5 or more.
func (b *boolReader) large(p *[nProb]uint8) (v int32) {
	// Up to seven bits can be read after this.
	if b.count < 49 {
		b.fill()
	}
	val, rng, cnt := b.value, b.rng, b.count
	var high, x, y bool
	if val, rng, cnt, high = step(val, rng, cnt, p[6]); !high {
		val, rng, cnt, x = step(val, rng, cnt, p[7])
		if !x {
			val, rng, cnt, y = step(val, rng, cnt, 159)
			v = 5 + int32(b2i(y))
		} else {
			val, rng, cnt, x = step(val, rng, cnt, 165)
			val, rng, cnt, y = step(val, rng, cnt, 145)
			v = 7 + 2*int32(b2i(x)) + int32(b2i(y))
		}
		b.value, b.rng, b.count = val, rng, cnt
		return v
	}
	val, rng, cnt, x = step(val, rng, cnt, p[8])
	cat := 2 * b2i(x)
	val, rng, cnt, y = step(val, rng, cnt, p[9+b2i(x)])
	cat += b2i(y)
	for _, pr := range catProbs[cat] {
		if cnt < 8 {
			b.value, b.count = val, cnt
			b.fill()
			val, cnt = b.value, b.count
		}
		val, rng, cnt, x = step(val, rng, cnt, pr)
		v = v<<1 | int32(b2i(x))
	}
	b.value, b.rng, b.count = val, rng, cnt
	return v + 3 + 8<<cat
}

// inverseWHT spreads the second-level transform over the DC coefficients of
// the luma blocks.
func inverseWHT(in *[stripLen]int16, out *[mbCoeffs]int16, full bool) {
	if !full {
		v := int16((int32(in[0]) + 3) >> 3)
		for j := range 4 {
			for i := range 4 {
				out[j*stripLen+4*i] = v
			}
		}
		return
	}
	var m [16]int32
	for i := range 4 {
		a0, a1 := int32(in[i])+int32(in[48+i]), int32(in[16+i])+int32(in[32+i])
		a2, a3 := int32(in[16+i])-int32(in[32+i]), int32(in[i])-int32(in[48+i])
		m[i], m[8+i], m[4+i], m[12+i] = a0+a1, a0-a1, a3+a2, a3-a2
	}
	for j := range 4 {
		dc := m[4*j] + 3
		a0, a1 := dc+m[4*j+3], m[4*j+1]+m[4*j+2]
		a2, a3 := m[4*j+1]-m[4*j+2], dc-m[4*j+3]
		o := out[j*stripLen:][:16]
		o[0], o[4], o[8], o[12] = int16((a0+a1)>>3), int16((a3+a2)>>3), int16((a0-a1)>>3), int16((a3-a2)>>3)
	}
}
