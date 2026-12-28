package jpeg

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"io"
	"math/bits"
	"sync"

	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
	"github.com/notnil/img/internal/pix"
)

// DefaultQuality is used when Options.Quality is zero.
const DefaultQuality = 75

// Subsampling selects the chroma resolution.
type Subsampling int

const (
	// SubsampleAuto keeps the layout of *image.YCbCr sources and uses 4:2:0
	// for everything else.
	SubsampleAuto Subsampling = iota
	Subsample444
	Subsample422
	Subsample420
)

// Options configures Encode. A nil pointer selects the defaults.
type Options struct {
	// Quality ranges from 1 to 100; 0 means DefaultQuality.
	Quality     int
	Subsampling Subsampling
	// Optimize derives Huffman tables from the image, which saves a few
	// percent.
	Optimize bool
	// Progressive writes a progressive file. It implies Optimize.
	Progressive bool
	// Workers bounds the number of goroutines; 0 means GOMAXPROCS. The
	// output does not depend on it.
	Workers int
}

var stdQuant = [2][64]uint8{ // zig-zag order
	{
		16, 11, 12, 14, 12, 10, 16, 14,
		13, 14, 18, 17, 16, 19, 24, 40,
		26, 24, 22, 22, 24, 49, 35, 37,
		29, 40, 58, 51, 61, 60, 57, 51,
		56, 55, 64, 72, 92, 78, 64, 68,
		87, 69, 55, 56, 80, 109, 81, 87,
		95, 98, 103, 104, 103, 62, 77, 113,
		121, 112, 100, 120, 92, 101, 103, 99,
	},
	{
		17, 18, 18, 24, 21, 24, 47, 26,
		26, 47, 99, 66, 56, 66, 99, 99,
		99, 99, 99, 99, 99, 99, 99, 99,
		99, 99, 99, 99, 99, 99, 99, 99,
		99, 99, 99, 99, 99, 99, 99, 99,
		99, 99, 99, 99, 99, 99, 99, 99,
		99, 99, 99, 99, 99, 99, 99, 99,
		99, 99, 99, 99, 99, 99, 99, 99,
	},
}

type huffSpec struct {
	counts  [16]uint8
	symbols []uint8
}

var stdHuff = [4]huffSpec{ // luma DC, luma AC, chroma DC, chroma AC
	{
		[16]uint8{0, 1, 5, 1, 1, 1, 1, 1, 1, 0, 0, 0, 0, 0, 0, 0},
		[]uint8{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11},
	},
	{
		[16]uint8{0, 2, 1, 3, 3, 2, 4, 3, 5, 5, 4, 4, 0, 0, 1, 125},
		[]uint8{
			0x01, 0x02, 0x03, 0x00, 0x04, 0x11, 0x05, 0x12, 0x21, 0x31, 0x41, 0x06, 0x13, 0x51, 0x61, 0x07,
			0x22, 0x71, 0x14, 0x32, 0x81, 0x91, 0xa1, 0x08, 0x23, 0x42, 0xb1, 0xc1, 0x15, 0x52, 0xd1, 0xf0,
			0x24, 0x33, 0x62, 0x72, 0x82, 0x09, 0x0a, 0x16, 0x17, 0x18, 0x19, 0x1a, 0x25, 0x26, 0x27, 0x28,
			0x29, 0x2a, 0x34, 0x35, 0x36, 0x37, 0x38, 0x39, 0x3a, 0x43, 0x44, 0x45, 0x46, 0x47, 0x48, 0x49,
			0x4a, 0x53, 0x54, 0x55, 0x56, 0x57, 0x58, 0x59, 0x5a, 0x63, 0x64, 0x65, 0x66, 0x67, 0x68, 0x69,
			0x6a, 0x73, 0x74, 0x75, 0x76, 0x77, 0x78, 0x79, 0x7a, 0x83, 0x84, 0x85, 0x86, 0x87, 0x88, 0x89,
			0x8a, 0x92, 0x93, 0x94, 0x95, 0x96, 0x97, 0x98, 0x99, 0x9a, 0xa2, 0xa3, 0xa4, 0xa5, 0xa6, 0xa7,
			0xa8, 0xa9, 0xaa, 0xb2, 0xb3, 0xb4, 0xb5, 0xb6, 0xb7, 0xb8, 0xb9, 0xba, 0xc2, 0xc3, 0xc4, 0xc5,
			0xc6, 0xc7, 0xc8, 0xc9, 0xca, 0xd2, 0xd3, 0xd4, 0xd5, 0xd6, 0xd7, 0xd8, 0xd9, 0xda, 0xe1, 0xe2,
			0xe3, 0xe4, 0xe5, 0xe6, 0xe7, 0xe8, 0xe9, 0xea, 0xf1, 0xf2, 0xf3, 0xf4, 0xf5, 0xf6, 0xf7, 0xf8,
			0xf9, 0xfa,
		},
	},
	{
		[16]uint8{0, 3, 1, 1, 1, 1, 1, 1, 1, 1, 1, 0, 0, 0, 0, 0},
		[]uint8{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11},
	},
	{
		[16]uint8{0, 2, 1, 2, 4, 4, 3, 4, 7, 5, 4, 4, 0, 1, 2, 119},
		[]uint8{
			0x00, 0x01, 0x02, 0x03, 0x11, 0x04, 0x05, 0x21, 0x31, 0x06, 0x12, 0x41, 0x51, 0x07, 0x61, 0x71,
			0x13, 0x22, 0x32, 0x81, 0x08, 0x14, 0x42, 0x91, 0xa1, 0xb1, 0xc1, 0x09, 0x23, 0x33, 0x52, 0xf0,
			0x15, 0x62, 0x72, 0xd1, 0x0a, 0x16, 0x24, 0x34, 0xe1, 0x25, 0xf1, 0x17, 0x18, 0x19, 0x1a, 0x26,
			0x27, 0x28, 0x29, 0x2a, 0x35, 0x36, 0x37, 0x38, 0x39, 0x3a, 0x43, 0x44, 0x45, 0x46, 0x47, 0x48,
			0x49, 0x4a, 0x53, 0x54, 0x55, 0x56, 0x57, 0x58, 0x59, 0x5a, 0x63, 0x64, 0x65, 0x66, 0x67, 0x68,
			0x69, 0x6a, 0x73, 0x74, 0x75, 0x76, 0x77, 0x78, 0x79, 0x7a, 0x82, 0x83, 0x84, 0x85, 0x86, 0x87,
			0x88, 0x89, 0x8a, 0x92, 0x93, 0x94, 0x95, 0x96, 0x97, 0x98, 0x99, 0x9a, 0xa2, 0xa3, 0xa4, 0xa5,
			0xa6, 0xa7, 0xa8, 0xa9, 0xaa, 0xb2, 0xb3, 0xb4, 0xb5, 0xb6, 0xb7, 0xb8, 0xb9, 0xba, 0xc2, 0xc3,
			0xc4, 0xc5, 0xc6, 0xc7, 0xc8, 0xc9, 0xca, 0xd2, 0xd3, 0xd4, 0xd5, 0xd6, 0xd7, 0xd8, 0xd9, 0xda,
			0xe2, 0xe3, 0xe4, 0xe5, 0xe6, 0xe7, 0xe8, 0xe9, 0xea, 0xf2, 0xf3, 0xf4, 0xf5, 0xf6, 0xf7, 0xf8,
			0xf9, 0xfa,
		},
	},
}

// codeTable maps symbols to code<<8 | length.
type codeTable [256]uint32

func (h *huffSpec) codes() (t codeTable) {
	code, k := uint32(0), 0
	for l, n := range h.counts {
		for range n {
			t[h.symbols[k]] = code<<8 | uint32(l+1)
			code++
			k++
		}
		code <<= 1
	}
	return
}

var stdCodes [4]codeTable

func init() {
	for i := range stdHuff {
		stdCodes[i] = stdHuff[i].codes()
	}
}

type encoder struct {
	w, h   int
	nComp  int
	hs, vs int // luma sampling factors
	mx, my int
	opt    Options

	quant  [2][64]uint8 // zig-zag order
	q      [2]quantizer
	codes  [4]codeTable
	specs  [4]huffSpec
	blocks int // per MCU

	// Exactly one of these describes the source.
	rgba   func(dst []byte, y int) []byte // returns 4*w bytes
	planes *image.YCbCr
	gray   *image.Gray
	x0, y0 int
}

// Encode writes m to w in JPEG format. Transparent pixels are composited
// over black, as the standard library does.
func Encode(w io.Writer, m image.Image, o *Options) error {
	e := &encoder{}
	if o != nil {
		e.opt = *o
	}
	b := m.Bounds()
	e.w, e.h = b.Dx(), b.Dy()
	if e.w <= 0 || e.h <= 0 || e.w > 65535 || e.h > 65535 {
		return errors.New("jpeg: image dimensions must be between 1 and 65535")
	}
	if e.opt.Quality == 0 {
		e.opt.Quality = DefaultQuality
	}
	e.setQuality(max(1, min(100, e.opt.Quality)))
	e.source(m)
	e.blocks = 1
	if e.nComp == 3 {
		e.blocks = e.hs*e.vs + 2
	}
	e.mx = (e.w + 8*e.hs - 1) / (8 * e.hs)
	e.my = (e.h + 8*e.vs - 1) / (8 * e.vs)
	for i := range stdHuff {
		e.specs[i], e.codes[i] = stdHuff[i], stdCodes[i]
	}

	return e.encode(w)
}

// flushSize is how much output is collected before it is written.
const flushSize = 64 << 10

func (e *encoder) setQuality(quality int) {
	scale := 200 - quality*2
	if quality < 50 {
		scale = 5000 / quality
	}
	for t := range e.quant {
		var natural [64]uint8
		for z := range e.quant[t] {
			v := uint8(max(1, min(255, (int(stdQuant[t][z])*scale+50)/100)))
			e.quant[t][z] = v
			natural[unzig[z]] = v
		}
		e.q[t].init(&natural)
	}
}

func (e *encoder) source(m image.Image) {
	b := m.Bounds()
	e.x0, e.y0 = b.Min.X, b.Min.Y
	e.nComp, e.hs, e.vs = 3, 2, 2
	switch e.opt.Subsampling {
	case Subsample444:
		e.hs, e.vs = 1, 1
	case Subsample422:
		e.vs = 1
	}
	w := e.w
	switch m := m.(type) {
	case *image.Gray:
		e.nComp, e.hs, e.vs, e.gray = 1, 1, 1, m
		return
	case *image.YCbCr:
		hs, vs := 0, 0
		switch m.SubsampleRatio {
		case image.YCbCrSubsampleRatio444:
			hs, vs = 1, 1
		case image.YCbCrSubsampleRatio422:
			hs, vs = 2, 1
		case image.YCbCrSubsampleRatio420:
			hs, vs = 2, 2
		case image.YCbCrSubsampleRatio440:
			hs, vs = 1, 2
		}
		auto := e.opt.Subsampling == SubsampleAuto
		// Planes can be used as they are when chroma sites line up.
		if hs > 0 && (auto || hs == e.hs && vs == e.vs) && b.Min.X%hs == 0 && b.Min.Y%vs == 0 {
			e.hs, e.vs, e.planes = hs, vs, m
			return
		}
		e.rgba = func(dst []byte, y int) []byte {
			for x := range w {
				yi, ci := m.YOffset(b.Min.X+x, b.Min.Y+y), m.COffset(b.Min.X+x, b.Min.Y+y)
				dst[4*x], dst[4*x+1], dst[4*x+2] = color.YCbCrToRGB(m.Y[yi], m.Cb[ci], m.Cr[ci])
			}
			return dst
		}
	case *image.RGBA:
		pix := m.Pix[m.PixOffset(b.Min.X, b.Min.Y):]
		e.rgba = func(_ []byte, y int) []byte { return pix[y*m.Stride:][:4*w] }
	case *image.NRGBA:
		p := m.Pix[m.PixOffset(b.Min.X, b.Min.Y):]
		if pix.OpaqueRows(p, m.Stride, w, b.Dy()) {
			e.rgba = func(_ []byte, y int) []byte { return p[y*m.Stride:][:4*w] }
			return
		}
		e.rgba = func(dst []byte, y int) []byte {
			src := p[y*m.Stride:][:4*w]
			for i := 0; i < len(src); i += 4 {
				a := uint32(src[i+3]) * 0x101
				for k := range 3 {
					dst[i+k] = byte(uint32(src[i+k]) * 0x101 * a / 0xffff >> 8)
				}
			}
			return dst
		}
	default:
		e.rgba = func(dst []byte, y int) []byte {
			for x := range w {
				r, g, bl, _ := m.At(b.Min.X+x, b.Min.Y+y).RGBA()
				dst[4*x], dst[4*x+1], dst[4*x+2] = byte(r>>8), byte(g>>8), byte(bl>>8)
			}
			return dst
		}
	}
}

// strip holds the samples of one MCU row, or of a single MCU.
type strip struct {
	buf    []byte
	p      [3][]byte
	stride [3]int
	full   [2][]byte // full resolution chroma of up to two rows
	tmp    []byte
}

var stripPool = sync.Pool{New: func() any { return new(strip) }}

func (e *encoder) newStrip() *strip {
	s := stripPool.Get().(*strip)
	yw := e.mx * 8 * e.hs
	cw := e.mx * 8
	need := yw*8*e.vs + 2*cw*8 + 4*(yw+16) + 4*e.w
	if cap(s.buf) < need {
		s.buf = make([]byte, need)
	}
	b := s.buf[:need]
	cut := func(n int) []byte { x := b[:n:n]; b = b[n:]; return x }
	s.p = [3][]byte{cut(yw * 8 * e.vs), cut(cw * 8), cut(cw * 8)}
	s.stride = [3]int{yw, cw, cw}
	s.full = [2][]byte{cut(2 * (yw + 16)), cut(2 * (yw + 16))}
	s.tmp = cut(4 * e.w)
	return s
}

func pad(row []byte, n int) {
	if n < len(row) {
		v := row[n-1]
		for i := n; i < len(row); i++ {
			row[i] = v
		}
	}
}

// load fills s with MCU row my.
func (e *encoder) load(s *strip, my int) {
	yw, cw := s.stride[0], s.stride[1]
	rows := 8 * e.vs
	switch {
	case e.gray != nil:
		for r := range rows {
			y := min(my*rows+r, e.h-1)
			dst := s.p[0][r*yw:][:yw]
			copy(dst, e.gray.Pix[e.gray.PixOffset(e.x0, e.y0+y):][:e.w])
			pad(dst, e.w)
		}
	case e.planes != nil:
		m := e.planes
		for r := range rows {
			y := min(my*rows+r, e.h-1)
			dst := s.p[0][r*yw:][:yw]
			copy(dst, m.Y[m.YOffset(e.x0, e.y0+y):][:e.w])
			pad(dst, e.w)
		}
		n := (e.w + e.hs - 1) / e.hs
		for r := range 8 {
			y := min((my*8+r)*e.vs, e.h-1)
			o := m.COffset(e.x0, e.y0+y)
			cb, cr := s.p[1][r*cw:][:cw], s.p[2][r*cw:][:cw]
			copy(cb, m.Cb[o:][:n])
			copy(cr, m.Cr[o:][:n])
			pad(cb, n)
			pad(cr, n)
		}
	default:
		fw := yw + 16
		for r := range rows {
			y := min(my*rows+r, e.h-1)
			src := e.rgba(s.tmp, y)
			dst := s.p[0][r*yw:][:yw]
			var cb, cr []byte
			if e.hs == 1 {
				cb, cr = s.p[1][r*cw:][:cw], s.p[2][r*cw:][:cw]
			} else {
				k := r % e.vs
				cb, cr = s.full[0][k*fw:][:yw], s.full[1][k*fw:][:yw]
			}
			convertRow(dst, cb, cr, src, e.w)
			pad(dst, e.w)
			pad(cb, e.w)
			pad(cr, e.w)
			if e.hs == 1 || r%e.vs != e.vs-1 {
				continue
			}
			o := r / e.vs * cw
			second := (e.vs - 1) * fw
			for i := range 2 {
				halve2x2(s.p[1+i][o:][:cw], s.full[i][:yw], s.full[i][second:][:yw], cw)
			}
		}
	}
}

// transformMCU computes the quantized coefficients of MCU mx of the strip.
func (e *encoder) transformMCU(s *strip, mx int, out [][64]int16) {
	k := 0
	for v := range e.vs {
		for h := range e.hs {
			fdct(&out[k], s.p[0][v*8*s.stride[0]+(mx*e.hs+h)*8:], s.stride[0], &e.q[0])
			k++
		}
	}
	if e.nComp == 3 {
		fdct(&out[k], s.p[1][mx*8:], s.stride[1], &e.q[1])
		fdct(&out[k+1], s.p[2][mx*8:], s.stride[2], &e.q[1])
	}
}

// predictors returns the DC values in effect at the start of MCU row my.
func (e *encoder) predictors(s *strip, my int) (p [3]int32) {
	if my == 0 {
		return
	}
	var b [6][64]int16
	e.load(s, my-1)
	e.transformMCU(s, e.mx-1, b[:])
	n := e.hs * e.vs
	p[0] = int32(b[n-1][0])
	if e.nComp == 3 {
		p[1], p[2] = int32(b[n][0]), int32(b[n+1][0])
	}
	return
}

// bitWriter collects bits, most significant first, without byte stuffing.
type bitWriter struct {
	b    []byte
	bb   uint64
	n    uint
	bits int // total, set by finish
}

func (w *bitWriter) finish() {
	w.bits = len(w.b)*8 + int(w.n)
	for w.n > 0 {
		k := min(8, w.n)
		w.b = append(w.b, byte(w.bb<<(64-w.n)>>56))
		w.n -= k
	}
}

// writeBlock entropy codes one block.
func (w *bitWriter) writeBlock(b *[64]int16, pred int32, dc, ac *codeTable) int32 {
	const maxBlock = 64*4 + 16
	if cap(w.b)-len(w.b) < maxBlock {
		g := make([]byte, len(w.b), 2*cap(w.b)+4096)
		copy(g, w.b)
		w.b = g
	}
	out := w.b[len(w.b) : len(w.b)+maxBlock]
	pos := 0
	bb, n := w.bb, w.n

	d := int32(b[0]) - pred
	s := uint(bits.Len32(uint32(max(d, -d))))
	c := dc[s]
	v := uint32(d+d>>31) & (1<<s - 1)
	bb = bb<<(c&31+uint32(s)) | uint64(c>>8<<s|v)
	n += uint(c&31) + s

	mask := nonzero(b) &^ 1
	var zz [64]int16
	var zm uint64
	for mask != 0 {
		i := bits.TrailingZeros64(mask)
		mask &= mask - 1
		z := zig[i&63] & 63
		zz[z] = b[i&63]
		zm |= 1 << z
	}
	last := 0
	for zm != 0 {
		z := bits.TrailingZeros64(zm)
		zm &= zm - 1
		if n >= 32 {
			n -= 32
			putBE32(out[pos:], uint32(bb>>(n&63)))
			pos += 4
		}
		run := z - last - 1
		last = z
		for run >= 16 {
			c := ac[0xf0]
			bb = bb<<(c&31) | uint64(c>>8)
			n += uint(c & 31)
			run -= 16
			if n >= 32 {
				n -= 32
				putBE32(out[pos:], uint32(bb>>(n&63)))
				pos += 4
			}
		}
		v := int32(zz[z&63])
		s := uint(bits.Len32(uint32(max(v, -v))))
		c := ac[uint8(uint(run)<<4|s)]
		m := uint32(v+v>>31) & (1<<(s&31) - 1)
		bb = bb<<((c&31+uint32(s))&63) | uint64(c>>8<<(s&31)|m)
		n += uint(c&31) + s
	}
	if last < 63 {
		if n >= 32 {
			n -= 32
			putBE32(out[pos:], uint32(bb>>(n&63)))
			pos += 4
		}
		c := ac[0]
		bb = bb<<(c&31) | uint64(c>>8)
		n += uint(c & 31)
	}
	if n >= 32 {
		n -= 32
		putBE32(out[pos:], uint32(bb>>(n&63)))
		pos += 4
	}
	w.b = w.b[:len(w.b)+pos]
	w.bb, w.n = bb, n
	return int32(b[0])
}

func putBE32(p []byte, v uint32) {
	_ = p[3]
	p[0], p[1], p[2], p[3] = byte(v>>24), byte(v>>16), byte(v>>8), byte(v)
}

// stuffer concatenates bit strings and applies byte stuffing.
type stuffer struct {
	out []byte
	acc uint64 // low n bits are pending
	n   uint
}

func (t *stuffer) add(b []byte, nbits int) {
	full := nbits / 8
	if t.n == 0 {
		// Whole bytes line up: copy the runs between 0xff bytes.
		p := b[:full]
		for {
			i := bytes.IndexByte(p, 0xff)
			if i < 0 {
				t.out = append(t.out, p...)
				break
			}
			t.out = append(t.out, p[:i+1]...)
			t.out = append(t.out, 0)
			p = p[i+1:]
		}
	} else {
		i := 0
		if need := 2*full + 16; cap(t.out)-len(t.out) < need {
			g := make([]byte, len(t.out), cap(t.out)+need+need/2)
			copy(g, t.out)
			t.out = g
		}
		w := len(t.out)
		out := t.out[:cap(t.out)]
		for ; i+8 <= full; i += 8 {
			x := be64(b, i)
			v := t.acc<<(64-t.n) | x>>t.n
			t.acc = x
			// Any 0xff byte?
			y := ^v
			if (y-0x0101010101010101)&^y&0x8080808080808080 == 0 {
				putBE32(out[w:], uint32(v>>32))
				putBE32(out[w+4:], uint32(v))
				w += 8
				continue
			}
			for s := 56; s >= 0; s -= 8 {
				c := byte(v >> s)
				out[w] = c
				w++
				if c == 0xff {
					out[w] = 0
					w++
				}
			}
		}
		t.out = out[:w]
		for ; i < full; i++ {
			t.acc = t.acc<<8 | uint64(b[i])
			t.emit(byte(t.acc >> t.n))
		}
	}
	if r := uint(nbits % 8); r > 0 {
		t.acc = t.acc<<r | uint64(b[full]>>(8-r))
		t.n += r
		if t.n >= 8 {
			t.n -= 8
			t.emit(byte(t.acc >> t.n))
		}
	}
}

func (t *stuffer) emit(c byte) {
	t.out = append(t.out, c)
	if c == 0xff {
		t.out = append(t.out, 0)
	}
}

// flush pads the last byte with ones.
func (t *stuffer) flush() {
	if t.n > 0 {
		k := 8 - t.n
		t.acc = t.acc<<k | (1<<k - 1)
		t.n = 0
		t.emit(byte(t.acc))
	}
}

var writerPool = sync.Pool{New: func() any { return new(bitWriter) }}

func (e *encoder) encode(w io.Writer) error {
	out := append(mem.Bytes.Get(2 * flushSize)[:0], 0xff, mSOI, 0xff, mAPP0, 0, 16, 'J', 'F', 'I', 'F', 0, 1, 1, 0, 0, 1, 0, 1, 0, 0)
	nt := 1
	if e.nComp == 3 {
		nt = 2
	}
	out = append(out, 0xff, mDQT, 0, byte(2+65*nt))
	for i := range nt {
		out = append(out, byte(i))
		out = append(out, e.quant[i][:]...)
	}
	sof := byte(mSOF0)
	if e.opt.Progressive {
		sof = mSOF2
	}
	out = append(out, 0xff, sof, 0, byte(8+3*e.nComp), 8, byte(e.h>>8), byte(e.h), byte(e.w>>8), byte(e.w), byte(e.nComp),
		1, byte(e.hs<<4|e.vs), 0)
	if e.nComp == 3 {
		out = append(out, 2, 0x11, 1, 3, 0x11, 1)
	}
	if e.opt.Progressive {
		if _, err := w.Write(out); err != nil {
			return err
		}
		mem.Bytes.Put(out)
		return e.encodeProgressive(w)
	}

	var coefs *[][64]int16
	if e.opt.Optimize {
		coefs = e.transformAll()
		defer coefPool.Put(coefs)
		e.optimize(*coefs)
	}
	for i := range 2 * nt {
		out = e.appendDHT(out, byte(i&1<<4|i>>1), &e.specs[i])
	}
	out = append(out, 0xff, mSOS, 0, byte(6+2*e.nComp), byte(e.nComp), 1, 0)
	if e.nComp == 3 {
		out = append(out, 2, 0x11, 3, 0x11)
	}
	out = append(out, 0, 63, 0)

	// Encode groups of MCU rows independently and join the bit strings as they
	// are finished.
	group := e.group()
	n := (e.my + group - 1) / group
	parts := make([]*bitWriter, n)
	t := stuffer{out: out}
	err := par.Ordered(n, e.opt.Workers, func(i int) {
		w := writerPool.Get().(*bitWriter)
		w.b, w.bb, w.n = w.b[:0], 0, 0
		parts[i] = w
		var pred [3]int32
		var local [6][64]int16
		var s *strip
		first := i * group
		luma := e.hs * e.vs
		if coefs == nil {
			s = e.newStrip()
			defer stripPool.Put(s)
			pred = e.predictors(s, first)
		} else if first > 0 {
			prev := (*coefs)[(first*e.mx-1)*e.blocks:]
			pred[0] = int32(prev[luma-1][0])
			if e.nComp == 3 {
				pred[1], pred[2] = int32(prev[luma][0]), int32(prev[luma+1][0])
			}
		}
		for my := first; my < min(e.my, first+group); my++ {
			if coefs == nil {
				e.load(s, my)
			}
			for mx := range e.mx {
				b := local[:]
				if coefs == nil {
					e.transformMCU(s, mx, b)
				} else {
					b = (*coefs)[(my*e.mx+mx)*e.blocks:]
				}
				for k := range luma {
					pred[0] = w.writeBlock(&b[k], pred[0], &e.codes[0], &e.codes[1])
				}
				if e.nComp == 3 {
					pred[1] = w.writeBlock(&b[luma], pred[1], &e.codes[2], &e.codes[3])
					pred[2] = w.writeBlock(&b[luma+1], pred[2], &e.codes[2], &e.codes[3])
				}
			}
		}
		w.finish()
	}, func(i int) error {
		t.add(parts[i].b, parts[i].bits)
		writerPool.Put(parts[i])
		parts[i] = nil
		if len(t.out) < flushSize {
			return nil
		}
		_, err := w.Write(t.out)
		t.out = t.out[:0]
		return err
	})
	if err != nil {
		return err
	}
	t.flush()
	_, err = w.Write(append(t.out, 0xff, mEOI))
	mem.Bytes.Put(t.out)
	return err
}

// group returns the number of MCU rows handled as one unit of work.
func (e *encoder) group() int {
	return max(1, (96<<10)/(e.mx*64*e.hs*e.vs))
}

func (e *encoder) appendDHT(out []byte, id byte, h *huffSpec) []byte {
	n := 2 + 17 + len(h.symbols)
	out = append(out, 0xff, mDHT, byte(n>>8), byte(n), id)
	out = append(out, h.counts[:]...)
	return append(out, h.symbols...)
}

var coefPool = sync.Pool{New: func() any { return new([][64]int16) }}

// transformAll computes every coefficient, MCU by MCU.
func (e *encoder) transformAll() *[][64]int16 {
	n := e.mx * e.my * e.blocks
	c := coefPool.Get().(*[][64]int16)
	if cap(*c) < n {
		*c = make([][64]int16, n)
	}
	*c = (*c)[:n]
	par.Rows(e.my, e.group(), e.opt.Workers, func(lo, hi int) {
		s := e.newStrip()
		defer stripPool.Put(s)
		for my := lo; my < hi; my++ {
			e.load(s, my)
			for mx := range e.mx {
				e.transformMCU(s, mx, (*c)[(my*e.mx+mx)*e.blocks:])
			}
		}
	})
	return c
}

type histogram [256]uint32

func (e *encoder) optimize(coefs [][64]int16) {
	luma := e.hs * e.vs
	var total [4]histogram
	var mu sync.Mutex
	par.Rows(e.my, e.group(), e.opt.Workers, func(lo, hi int) {
		var h [4]histogram
		var pred [3]int32
		if lo > 0 {
			prev := coefs[(lo*e.mx-1)*e.blocks:]
			pred[0] = int32(prev[luma-1][0])
			if e.nComp == 3 {
				pred[1], pred[2] = int32(prev[luma][0]), int32(prev[luma+1][0])
			}
		}
		for i := lo * e.mx * e.blocks; i < hi*e.mx*e.blocks; i++ {
			k := i % e.blocks
			c, t := 0, 0
			if k >= luma {
				c, t = 1+k-luma, 2
			}
			b := &coefs[i]
			d := int32(b[0]) - pred[c]
			pred[c] = int32(b[0])
			h[t][bits.Len32(uint32(max(d, -d)))]++
			countAC(b, &h[t+1])
		}
		mu.Lock()
		for i := range total {
			for j, v := range h[i] {
				total[i][j] += v
			}
		}
		mu.Unlock()
	})
	for i := range total {
		if i >= 2 && e.nComp == 1 {
			break
		}
		e.specs[i] = total[i].spec()
		e.codes[i] = e.specs[i].codes()
	}
}

func countAC(b *[64]int16, h *histogram) {
	mask := nonzero(b) &^ 1
	var zm uint64
	var size [64]uint8
	for mask != 0 {
		i := bits.TrailingZeros64(mask)
		mask &= mask - 1
		z := zig[i&63] & 63
		v := int32(b[i&63])
		size[z] = uint8(bits.Len32(uint32(max(v, -v))))
		zm |= 1 << z
	}
	last := 0
	for zm != 0 {
		z := bits.TrailingZeros64(zm)
		zm &= zm - 1
		run := z - last - 1
		last = z
		for ; run >= 16; run -= 16 {
			h[0xf0]++
		}
		h[uint8(run<<4)|size[z&63]]++
	}
	if last < 63 {
		h[0]++
	}
}

// spec builds an optimal table limited to 16 bits that avoids the all-ones
// code, following Annex K.2 of the standard.
func (h *histogram) spec() huffSpec {
	var freq [257]uint32
	copy(freq[:], h[:])
	freq[256] = 1 // reserves the all-ones code
	var size [257]int
	var other [257]int
	for i := range other {
		other[i] = -1
	}
	for {
		c1, c2 := -1, -1
		for i, f := range freq {
			if f == 0 {
				continue
			}
			if c1 < 0 || f <= freq[c1] {
				c1, c2 = i, c1
			} else if c2 < 0 || f <= freq[c2] {
				c2 = i
			}
		}
		if c2 < 0 {
			break
		}
		freq[c1] += freq[c2]
		freq[c2] = 0
		for size[c1]++; other[c1] >= 0; size[c1]++ {
			c1 = other[c1]
		}
		other[c1] = c2
		for size[c2]++; other[c2] >= 0; size[c2]++ {
			c2 = other[c2]
		}
	}
	var count [258]int
	for _, s := range size {
		count[s]++
	}
	count[0] = 0
	for i := 257; i > 16; i-- {
		for count[i] > 0 {
			j := i - 2
			for count[j] == 0 {
				j--
			}
			count[i] -= 2
			count[i-1]++
			count[j+1] += 2
			count[j]--
		}
	}
	i := 16
	for count[i] == 0 {
		i--
	}
	count[i]--
	var s huffSpec
	for l := 1; l <= 16; l++ {
		s.counts[l-1] = uint8(count[l])
	}
	for l := 1; l <= 257; l++ {
		for sym, z := range size[:256] {
			if z == l {
				s.symbols = append(s.symbols, uint8(sym))
			}
		}
	}
	return s
}
