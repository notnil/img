package webp

import (
	"encoding/binary"
	"errors"
	"image"
	"io"
	"math"
	"runtime"
	"sync/atomic"

	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
	"github.com/notnil/img/internal/pix"
)

// vp8Encoder codes one key frame. Macroblocks are analysed and quantized in a
// wavefront: a row trails the one above it by two macroblocks.
type vp8Encoder struct {
	w, h, mbw, mbh int
	effort         int
	workers        int
	y, u, v        []uint8 // source planes padded to whole macroblocks

	q       int
	quant   quant
	lambda  float32 // squared error worth one bit
	step    [3][2]quantizer
	probs   tokenProbs
	costs   *costTable
	only16  bool
	mbs     []codedMB
	yTop    []uint8
	cTop    []uint8
	topNZ   [][9]uint8
	topMode []uint8
}

type codedMB struct {
	y, uv  uint8
	skip   bool
	modes  [16]uint8
	levels [mbCoeffs]int16 // in strip layout, luma DC separate
	dc     [16]int16       // second level in coding order
}

var mbPool mem.Pool[codedMB]

type quantizer struct {
	step int32
	inv  uint32 // 2^17 / step
	bias uint32
	dead int32 // magnitudes up to this one become zero
}

func newQuantizer(step int32, round float64) quantizer {
	q := quantizer{step: step, inv: uint32((1<<17 + step/2) / step), bias: uint32(round * (1 << 17))}
	for q.level(q.dead+1) == 0 {
		q.dead++
	}
	return q
}

func (q *quantizer) level(v int32) int32 {
	if v < 0 {
		return -int32((uint32(-v)*q.inv + q.bias) >> 17)
	}
	return int32((uint32(v)*q.inv + q.bias) >> 17)
}

// The two arrays below hold costs in 1/256 bit.
var bitCosts = func() (t [257]uint16) {
	for i := range t {
		p := max(float64(i), 0.5) / 256
		t[i] = uint16(math.Round(-256 * math.Log2(p)))
	}
	return
}()

// bitCost is the cost of coding bit b when prob is the chance of a zero.
func bitCost(b bool, prob uint8) int {
	if b {
		return int(bitCosts[256-int(prob)])
	}
	return int(bitCosts[prob])
}

const maxCost = 68 // levels from here on only differ in extra bits

// costTable[plane][band][ctx][v] is the cost of level v without the test for
// the end of the block, which is eob[plane][band][ctx][more].
type costTable struct {
	level [nPlane][nBand][nContext][maxCost]uint16
	eob   [nPlane][nBand][nContext][2]uint16
}

// Fixed part of the cost of large levels: extra bits and sign.
var extraCosts = func() (t [2049]uint16) {
	for v := 1; v < len(t); v++ {
		c := 256
		switch {
		case v < 5:
		case v <= 6:
			c += bitCost(v == 6, 159)
		case v <= 10:
			c += bitCost(v >= 9, 165) + bitCost(v&1 == 0, 145)
		default:
			cat := category(v)
			p := catProbs[cat]
			x := v - 3 - 8<<cat
			for i, pr := range p {
				c += bitCost(x>>(len(p)-1-i)&1 == 1, pr)
			}
		}
		t[v] = uint16(c)
	}
	return
}()

func category(v int) int {
	switch {
	case v < 19:
		return 0
	case v < 35:
		return 1
	case v < 67:
		return 2
	}
	return 3
}

// treeCost is the cost of the decisions that depend on the block's
// probabilities.
func treeCost(p *[nProb]uint8, v int) int {
	if v == 0 {
		return bitCost(false, p[1])
	}
	c := bitCost(true, p[1])
	if v == 1 {
		return c + bitCost(false, p[2])
	}
	c += bitCost(true, p[2])
	if v < 5 {
		c += bitCost(false, p[3]) + bitCost(v > 2, p[4])
		if v > 2 {
			c += bitCost(v == 4, p[5])
		}
		return c
	}
	c += bitCost(true, p[3]) + bitCost(v > 10, p[6])
	if v <= 10 {
		return c + bitCost(v > 6, p[7])
	}
	cat := category(v)
	return c + bitCost(cat >= 2, p[8]) + bitCost(cat&1 == 1, p[9+cat>>1])
}

func newCostTable(probs *tokenProbs) *costTable {
	t := new(costTable)
	for i := range probs {
		for j := range probs[i] {
			for k := range probs[i][j] {
				p := &probs[i][j][k]
				t.eob[i][j][k] = [2]uint16{uint16(bitCost(false, p[0])), uint16(bitCost(true, p[0]))}
				for v := range maxCost {
					t.level[i][j][k][v] = uint16(treeCost(p, v))
				}
			}
		}
	}
	return t
}

// blockCost returns the cost of a block of levels in strip layout, given the
// number of the last nonzero one plus one.
func (t *costTable) blockCost(c []int16, plane, ctx, first, end int) int {
	_ = c[51]
	if end <= first {
		return int(t.eob[plane][bands[first]][ctx][0])
	}
	cost := 0
	check := true
	for n := first; n < end; n++ {
		b := bands[n] & 7
		if check {
			cost += int(t.eob[plane][b][ctx][1])
		}
		v := int(c[scan[n&15]])
		v = max(v, -v)
		cost += int(t.level[plane][b][ctx][min(v, maxCost-1)]) + int(extraCosts[min(v, 2048)])
		check = v != 0
		ctx = min(v, 2)
	}
	if end < 16 {
		cost += int(t.eob[plane][bands[end]&7][ctx][0])
	}
	return cost
}

func qualityToIndex(q int) int {
	c := float64(q) / 100
	if c < 0.75 {
		c = c * 2 / 3
	} else {
		c = 2*c - 1
	}
	return clampInt(int(math.Round(127*(1-math.Cbrt(c)))), 0, 127)
}

func encodeLossy(w io.Writer, m image.Image, o *Options) error {
	b := m.Bounds()
	e := &vp8Encoder{w: b.Dx(), h: b.Dy(), effort: o.Effort, workers: o.Workers, q: qualityToIndex(o.Quality)}
	e.mbw, e.mbh = (e.w+15)/16, (e.h+15)/16
	if e.w*e.h < 1<<14 {
		e.workers = 1
	}
	alpha := e.load(m)
	data, err := e.encode()
	mem.Bytes.Put(e.y)
	mem.Bytes.Put(e.u)
	mem.Bytes.Put(e.v)
	mbPool.Put(e.mbs)
	if err != nil {
		return err
	}
	defer mem.Bytes.Put(data)
	if alpha == nil {
		return writeRIFF(w, chunk{"VP8 ", data})
	}
	x := make([]byte, 10)
	x[0] = flagAlpha
	x[4], x[5], x[6] = byte(e.w-1), byte((e.w-1)>>8), byte((e.w-1)>>16)
	x[7], x[8], x[9] = byte(e.h-1), byte((e.h-1)>>8), byte((e.h-1)>>16)
	mask := encodeAlpha(alpha, e.w, e.h, o)
	defer mem.Bytes.Put(mask)
	return writeRIFF(w, chunk{"VP8X", x}, chunk{"ALPH", mask}, chunk{"VP8 ", data})
}

// encodeAlpha codes the plane losslessly as the green channel of an image, and
// releases it.
func encodeAlpha(a []uint8, w, h int, o *Options) []byte {
	argb := mem.Uint32.Get(len(a))
	for i, v := range a {
		argb[i] = 0xFF000000 | uint32(v)<<8
	}
	mem.Bytes.Put(a)
	e := llEncoder{effort: o.Effort, workers: o.Workers}
	e.w.Put(1, 8) // compressed, not filtered
	e.lossless(argb, w, h)
	return e.w.Bits().B
}

// load fills the source planes and returns the alpha channel if it is needed.
func (e *vp8Encoder) load(m image.Image) (alpha []uint8) {
	ys, cs := 16*e.mbw, 8*e.mbw
	e.y = mem.Bytes.Get(ys * 16 * e.mbh)
	e.u, e.v = mem.Bytes.Get(cs*8*e.mbh), mem.Bytes.Get(cs*8*e.mbh)
	cw, ch := (e.w+1)/2, (e.h+1)/2
	if s, ok := m.(*image.YCbCr); ok && s.SubsampleRatio == image.YCbCrSubsampleRatio420 && s.Rect.Min.X&1 == 0 && s.Rect.Min.Y&1 == 0 {
		var ly, lc [256]uint8
		for i := range ly {
			ly[i] = uint8((i*219+127)/255 + 16)
			lc[i] = uint8(int(math.Round(float64(i-128)*224/255)) + 128)
		}
		par.Rows(ch, 32, e.workers, func(lo, hi int) {
			for y := 2 * lo; y < min(2*hi, e.h); y++ {
				in := s.Y[s.YOffset(s.Rect.Min.X, s.Rect.Min.Y+y):]
				for x, v := range in[:e.w] {
					e.y[y*ys+x] = ly[v]
				}
			}
			for y := lo; y < hi; y++ {
				o := s.COffset(s.Rect.Min.X, s.Rect.Min.Y+2*y)
				for x, v := range s.Cb[o : o+cw] {
					e.u[y*cs+x] = lc[v]
				}
				for x, v := range s.Cr[o : o+cw] {
					e.v[y*cs+x] = lc[v]
				}
			}
		})
	} else {
		p, stride, opaque := pix.NRGBA(m)
		if !opaque {
			alpha = mem.Bytes.Get(e.w * e.h)
		}
		par.Rows(ch, 16, e.workers, func(lo, hi int) {
			for y := 2 * lo; y < min(2*hi, e.h); y++ {
				in := p[y*stride:][:4*e.w]
				lumaRow(e.y[y*ys:][:e.w], in)
				if alpha != nil {
					for x := range e.w {
						alpha[y*e.w+x] = in[4*x+3]
					}
				}
			}
			for y := lo; y < hi; y++ {
				a := p[2*y*stride:][:4*e.w]
				b := a
				if 2*y+1 < e.h {
					b = p[(2*y+1)*stride:][:4*e.w]
				}
				chromaRow(e.u[y*cs:][:cw], e.v[y*cs:][:cw], a, b)
			}
		})
	}
	pad := func(p []uint8, stride, w, h, full int) {
		for y := range h {
			row := p[y*stride : (y+1)*stride]
			for x := w; x < stride; x++ {
				row[x] = row[w-1]
			}
		}
		for y := h; y < full; y++ {
			copy(p[y*stride:(y+1)*stride], p[(h-1)*stride:h*stride])
		}
	}
	pad(e.y, ys, e.w, e.h, 16*e.mbh)
	pad(e.u, cs, cw, ch, 8*e.mbh)
	pad(e.v, cs, cw, ch, 8*e.mbh)
	return alpha
}

// lumaRow and chromaRow convert RGBA to BT.601 with limited range.
func lumaRowScalar(dst, p []uint8) {
	for x := range dst {
		q := p[4*x : 4*x+3 : 4*x+3]
		dst[x] = uint8((16839*uint32(q[0]) + 33059*uint32(q[1]) + 6420*uint32(q[2]) + 16<<16 + 1<<15) >> 16)
	}
}

func chromaRow(u, v, a, b []uint8) {
	for x := range u {
		i := 8 * x
		j := min(i+4, len(a)-4)
		r := int32(a[i]) + int32(a[j]) + int32(b[i]) + int32(b[j])
		g := int32(a[i+1]) + int32(a[j+1]) + int32(b[i+1]) + int32(b[j+1])
		bl := int32(a[i+2]) + int32(a[j+2]) + int32(b[i+2]) + int32(b[j+2])
		u[x] = clip8((-9719*r - 19081*g + 28800*bl + 128<<18 + 1<<17) >> 18)
		v[x] = clip8((28800*r - 24116*g - 4684*bl + 128<<18 + 1<<17) >> 18)
	}
}

func (e *vp8Encoder) encode() ([]byte, error) {
	e.quant = newQuant(e.q, 0, 0, 0, 0, 0)
	q := &e.quant
	for i, s := range [3][2]int32{q.y1, q.y2, q.uv} {
		e.step[i] = [2]quantizer{newQuantizer(s[0], 0.45), newQuantizer(s[1], 0.36)}
	}
	ac := float32(q.y1[1])
	e.lambda = 0.055 * ac * ac
	e.probs = defaultProbs
	if e.mbs == nil {
		// Analysis writes all that is read later.
		e.mbs = mbPool.Get(e.mbw * e.mbh)
	}
	passes := 1
	if e.effort == 3 {
		passes = 2
	}
	for pass := 0; pass < passes; pass++ {
		e.costs = newCostTable(&e.probs)
		e.analyse()
		e.adapt()
	}
	first := e.header()
	if len(first) >= 1<<19 && !e.only16 {
		// The size field of the partition with the modes is short, and modes
		// of small blocks fill it on very large images.
		e.only16 = true
		e.probs = defaultProbs
		return e.encode()
	}
	parts := e.partitions()
	size := 10 + len(first) + 3*(len(parts)-1)
	for i, p := range parts {
		if i < len(parts)-1 && len(p) >= 1<<24 {
			return nil, errors.New("webp: image too large")
		}
		size += len(p)
	}
	if len(first) >= 1<<19 {
		return nil, errors.New("webp: image too large")
	}
	out := mem.Bytes.Get(size)[:0]
	tag := uint32(len(first))<<5 | 1<<4 // a key frame, shown
	out = append(out, byte(tag), byte(tag>>8), byte(tag>>16), 0x9D, 0x01, 0x2A)
	out = binary.LittleEndian.AppendUint16(out, uint16(e.w))
	out = binary.LittleEndian.AppendUint16(out, uint16(e.h))
	out = append(out, first...)
	for _, p := range parts[:len(parts)-1] {
		out = append(out, byte(len(p)), byte(len(p)>>8), byte(len(p)>>16))
	}
	for _, p := range parts {
		out = append(out, p...)
		mem.Bytes.Put(p)
	}
	mem.Bytes.Put(first)
	return out, nil
}

// analyse picks modes and levels for all macroblocks.
func (e *vp8Encoder) analyse() {
	e.yTop, e.cTop = make([]uint8, 16*e.mbw+4), make([]uint8, 16*e.mbw)
	for i := range e.yTop {
		e.yTop[i] = 127
	}
	for i := range e.cTop {
		e.cTop[i] = 127
	}
	e.topNZ = make([][9]uint8, e.mbw)
	e.topMode = make([]uint8, 4*e.mbw)
	workers := min(par.Workers(e.workers), e.mbh)
	progress := make([]atomic.Int32, e.mbh+1)
	progress[0].Store(math.MaxInt32)
	var next atomic.Int32
	par.Each(workers, workers, func(int) {
		var c mbCoder
		for {
			y := int(next.Add(1)) - 1
			if y >= e.mbh {
				return
			}
			c.start(e, y)
			for x := range e.mbw {
				need := int32(min(x+2, e.mbw))
				for spin := 0; progress[y].Load() < need; spin++ {
					if spin > 64 {
						runtime.Gosched()
					}
				}
				c.macroblock(x)
				progress[y+1].Store(int32(x + 1))
			}
		}
	})
}

type mbCoder struct {
	e        *vp8Encoder
	mby      int
	corner   uint8
	leftC    [2][9]uint8
	leftNZ   [9]uint8
	leftMode [4]uint8

	srcY  [256 + 16]uint8 // padded so that every block has 52 bytes
	srcC  [128 + 16]uint8 // U in the left and V in the right half of each row
	b     workspace       // the reconstruction
	alt   workspace
	cb    workspace
	cAlt  workspace
	coefs [mbCoeffs]int16
	ltmp  [mbCoeffs]int16
}

func (c *mbCoder) start(e *vp8Encoder, y int) {
	c.e, c.mby = e, y
	c.leftNZ, c.leftMode = [9]uint8{}, [4]uint8{}
	for j := range 16 {
		c.b[origin+j*bps-1] = 129
	}
	for ch := range c.leftC {
		for j := range c.leftC[ch] {
			c.leftC[ch][j] = 129
		}
		if y == 0 {
			c.leftC[ch][0] = 127
		}
	}
}

func (c *mbCoder) macroblock(x int) {
	e, b := c.e, &c.b
	mb := &e.mbs[c.mby*e.mbw+x]
	ys, cs := 16*e.mbw, 8*e.mbw
	for j := range 16 {
		*(*[16]uint8)(c.srcY[16*j:]) = *(*[16]uint8)(e.y[(16*c.mby+j)*ys+16*x:])
	}
	for j := range 8 {
		*(*[8]uint8)(c.srcC[16*j:]) = *(*[8]uint8)(e.u[(8*c.mby+j)*cs+8*x:])
		*(*[8]uint8)(c.srcC[16*j+8:]) = *(*[8]uint8)(e.v[(8*c.mby+j)*cs+8*x:])
	}
	b[0] = 129
	if x > 0 {
		for j := range 16 {
			b[origin+j*bps-1] = b[origin+j*bps+15]
		}
		b[0] = c.corner
	}
	if c.mby == 0 {
		b[0] = 127
	}
	top := e.yTop[16*x : 16*x+20]
	copy(b[1:17], top)
	c.corner = top[15]
	tr := [4]uint8(top[16:20])
	if x == e.mbw-1 && c.mby > 0 {
		v := top[15]
		tr = [4]uint8{v, v, v, v}
	}
	for j := range 4 {
		copy(b[j*4*bps+17:], tr[:])
	}

	c.luma(x, mb)
	c.chroma(x, mb)
	copy(e.yTop[16*x:16*x+16], b[origin+15*bps:])

	// A macroblock without any level is skipped.
	any := false
	for _, v := range &mb.levels {
		if v != 0 {
			any = true
			break
		}
	}
	if mb.y != predB && !any {
		any = mb.dc != [16]int16{}
	}
	mb.skip = !any
	if mb.skip {
		t, l := e.topNZ[x][8], c.leftNZ[8]
		e.topNZ[x], c.leftNZ = [9]uint8{}, [9]uint8{}
		if mb.y == predB {
			e.topNZ[x][8], c.leftNZ[8] = t, l
		}
	}
}

func sse16(src *[272]uint8, b *workspace) int {
	s := int32(0)
	for j := range 16 {
		p, q := (*[16]uint8)(src[16*j:]), (*[16]uint8)(b[origin+j*bps:])
		for i, v := range p {
			d := int32(v) - int32(q[i])
			s += d * d
		}
	}
	return int(s)
}

func sse4(src []uint8, b []uint8) int {
	s := int32(0)
	_, _ = src[51], b[3*bps+3]
	for j := range 4 {
		p, q := (*[4]uint8)(src[16*j:]), (*[4]uint8)(b[j*bps:])
		d0, d1, d2, d3 := int32(p[0])-int32(q[0]), int32(p[1])-int32(q[1]), int32(p[2])-int32(q[2]), int32(p[3])-int32(q[3])
		s += d0*d0 + d1*d1 + d2*d2 + d3*d3
	}
	return int(s)
}

// forwardDCT transforms the difference between a 4x4 block of the source,
// with rows 16 apart, and its prediction. The result has strip layout.
func forwardDCT(src, pred []uint8, out []int16) {
	_, _, _ = src[51], pred[3*bps+3], out[51]
	var t [16]int32
	for i := range 4 {
		s, p := (*[4]uint8)(src[16*i:]), (*[4]uint8)(pred[bps*i:])
		d0, d1, d2, d3 := int32(s[0])-int32(p[0]), int32(s[1])-int32(p[1]), int32(s[2])-int32(p[2]), int32(s[3])-int32(p[3])
		a0, a1, a2, a3 := d0+d3, d1+d2, d1-d2, d0-d3
		t[4*i] = (a0 + a1) * 8
		t[4*i+1] = (a2*2217 + a3*5352 + 1812) >> 9
		t[4*i+2] = (a0 - a1) * 8
		t[4*i+3] = (a3*2217 - a2*5352 + 937) >> 9
	}
	for i := range 4 {
		a0, a1, a2, a3 := t[i]+t[12+i], t[4+i]+t[8+i], t[4+i]-t[8+i], t[i]-t[12+i]
		out[i] = int16((a0 + a1 + 7) >> 4)
		v := (a2*2217 + a3*5352 + 12000) >> 16
		if a3 != 0 {
			v++
		}
		out[16+i] = int16(v)
		out[32+i] = int16((a0 - a1 + 7) >> 4)
		out[48+i] = int16((a3*2217 - a2*5352 + 51000) >> 16)
	}
}

// forwardWHT transforms the DC coefficients of the luma blocks. The result is
// in raster order.
func forwardWHT(c *[mbCoeffs]int16, out *[16]int16) {
	var t [16]int32
	for i := range 4 {
		r := c[i*stripLen:]
		v0, v1, v2, v3 := int32(r[0]), int32(r[4]), int32(r[8]), int32(r[12])
		a0, a1, a2, a3 := v0+v2, v1+v3, v1-v3, v0-v2
		t[4*i], t[4*i+1], t[4*i+2], t[4*i+3] = a0+a1, a3+a2, a3-a2, a0-a1
	}
	for i := range 4 {
		a0, a1, a2, a3 := t[i]+t[8+i], t[4+i]+t[12+i], t[4+i]-t[12+i], t[i]-t[8+i]
		out[i], out[4+i], out[8+i], out[12+i] = int16((a0+a1)>>1), int16((a3+a2)>>1), int16((a3-a2)>>1), int16((a0-a1)>>1)
	}
}

// quantize replaces the coefficients of a block by their quantized value,
// stores the levels, and returns the position after the last nonzero one.
func quantize(c, levels []int16, q *[2]quantizer, first int) int {
	_, _ = c[51], levels[51]
	end := first
	s := &q[min(first, 1)]
	for n := first; n < 16; n++ {
		k := scan[n]
		v := int32(c[k])
		if uint32(v+s.dead) <= uint32(2*s.dead) {
			c[k], levels[k] = 0, 0
			s = &q[1]
			continue
		}
		l := s.level(v)
		l = min(max(l, -2047), 2047)
		levels[k] = int16(l)
		c[k] = int16(l * s.step)
		s = &q[1]
		if l != 0 {
			end = n + 1
		}
	}
	return end
}

func b2i(b bool) uint8 {
	if b {
		return 1
	}
	return 0
}

var modeCosts16 = [4]int{
	predDC: bitCost(false, 156) + bitCost(false, 163),
	predVE: bitCost(false, 156) + bitCost(true, 163),
	predHE: bitCost(true, 156) + bitCost(false, 128),
	predTM: bitCost(true, 156) + bitCost(true, 128),
}

var modeCostsC = [4]int{
	predDC: bitCost(false, 142),
	predVE: bitCost(true, 142) + bitCost(false, 114),
	predHE: bitCost(true, 142) + bitCost(true, 114) + bitCost(false, 183),
	predTM: bitCost(true, 142) + bitCost(true, 114) + bitCost(true, 183),
}

var modeCosts4 = func() (t [nPred][nPred][nPred]uint16) {
	for i := range t {
		for j := range t[i] {
			for m := range t[i][j] {
				c := 0
				putMode(uint8(m), &modeProbs[i][j], func(b bool, p uint8) bool { c += bitCost(b, p); return b })
				t[i][j][m] = uint16(c)
			}
		}
	}
	return
}()

// putMode codes a 4x4 mode as a series of decisions.
func putMode(m uint8, p *[9]uint8, bit func(bool, uint8) bool) {
	if bit(m != predDC, p[0]) && bit(m != predTM, p[1]) && bit(m != predVE, p[2]) {
		if !bit(m >= predLD, p[3]) {
			if bit(m != predHE, p[4]) {
				bit(m != predRD, p[5])
			}
		} else if bit(m != predLD, p[6]) && bit(m != predVL, p[7]) {
			bit(m != predHD, p[8])
		}
	}
}

func (c *mbCoder) score(sse, cost int) float32 {
	return float32(sse) + c.e.lambda*float32(cost)*(1.0/256)
}

func (c *mbCoder) luma(x int, mb *codedMB) {
	e := c.e
	// Whole macroblock: the mode with the least error, then its true cost.
	best, bestSSE := uint8(0), math.MaxInt
	c.alt = c.b
	for _, m := range [4]uint8{predDC, predTM, predVE, predHE} {
		predictMB(&c.alt, m, x > 0, c.mby > 0)
		if s := sse16(&c.srcY, &c.alt); s < bestSSE {
			best, bestSSE = m, s
		}
	}
	predictMB(&c.alt, best, x > 0, c.mby > 0)
	top, left := &e.topNZ[x], &c.leftNZ
	mb.y = best
	cost := bitCost(true, 145) + modeCosts16[best]
	for i := range 4 {
		forwardStrip(c.srcY[64*i:], &c.alt, origin+4*i*bps, (*[stripLen]int16)(c.coefs[i*stripLen:]))
	}
	var wht [stripLen]int16
	var raw [16]int16
	forwardWHT(&c.coefs, &raw)
	for i, v := range raw {
		wht[i>>2*16+i&3] = v
	}
	var dcl [stripLen]int16
	dcEnd := quantize(wht[:], dcl[:], &e.step[1], 0)
	for i := range mb.dc {
		mb.dc[i] = dcl[scan[i]]
	}
	cost += e.costs.blockCost(dcl[:], planeY2, int(top[8]+left[8]), 0, dcEnd)
	t16, l16 := *top, *left
	t16[8], l16[8] = b2i(dcEnd > 0), b2i(dcEnd > 0)
	var nz [4]bool
	for i := range 16 {
		k := i>>2*stripLen + i&3*4
		mb.levels[k] = 0
		c.coefs[k] = 0
		end := quantize(c.coefs[k:], mb.levels[k:], &e.step[0], 1)
		cost += e.costs.blockCost(mb.levels[k:], planeYNoDC, int(t16[i&3]+l16[i>>2]), 1, end)
		f := b2i(end > 1)
		t16[i&3], l16[i>>2] = f, f
		nz[i>>2] = nz[i>>2] || f == 1
	}
	if dcEnd > 0 {
		inverseWHT(&wht, &c.coefs, true)
		nz = [4]bool{true, true, true, true}
	}
	for i, f := range nz {
		if f {
			inverseStrip(&c.alt, origin+4*i*bps, (*[stripLen]int16)(c.coefs[i*stripLen:]))
		}
	}
	limit := c.score(sse16(&c.srcY, &c.alt), cost)
	if !e.only16 && c.luma4(x, mb, limit) {
		return
	}
	for j := range 16 {
		*(*[16]uint8)(c.b[origin+j*bps:]) = *(*[16]uint8)(c.alt[origin+j*bps:])
	}
	*top, *left = t16, l16
	for i := range 4 {
		e.topMode[4*x+i], c.leftMode[i] = best, best
	}
}

// luma4 tries to code the macroblock as 4x4 blocks and reports whether that
// beats the given score.
func (c *mbCoder) luma4(x int, mb *codedMB, limit float32) bool {
	e := c.e
	total := e.lambda * float32(bitCost(false, 145)) / 256
	top, left := e.topNZ[x], c.leftNZ
	topM := [4]uint8(e.topMode[4*x:])
	leftM := c.leftMode
	var modes [16]uint8
	full := 1 + e.effort // candidates that are coded for real
	for i := range 16 {
		o := origin + i>>2*4*bps + i&3*4
		src := c.srcY[i>>2*64+i&3*4:]
		k := i>>2*stripLen + i&3*4
		mc := &modeCosts4[topM[i&3]][leftM[i>>2]]
		// Rank the modes by the size of the transformed error.
		var rank [nPred]int32
		var order [nPred]uint8
		var preds [nPred][16]uint8
		for m := range uint8(nPred) {
			predict4(&c.b, o, m)
			p := &preds[m]
			for j := range 4 {
				*(*[4]uint8)(p[4*j:]) = *(*[4]uint8)(c.b[o+j*bps:])
			}
			r := satd4(src, p) + int32(float32(mc[m])*e.rankLambda())
			n := int(m)
			for ; n > 0 && rank[n-1] > r; n-- {
				rank[n], order[n] = rank[n-1], order[n-1]
			}
			rank[n], order[n] = r, m
		}
		ctx := int(top[i&3] + left[i>>2])
		best := float32(math.MaxFloat32)
		var bestLv, bestC [52]int16
		bestEnd := 0
		for _, m := range order[:full] {
			p := &preds[m]
			for j := range 4 {
				*(*[4]uint8)(c.b[o+j*bps:]) = *(*[4]uint8)(p[4*j:])
			}
			var cf, lv [52]int16
			forwardDCT(src, c.b[o:], cf[:])
			end := quantize(cf[:], lv[:], &e.step[0], 0)
			bits := e.costs.blockCost(lv[:], planeY, ctx, 0, end) + int(mc[m])
			if end > 0 {
				inverseDCT(&c.b, o, cf[:])
			}
			if s := c.score(sse4(src, c.b[o:]), bits); s < best {
				best, bestLv, bestC, bestEnd = s, lv, cf, end
				modes[i] = m
			}
		}
		total += best
		if total >= limit {
			return false
		}
		p := &preds[modes[i]]
		for j := range 4 {
			*(*[4]uint8)(c.b[o+j*bps:]) = *(*[4]uint8)(p[4*j:])
			*(*[4]int16)(c.ltmp[k+16*j:]) = *(*[4]int16)(bestLv[16*j:])
		}
		if bestEnd > 0 {
			inverseDCT(&c.b, o, bestC[:])
		}
		f := b2i(bestEnd > 0)
		top[i&3], left[i>>2] = f, f
		topM[i&3], leftM[i>>2] = modes[i], modes[i]
	}
	mb.y, mb.modes = predB, modes
	copy(mb.levels[:4*stripLen], c.ltmp[:])
	e.topNZ[x], c.leftNZ = top, left
	copy(e.topMode[4*x:], topM[:])
	c.leftMode = leftM
	return true
}

// rankLambda weighs mode bits against the transformed error.
func (e *vp8Encoder) rankLambda() float32 {
	return float32(e.quant.y1[1]) * (0.35 / 256)
}

// satd4 sums the magnitudes of the Hadamard transformed error of a block.
func satd4(src []uint8, p *[16]uint8) int32 {
	_ = src[51]
	var t [16]int32
	for i := range 4 {
		s, q := (*[4]uint8)(src[16*i:]), (*[4]uint8)(p[4*i:])
		d0, d1, d2, d3 := int32(s[0])-int32(q[0]), int32(s[1])-int32(q[1]), int32(s[2])-int32(q[2]), int32(s[3])-int32(q[3])
		a0, a1, a2, a3 := d0+d2, d1+d3, d1-d3, d0-d2
		t[4*i], t[4*i+1], t[4*i+2], t[4*i+3] = a0+a1, a3+a2, a3-a2, a0-a1
	}
	sum := int32(0)
	for i := range 4 {
		a0, a1, a2, a3 := t[i]+t[8+i], t[4+i]+t[12+i], t[4+i]-t[12+i], t[i]-t[8+i]
		b0, b1, b2, b3 := a0+a1, a3+a2, a3-a2, a0-a1
		sum += max(b0, -b0) + max(b1, -b1) + max(b2, -b2) + max(b3, -b3)
	}
	return sum >> 1
}

func (c *mbCoder) chroma(x int, mb *codedMB) {
	e := c.e
	top := (*[16]uint8)(e.cTop[16*x:])
	best, bestScore := uint8(0), float32(math.MaxFloat32)
	predict := func(m uint8) {
		for ch := range 2 {
			predictChroma(&c.cb, origin+8*ch, m, (*[8]uint8)(top[8*ch:]), &c.leftC[ch], x > 0, c.mby > 0)
		}
	}
	for _, m := range [4]uint8{predDC, predTM, predVE, predHE} {
		predict(m)
		s := 0
		for i := 0; i < 128; i++ {
			d := int(c.srcC[i]) - int(c.cb[origin+i>>4*bps+i&15])
			s += d * d
		}
		if v := c.score(s, modeCostsC[m]); v < bestScore {
			best, bestScore = m, v
		}
	}
	predict(best)
	mb.uv = best
	nzT, nzL := &e.topNZ[x], &c.leftNZ
	for j := range 2 {
		cf, lv := (*[stripLen]int16)(c.coefs[(4+j)*stripLen:]), (*[stripLen]int16)(mb.levels[(4+j)*stripLen:])
		forwardStrip(c.srcC[64*j:], &c.cb, origin+4*j*bps, cf)
		any := false
		for i := range 4 {
			f := b2i(quantize(cf[4*i:], lv[4*i:], &e.step[2], 0) > 0)
			nzT[4+i], nzL[4+i&2+j] = f, f
			any = any || f == 1
		}
		if any {
			inverseStrip(&c.cb, origin+4*j*bps, cf)
		}
	}
	for ch := range c.leftC {
		c.leftC[ch][0] = top[8*ch+7]
		for j := range 8 {
			c.leftC[ch][1+j] = c.cb[origin+j*bps+8*ch+7]
		}
	}
	copy(top[:], c.cb[origin+7*bps:])
}

func forwardStripScalar(src []uint8, b *workspace, o int, out *[stripLen]int16) {
	for i := 0; i < 16; i += 4 {
		s := src[i:]
		forwardDCT(s, b[o+i:], out[i:])
	}
}

// walk visits the blocks of a macroblock in coding order with their contexts.
func (mb *codedMB) walk(top, left *[9]uint8, c *[16]int16, fn func(c *[16]int16, plane, ctx, first, end int)) {
	if mb.skip {
		t, l := top[8], left[8]
		*top, *left = [9]uint8{}, [9]uint8{}
		if mb.y == predB {
			top[8], left[8] = t, l
		}
		return
	}
	block := func(k int, plane, first int, t, l *uint8) {
		end := first
		for n := first; n < 16; n++ {
			v := mb.levels[k+int(scan[n])]
			c[n] = v
			if v != 0 {
				end = n + 1
			}
		}
		fn(c, plane, int(*t+*l), first, end)
		f := b2i(end > first)
		*t, *l = f, f
	}
	plane, first := planeY, 0
	if mb.y != predB {
		end := 0
		for n, v := range mb.dc {
			if v != 0 {
				end = n + 1
			}
		}
		fn(&mb.dc, planeY2, int(top[8]+left[8]), 0, end)
		f := b2i(end > 0)
		top[8], left[8] = f, f
		plane, first = planeYNoDC, 1
	}
	for i := range 16 {
		block(i>>2*stripLen+i&3*4, plane, first, &top[i&3], &left[i>>2])
	}
	for ch := range 2 {
		for i := range 4 {
			block((4+i>>1)*stripLen+8*ch+4*(i&1), planeUV, 0, &top[4+2*ch+i&1], &left[4+2*ch+i>>1])
		}
	}
}

// tokens codes one block through bit, whose second argument tells which
// probability applies, or gives a fixed one if the first is nil.
func putBlock(c *[16]int16, plane, ctx, first, end int, probs *tokenProbs, bit func(p *uint8, fixed uint8, b bool) bool) {
	p := &probs[plane][bands[first]][ctx]
	if !bit(&p[0], 0, end > first) {
		return
	}
	for n := first; n < end; {
		v := int(c[n])
		neg := v < 0
		v = max(v, -v)
		n++
		if !bit(&p[1], 0, v != 0) {
			p = &probs[plane][bands[n]][0]
			continue
		}
		if !bit(&p[2], 0, v > 1) {
			p = &probs[plane][bands[n]][1]
		} else {
			if !bit(&p[3], 0, v > 4) {
				if bit(&p[4], 0, v > 2) {
					bit(&p[5], 0, v == 4)
				}
			} else if !bit(&p[6], 0, v > 10) {
				if !bit(&p[7], 0, v > 6) {
					bit(nil, 159, v == 6)
				} else {
					bit(nil, 165, v >= 9)
					bit(nil, 145, v&1 == 0)
				}
			} else {
				cat := category(v)
				bit(&p[8], 0, cat >= 2)
				bit(&p[9+cat>>1], 0, cat&1 == 1)
				x := v - 3 - 8<<cat
				for i, pr := range catProbs[cat] {
					bit(nil, pr, x>>(len(catProbs[cat])-1-i)&1 == 1)
				}
			}
			p = &probs[plane][bands[n]][2]
		}
		bit(nil, 128, neg)
		if n == 16 || !bit(&p[0], 0, n < end) {
			return
		}
	}
}
