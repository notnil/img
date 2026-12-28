package tiff

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"io"
	"math/bits"
	"sync"
	"sync/atomic"

	"github.com/notnil/img/internal/ccitt"
	"github.com/notnil/img/internal/flate"
	"github.com/notnil/img/internal/lzw"
	"github.com/notnil/img/internal/par"
	"github.com/notnil/img/internal/pix"
	"github.com/notnil/img/jpeg"
)

// kind is the type of image a directory decodes to.
type kind int

const (
	kGray kind = iota
	kGray16
	kPaletted
	kRGBA
	kNRGBA
	kRGBA64
	kNRGBA64
	kCMYK
)

type layout struct {
	w, h        int
	comp        int
	photo       int
	bps, spp    int
	planar      bool
	predictor   int
	blockW      int // tile width, or w for strips
	blockH      int
	across      int // blocks per row
	down        int
	offsets     field
	counts      field
	kind        kind
	pal         color.Palette
	pal64       []color.RGBA64
	alpha       bool // the sample after the colors is alpha
	colors      int  // color samples per pixel
	subH, subV  int
	tiled       bool
	reverseBits bool
	t4          int
	tables      []byte
	coeffs      [3]float64
	refBW       [6]float64
}

func (l *layout) model() color.Model {
	switch l.kind {
	case kGray:
		return color.GrayModel
	case kGray16:
		return color.Gray16Model
	case kPaletted:
		return l.pal
	case kNRGBA:
		return color.NRGBAModel
	case kRGBA64:
		return color.RGBA64Model
	case kNRGBA64:
		return color.NRGBA64Model
	case kCMYK:
		return color.CMYKModel
	}
	return color.RGBAModel
}

func (f *file) layout(d dir) (*layout, error) {
	l := &layout{
		w:         f.first(d, tagWidth, 0),
		h:         f.first(d, tagHeight, 0),
		comp:      f.first(d, tagCompression, compNone),
		photo:     f.first(d, tagPhotometric, -1),
		spp:       f.first(d, tagSamplesPerPixel, 1),
		bps:       f.first(d, tagBitsPerSample, 1),
		predictor: f.first(d, tagPredictor, 1),
		t4:        f.first(d, tagT4Options, 0),
		subH:      1,
		subV:      1,
	}
	if l.w <= 0 || l.h <= 0 {
		return nil, FormatError("missing or zero dimensions")
	}
	if int64(l.w) > maxPixels/int64(l.h) {
		return nil, UnsupportedError("image size")
	}
	if l.spp < 1 || l.spp > 64 {
		return nil, UnsupportedError("samples per pixel")
	}
	if l.bps < 1 || l.bps > 32 {
		return nil, UnsupportedError("bits per sample")
	}
	if v, ok := d[tagBitsPerSample]; ok {
		for i := range min(v.n, l.spp) {
			if int(f.uint(v, i)) != l.bps {
				return nil, UnsupportedError("samples of different depths")
			}
		}
	}
	switch f.first(d, tagSampleFormat, 1) {
	case 1, 2, 4:
		// Signed samples are read as if unsigned, as libtiff's RGBA reader does.
	default:
		return nil, UnsupportedError("floating point samples")
	}
	l.planar = f.first(d, tagPlanarConfig, 1) == 2 && l.spp > 1
	l.reverseBits = f.first(d, tagFillOrder, 1) == 2
	if t, ok := d[tagJPEGTables]; ok && l.comp == compJPEG {
		l.tables = t.data
	}
	if l.photo < 0 {
		// Required, but some fax software leaves it out.
		switch {
		case l.comp >= compCCITT && l.comp <= compG4:
			l.photo = photoWhiteIsZero
		case l.spp >= 3:
			l.photo = photoRGB
		default:
			l.photo = photoBlackIsZero
		}
	}

	extra := -1
	if v, ok := d[tagExtraSamples]; ok && v.n > 0 {
		extra = int(f.uint(v, 0))
	}
	switch l.photo {
	case photoWhiteIsZero, photoBlackIsZero, photoMask:
		l.colors = 1
	case photoPalette:
		l.colors = 1
	case photoRGB, photoYCbCr:
		l.colors = 3
	case photoCMYK:
		if f.first(d, 332, 1) != 1 {
			return nil, UnsupportedError("ink set")
		}
		l.colors = 4
	default:
		return nil, UnsupportedError("photometric interpretation")
	}
	if l.spp < l.colors {
		return nil, FormatError("too few samples per pixel")
	}
	l.alpha = l.spp > l.colors && (extra == 1 || extra == 2) && l.photo != photoCMYK && l.photo != photoPalette
	deep := l.bps > 8
	switch {
	case l.photo == photoCMYK:
		l.kind = kCMYK
	case l.photo == photoPalette:
		cm, ok := d[tagColorMap]
		if !ok || l.bps > 16 || cm.typ != 3 || cm.n < 3<<l.bps {
			return nil, FormatError("bad color map")
		}
		n := 1 << l.bps
		l.pal64 = make([]color.RGBA64, n)
		wide := false
		for i := range l.pal64 {
			r, g, b := f.uint(cm, i), f.uint(cm, n+i), f.uint(cm, 2*n+i)
			wide = wide || r|g|b > 255
			l.pal64[i] = color.RGBA64{R: uint16(r), G: uint16(g), B: uint16(b), A: 0xFFFF}
		}
		if !wide {
			// Written by software that did not scale to 16 bits.
			for i, c := range l.pal64 {
				l.pal64[i] = color.RGBA64{R: c.R * 257, G: c.G * 257, B: c.B * 257, A: 0xFFFF}
			}
		}
		if l.bps > 8 {
			l.kind = kRGBA64
			break
		}
		l.kind = kPaletted
		l.pal = make(color.Palette, n)
		for i, c := range l.pal64 {
			l.pal[i] = color.RGBA{R: uint8(c.R >> 8), G: uint8(c.G >> 8), B: uint8(c.B >> 8), A: 0xFF}
		}
	case l.colors == 1 && !l.alpha:
		l.kind = kGray
		if deep {
			l.kind = kGray16
		}
	case l.alpha && extra == 2:
		l.kind = kNRGBA
		if deep {
			l.kind = kNRGBA64
		}
	default:
		l.kind = kRGBA
		if deep {
			l.kind = kRGBA64
		}
	}
	if l.photo == photoYCbCr {
		if l.bps != 8 {
			return nil, UnsupportedError("YCbCr with other than 8 bits")
		}
		l.coeffs = [3]float64{0.299, 0.587, 0.114}
		if v, ok := d[tagYCbCrCoeffs]; ok && v.n >= 3 {
			for i := range 3 {
				l.coeffs[i] = f.rational(v, i)
			}
			if l.coeffs[1] == 0 {
				return nil, FormatError("bad YCbCr coefficients")
			}
		}
		l.refBW = [6]float64{0, 255, 128, 255, 128, 255}
		if v, ok := d[tagReferenceBW]; ok && v.n >= 6 {
			for i := range 6 {
				l.refBW[i] = f.rational(v, i)
			}
		}
		l.subH, l.subV = 2, 2
		if v, ok := d[tagYCbCrSubsample]; ok && v.n >= 2 {
			l.subH, l.subV = int(f.uint(v, 0)), int(f.uint(v, 1))
		}
		ok := func(n int) bool { return n == 1 || n == 2 || n == 4 }
		if !ok(l.subH) || !ok(l.subV) {
			return nil, FormatError("bad YCbCr subsampling")
		}
	}

	if tw, ok := d[tagTileWidth]; ok && tw.n > 0 {
		l.tiled = true
		l.blockW = f.first(d, tagTileWidth, 0)
		l.blockH = f.first(d, tagTileHeight, 0)
		l.offsets, l.counts = d[tagTileOffsets], d[tagTileByteCounts]
		if l.offsets.n == 0 {
			l.offsets, l.counts = d[tagStripOffsets], d[tagStripByteCounts]
		}
		if l.blockW <= 0 || l.blockH <= 0 || l.blockW > 1<<20 || l.blockH > 1<<20 {
			return nil, FormatError("bad tile size")
		}
	} else {
		l.blockW = l.w
		l.blockH = f.first(d, tagRowsPerStrip, l.h)
		if l.blockH <= 0 || l.blockH > l.h {
			l.blockH = l.h
		}
		l.offsets, l.counts = d[tagStripOffsets], d[tagStripByteCounts]
	}
	l.across = (l.w + l.blockW - 1) / l.blockW
	l.down = (l.h + l.blockH - 1) / l.blockH
	return l, nil
}

// blockRows returns the number of rows stored in blocks of block row by.
func (l *layout) blockRows(by int) int {
	if l.tiled {
		return l.blockH
	}
	return min(l.blockH, l.h-by*l.blockH)
}

// rowBytes returns the size of one stored row of a block.
func (l *layout) rowBytes() int {
	n := l.blockW * l.bps
	if !l.planar {
		n *= l.spp
	}
	return (n + 7) / 8
}

type canvas struct {
	image.Image
	p      []byte
	stride int
	bpp    int
}

func (l *layout) canvas() canvas {
	r := image.Rect(0, 0, l.w, l.h)
	switch l.kind {
	case kGray:
		m := image.NewGray(r)
		return canvas{m, m.Pix, m.Stride, 1}
	case kGray16:
		m := image.NewGray16(r)
		return canvas{m, m.Pix, m.Stride, 2}
	case kPaletted:
		m := image.NewPaletted(r, l.pal)
		return canvas{m, m.Pix, m.Stride, 1}
	case kNRGBA:
		m := image.NewNRGBA(r)
		return canvas{m, m.Pix, m.Stride, 4}
	case kRGBA64:
		m := image.NewRGBA64(r)
		return canvas{m, m.Pix, m.Stride, 8}
	case kNRGBA64:
		m := image.NewNRGBA64(r)
		return canvas{m, m.Pix, m.Stride, 8}
	case kCMYK:
		m := image.NewCMYK(r)
		return canvas{m, m.Pix, m.Stride, 4}
	}
	m := image.NewRGBA(r)
	return canvas{m, m.Pix, m.Stride, 4}
}

type scratch struct {
	z   flate.Inflater
	raw []byte
	src []byte
	row []uint16
}

var scratches = sync.Pool{New: func() any { return new(scratch) }}

func grow(b []byte, n int) []byte {
	if cap(b) < n {
		return make([]byte, n)
	}
	return b[:n]
}

func (f *file) decode(d dir) (image.Image, error) {
	l, err := f.layout(d)
	if err != nil {
		return nil, err
	}
	switch l.comp {
	case compNone, compLZW, compDeflate, compDeflateOld, compPackBits, compJPEG:
	case compCCITT, compG3, compG4:
		if l.bps != 1 || l.spp != 1 {
			return nil, FormatError("fax compression of a color image")
		}
	case compOldJPEG:
		return f.oldJPEG(d, l)
	default:
		return nil, UnsupportedError("compression")
	}
	switch l.predictor {
	case 1:
	case 2:
		if l.bps != 8 && l.bps != 16 && l.bps != 32 {
			return nil, UnsupportedError("predictor for this depth")
		}
	default:
		return nil, UnsupportedError("predictor")
	}
	if l.comp == compJPEG && l.bps != 8 {
		return nil, UnsupportedError("JPEG with other than 8 bits")
	}
	if l.planar && l.comp == compJPEG {
		return nil, UnsupportedError("planar JPEG")
	}
	if l.planar && l.photo == photoYCbCr && l.subH*l.subV != 1 {
		return nil, UnsupportedError("planar subsampled YCbCr")
	}
	planes := 1
	if l.planar {
		planes = l.spp
	}
	blocks := l.across * l.down
	if l.offsets.n < blocks*planes {
		return nil, FormatError("too few strips or tiles")
	}
	// A block is a full copy of its rows in memory, so bound its size, and do
	// not let a tiny file ask for a huge image.
	if raw := l.rowBytes() * l.blockH; raw > maxDecodedBytes/64 || (raw > 1<<26 && raw/4096 > len(f.b)) {
		return nil, FormatError("strip or tile too large for the file")
	}
	if total := int64(l.w) * int64(l.h); total > 1<<26 && total/4096 > int64(len(f.b)) {
		return nil, FormatError("image too large for the file")
	}
	src := make([][]byte, blocks*planes)
	for i := range src {
		off := f.uint(l.offsets, i)
		var n uint64
		if i < l.counts.n {
			n = f.uint(l.counts, i)
		}
		if off >= uint64(len(f.b)) {
			return nil, io.ErrUnexpectedEOF
		}
		rest := f.b[off:]
		if n == 0 {
			if l.counts.n > 0 && blocks > 1 {
				return nil, FormatError("empty strip or tile")
			}
			n = uint64(len(rest))
		}
		src[i] = rest[:min(n, uint64(len(rest)))]
	}

	c := l.canvas()
	var failed atomic.Pointer[error]
	workers := 0
	if l.w*l.h < 1<<16 {
		workers = 1
	}
	groups := blocks
	// Many tiny strips share a goroutine step.
	step := max(1, (1<<16)/max(1, l.blockW*l.blockH*l.spp))
	par.Each((groups+step-1)/step, workers, func(g int) {
		s := scratches.Get().(*scratch)
		defer scratches.Put(s)
		for i := g * step; i < min((g+1)*step, blocks); i++ {
			if failed.Load() != nil {
				return
			}
			if err := l.block(f, s, c, src, i, planes, blocks); err != nil {
				failed.CompareAndSwap(nil, &err)
				return
			}
		}
	})
	if e := failed.Load(); e != nil {
		return nil, *e
	}
	return c.Image, nil
}

// block decodes block i, in all its planes, into c.
func (l *layout) block(f *file, s *scratch, c canvas, src [][]byte, i, planes, blocks int) error {
	bx, by := i%l.across, i/l.across
	x0, y0 := bx*l.blockW, by*l.blockH
	w, h := min(l.blockW, l.w-x0), min(l.blockH, l.h-y0)
	out := c.p[y0*c.stride+x0*c.bpp:]
	if l.comp == compJPEG {
		return l.jpegBlock(src[i], out, c.stride, w, h)
	}
	rb, rows := l.rowBytes(), l.blockRows(by)
	if l.photo == photoYCbCr && !l.planar {
		rb = (l.blockW + l.subH - 1) / l.subH * (l.subH*l.subV + l.spp - 1)
		rows = (rows + l.subV - 1) / l.subV
	}
	size := rb * rows

	// Rows that are stored just as they are kept in memory go straight there.
	if planes == 1 && rb == c.stride && w == l.w && rows == h && l.photo != photoWhiteIsZero && !l.reverseBits &&
		l.bps == 8 && l.photo != photoYCbCr && (l.kind == kGray && l.spp == 1 || l.kind == kPaletted && l.spp == 1 || l.kind == kCMYK && l.spp == 4 || l.alpha && l.spp == 4) {
		if err := l.expand(s, out[:size:size], src[i], rows, rb); err != nil {
			return err
		}
		l.unpredict(out[:size], rb, l.spp, f.order)
		return nil
	}

	s.raw = grow(s.raw, size*planes)
	for p := range planes {
		raw := s.raw[p*size : (p+1)*size]
		b := src[p*blocks+i]
		if l.comp == compNone && planes == 1 && len(b) >= size && l.predictor == 1 && !l.reverseBits {
			l.convert(f, s, b[:size], rb, out, c.stride, w, h)
			return nil
		}
		if err := l.expand(s, raw, b, rows, rb); err != nil {
			return err
		}
		spp := l.spp
		if l.planar {
			spp = 1
		}
		l.unpredict(raw, rb, spp, f.order)
	}
	if planes > 1 {
		l.convertPlanes(f, s, size, rb, out, c.stride, w, h)
		return nil
	}
	l.convert(f, s, s.raw[:size], rb, out, c.stride, w, h)
	return nil
}

var reverseTable = func() (t [256]byte) {
	for i := range t {
		t[i] = bits.Reverse8(uint8(i))
	}
	return
}()

// expand undoes the compression of one block.
func (l *layout) expand(s *scratch, dst, src []byte, rows, rowBytes int) error {
	if l.reverseBits && l.comp != compDeflate && l.comp != compDeflateOld && l.comp != compLZW {
		s.src = grow(s.src, len(src))
		for i, b := range src {
			s.src[i] = reverseTable[b]
		}
		src = s.src
	}
	n := 0
	var err error
	switch l.comp {
	case compNone:
		n = copy(dst, src)
	case compLZW:
		n, err = lzw.DecodeTIFF(dst, src)
	case compDeflate, compDeflateOld:
		if src, err = flate.ZlibHeader(src); err != nil {
			return err
		}
		s.z.Reset(src)
		n, err = s.z.Inflate(dst, 0)
	case compPackBits:
		n, err = unpackBits(dst, src)
	case compCCITT, compG3, compG4:
		clear(dst)
		mode := ccitt.Group4
		switch {
		case l.comp == compCCITT:
			mode = ccitt.RLE
		case l.comp == compG3 && l.t4&1 == 0:
			mode = ccitt.G31D
		case l.comp == compG3:
			mode = ccitt.G32D
		}
		n, err = ccitt.Decode(dst, rowBytes, l.blockW, src, mode)
		n *= rowBytes
	}
	if err != nil && n < len(dst) {
		return err
	}
	if n < len(dst) {
		// Writers disagree on whether the last strip is padded; a block that
		// ends early on a row boundary leaves the rest zero.
		if n == 0 || n%rowBytes != 0 || l.tiled {
			return io.ErrUnexpectedEOF
		}
		clear(dst[n:])
	}
	return nil
}

func unpackBits(dst, src []byte) (int, error) {
	w := 0
	for w < len(dst) {
		if len(src) < 2 {
			return w, io.ErrUnexpectedEOF
		}
		c := int(int8(src[0]))
		switch {
		case c >= 0:
			if len(src) < c+2 {
				w += copy(dst[w:], src[1:])
				return w, io.ErrUnexpectedEOF
			}
			w += copy(dst[w:], src[1:c+2])
			src = src[c+2:]
		case c == -128:
			src = src[1:]
		default:
			n := min(1-c, len(dst)-w)
			v := src[1]
			d := dst[w : w+n]
			for i := range d {
				d[i] = v
			}
			w += n
			src = src[2:]
		}
	}
	return w, nil
}

// unpredict undoes horizontal differencing.
func (l *layout) unpredict(p []byte, rb, spp int, order binary.ByteOrder) {
	if l.predictor != 2 {
		return
	}
	for ; len(p) >= rb && rb > 0; p = p[rb:] {
		row := p[:rb]
		switch l.bps {
		case 8:
			switch spp {
			case 1:
				a := byte(0)
				for i := range row {
					a += row[i]
					row[i] = a
				}
			case 3:
				var a, b, c byte
				for len(row) >= 3 {
					a += row[0]
					b += row[1]
					c += row[2]
					row[0], row[1], row[2] = a, b, c
					row = row[3:]
				}
			case 4:
				// Four independent byte sums in one register.
				var a uint32
				for len(row) >= 4 {
					v := binary.LittleEndian.Uint32(row)
					a = (a&0x7F7F7F7F + v&0x7F7F7F7F) ^ (a^v)&0x80808080
					binary.LittleEndian.PutUint32(row, a)
					row = row[4:]
				}
			default:
				for i := spp; i < len(row); i++ {
					row[i] += row[i-spp]
				}
			}
		case 16:
			for i := 2 * spp; i+2 <= len(row); i += 2 {
				order.PutUint16(row[i:], order.Uint16(row[i:])+order.Uint16(row[i-2*spp:]))
			}
		case 32:
			for i := 4 * spp; i+4 <= len(row); i += 4 {
				order.PutUint32(row[i:], order.Uint32(row[i:])+order.Uint32(row[i-4*spp:]))
			}
		}
	}
}

// convert writes the w by h pixels of a chunky block to out.
func (l *layout) convert(f *file, s *scratch, raw []byte, rb int, out []byte, stride, w, h int) {
	if l.photo == photoYCbCr {
		l.ycbcr(raw, rb, out, stride, w, h)
		return
	}
	for y := range h {
		in, dst := raw[y*rb:(y+1)*rb], out[y*stride:]
		if l.fast(f, in, dst, w) {
			continue
		}
		n := w * l.spp
		if cap(s.row) < n {
			s.row = make([]uint16, n)
		}
		row := s.row[:n]
		l.samples(f, row, in)
		l.store(dst, row, l.spp, w)
	}
}

func (l *layout) convertPlanes(f *file, s *scratch, size, rb int, out []byte, stride, w, h int) {
	if cap(s.row) < w*(l.spp+1) {
		s.row = make([]uint16, w*(l.spp+1))
	}
	row, one := s.row[:w*l.spp], s.row[w*l.spp:w*(l.spp+1)]
	for y := range h {
		for p := range l.spp {
			l.samples(f, one, s.raw[p*size+y*rb:][:rb])
			for x, v := range one {
				row[x*l.spp+p] = v
			}
		}
		if l.photo == photoYCbCr {
			var t [3]byte
			for x := range w {
				t[0], t[1], t[2] = byte(row[x*l.spp]), byte(row[x*l.spp+1]), byte(row[x*l.spp+2])
				l.ycbcr(t[:], 3, out[y*stride+4*x:], stride, 1, 1)
			}
			continue
		}
		l.store(out[y*stride:], row, l.spp, w)
	}
}

// fast handles the common layouts and reports whether it did.
func (l *layout) fast(f *file, in, out []byte, w int) bool {
	switch {
	case l.bps == 8 && l.spp == 1:
		if l.photo == photoWhiteIsZero {
			for x, v := range in[:w] {
				out[x] = ^v
			}
		} else {
			copy(out[:w], in)
		}
	case l.bps == 8 && l.photo == photoRGB && l.spp == 3:
		pix.Expand(out[:4*w], in[:3*w], false)
	case l.bps == 8 && l.spp == 4 && (l.alpha || l.photo == photoCMYK) && l.colors >= 3:
		copy(out[:4*w], in)
	case l.bps == 16 && l.spp == 1 && l.photo == photoBlackIsZero, l.bps == 16 && l.photo == photoRGB && l.spp == 4 && l.alpha:
		if f.order == binary.ByteOrder(binary.BigEndian) {
			copy(out, in[:2*w*l.spp])
			return true
		}
		n := 2 * w * l.spp
		i := 0
		for ; i+8 <= n; i += 8 {
			v := binary.LittleEndian.Uint64(in[i:])
			binary.LittleEndian.PutUint64(out[i:], v>>8&0x00FF00FF00FF00FF|v<<8&0xFF00FF00FF00FF00)
		}
		for ; i < n; i += 2 {
			out[i], out[i+1] = in[i+1], in[i]
		}
	case l.bps == 16 && l.photo == photoRGB && l.spp == 3:
		hi, lo := 0, 1
		if f.order == binary.ByteOrder(binary.LittleEndian) {
			hi, lo = 1, 0
		}
		for ; w > 0; w-- {
			o, i := out[:8:8], in[:6:6]
			o[0], o[1], o[2], o[3], o[4], o[5], o[6], o[7] = i[hi], i[lo], i[2+hi], i[2+lo], i[4+hi], i[4+lo], 0xFF, 0xFF
			out, in = out[8:], in[6:]
		}
	case l.bps == 1 && l.spp == 1:
		on, off := uint64(0xFFFFFFFFFFFFFFFF), uint64(0)
		if l.photo == photoWhiteIsZero {
			on, off = off, on
		} else if l.photo == photoPalette {
			on = 0x0101010101010101
		}
		x := 0
		for ; x+8 <= w; x += 8 {
			m := spread(in[x>>3])
			binary.LittleEndian.PutUint64(out[x:], on&m|off&^m)
		}
		if x < w {
			m := spread(in[x>>3])
			v := on&m | off&^m
			for ; x < w; x++ {
				out[x] = byte(v)
				v >>= 8
			}
		}
	default:
		return false
	}
	return true
}

// spread turns the bits of b, most significant first, into bytes of 0 or 255.
func spread(b byte) uint64 {
	v := uint64(b) * 0x0101010101010101 & 0x0102040810204080
	return (v + 0x7F7F7F7F7F7F7F7F | v) >> 7 & 0x0101010101010101 * 255
}

// samples unpacks one row. Depths above 16 keep their high bits.
func (l *layout) samples(f *file, dst []uint16, in []byte) {
	switch l.bps {
	case 8:
		for i := range dst {
			dst[i] = uint16(in[i])
		}
	case 16:
		for i := range dst {
			dst[i] = f.order.Uint16(in[2*i:])
		}
	case 32:
		for i := range dst {
			dst[i] = uint16(f.order.Uint32(in[4*i:]) >> 16)
		}
	case 24:
		lo := 0
		if f.order == binary.ByteOrder(binary.LittleEndian) {
			lo = 1
		}
		for i := range dst {
			dst[i] = f.order.Uint16(in[3*i+lo:])
		}
	default:
		// Packed most significant bit first whatever the byte order.
		var acc uint64
		n, p := 0, 0
		for i := range dst {
			for n < l.bps {
				acc = acc<<8 | uint64(in[p])
				p++
				n += 8
			}
			n -= l.bps
			v := acc >> n & (1<<l.bps - 1)
			if l.bps > 16 {
				v >>= l.bps - 16
			}
			dst[i] = uint16(v)
		}
	}
}

// store writes one row of samples as pixels, scaling them to 8 or 16 bits.
func (l *layout) store(out []byte, row []uint16, spp, w int) {
	depth := min(l.bps, 16)
	peak := uint32(1)<<depth - 1
	switch l.kind {
	case kPaletted:
		for x := range w {
			out[x] = byte(row[x*spp])
		}
		return
	case kGray, kRGBA, kNRGBA, kCMYK:
		scale := func(v uint16) byte { return byte((uint32(v)*255 + peak/2) / peak) }
		switch depth {
		case 8:
			scale = func(v uint16) byte { return byte(v) }
		case 16:
			scale = func(v uint16) byte { return byte(v >> 8) }
		}
		for x := range w {
			p := row[x*spp : (x+1)*spp]
			switch {
			case l.kind == kGray:
				out[x] = l.gray8(scale(p[0]))
			case l.kind == kCMYK:
				for i := range 4 {
					out[4*x+i] = scale(p[i])
				}
			default:
				o := out[4*x : 4*x+4]
				if l.colors == 1 {
					v := l.gray8(scale(p[0]))
					o[0], o[1], o[2] = v, v, v
				} else {
					o[0], o[1], o[2] = scale(p[0]), scale(p[1]), scale(p[2])
				}
				o[3] = 0xFF
				if l.alpha {
					o[3] = scale(p[l.colors])
				}
			}
		}
		return
	}
	put := func(o []byte, v uint16) {
		if depth < 16 {
			v = uint16((uint32(v)*0xFFFF + peak/2) / peak)
		}
		o[0], o[1] = byte(v>>8), byte(v)
	}
	inv := uint16(0)
	if l.photo == photoWhiteIsZero {
		inv = uint16(peak)
	}
	for x := range w {
		p := row[x*spp : (x+1)*spp]
		if l.kind == kGray16 {
			put(out[2*x:], p[0]^inv)
			continue
		}
		o := out[8*x : 8*x+8]
		switch {
		case l.photo == photoPalette:
			c := l.pal64[p[0]]
			depth = 16
			put(o, c.R)
			put(o[2:], c.G)
			put(o[4:], c.B)
		case l.colors == 1:
			for i := range 3 {
				put(o[2*i:], p[0]^inv)
			}
		default:
			for i := range 3 {
				put(o[2*i:], p[i])
			}
		}
		o[6], o[7] = 0xFF, 0xFF
		if l.alpha {
			put(o[6:], p[l.colors])
		}
	}
}

func (l *layout) gray8(v byte) byte {
	if l.photo == photoWhiteIsZero {
		return ^v
	}
	return v
}

// ycbcr converts uncompressed YCbCr, whose units hold subH by subV luma
// samples and then one sample of each chroma, to RGBA.
func (l *layout) ycbcr(raw []byte, rb int, out []byte, stride, w, h int) {
	unit := l.subH*l.subV + l.spp - 1
	kr, kg, kb := l.coeffs[0], l.coeffs[1], l.coeffs[2]
	r := l.refBW
	level := func(v byte, lo, hi, full float64) float64 {
		if hi == lo {
			return 0
		}
		return (float64(v) - lo) * full / (hi - lo)
	}
	clip := func(v float64) byte { return byte(min(max(v+0.5, 0), 255)) }
	for y := range h {
		row := raw[y/l.subV*rb:]
		for x := range w {
			u := row[x/l.subH*unit:][:l.subH*l.subV+2] // extra samples may follow
			yy := level(u[y%l.subV*l.subH+x%l.subH], r[0], r[1], 255)
			cb := level(u[l.subH*l.subV], r[2], r[3], 127)
			cr := level(u[l.subH*l.subV+1], r[4], r[5], 127)
			rr := yy + cr*(2-2*kr)
			bb := yy + cb*(2-2*kb)
			gg := (yy - kr*rr - kb*bb) / kg
			o := out[y*stride+4*x:][:4]
			o[0], o[1], o[2], o[3] = clip(rr), clip(gg), clip(bb), 0xFF
		}
	}
}

// adobeRGB is an APP14 segment stating that components are stored as they
// are, without a color transform.
var adobeRGB = []byte("\xff\xee\x00\x0eAdobe\x00\x64\x00\x00\x00\x00\x00")

func (l *layout) jpegBlock(src, out []byte, stride, w, h int) error {
	if len(src) < 4 || src[0] != 0xFF || src[1] != 0xD8 {
		return FormatError("bad JPEG strip")
	}
	var b bytes.Buffer
	b.Grow(len(src) + len(l.tables) + len(adobeRGB))
	b.Write(src[:2])
	if l.photo == photoRGB && !bytes.Contains(src[:min(len(src), 64)], []byte("Adobe")) {
		b.Write(adobeRGB)
	}
	if t := l.tables; len(t) > 4 && t[0] == 0xFF && t[1] == 0xD8 {
		b.Write(bytes.TrimSuffix(t[2:], []byte{0xFF, 0xD9}))
	}
	b.Write(src[2:])
	m, err := jpeg.DecodeBytes(b.Bytes())
	if err != nil {
		return err
	}
	return l.place(m, out, stride, w, h)
}

// place copies a decoded JPEG into the canvas.
func (l *layout) place(m image.Image, out []byte, stride, w, h int) error {
	size := m.Bounds().Size()
	if size.X < w || size.Y < h {
		return FormatError("JPEG smaller than its strip")
	}
	for y := range h {
		o := out[y*stride:]
		switch m := m.(type) {
		case *image.Gray:
			in := m.Pix[y*m.Stride:][:w]
			switch l.kind {
			case kGray:
				copy(o, in)
				if l.photo == photoWhiteIsZero {
					for x := range in {
						o[x] = ^o[x]
					}
				}
			case kPaletted:
				copy(o, in)
			default:
				return FormatError("JPEG component count")
			}
		case *image.YCbCr:
			if l.kind != kRGBA {
				return FormatError("JPEG component count")
			}
			for x := range w {
				ci := m.COffset(x, y)
				r, g, b := color.YCbCrToRGB(m.Y[y*m.YStride+x], m.Cb[ci], m.Cr[ci])
				p := o[4*x : 4*x+4]
				p[0], p[1], p[2], p[3] = r, g, b, 0xFF
			}
		case *image.RGBA:
			if l.kind != kRGBA {
				return FormatError("JPEG component count")
			}
			copy(o[:4*w], m.Pix[y*m.Stride:])
		case *image.CMYK:
			if l.kind != kCMYK {
				return FormatError("JPEG component count")
			}
			copy(o[:4*w], m.Pix[y*m.Stride:])
		default:
			return UnsupportedError("JPEG color type")
		}
	}
	return nil
}

// oldJPEG handles the obsolete compression 6 in the case where the file holds
// one ordinary JPEG stream.
func (f *file) oldJPEG(d dir, l *layout) (image.Image, error) {
	off := f.first(d, tagJPEGOffset, 0)
	if off == 0 && l.offsets.n == 1 {
		off = int(f.uint(l.offsets, 0))
	}
	if off <= 0 || off+4 > len(f.b) || f.b[off] != 0xFF || f.b[off+1] != 0xD8 {
		return nil, UnsupportedError("old-style JPEG")
	}
	if n := f.first(d, tagJPEGLength, 0); n > 0 && off+n <= len(f.b) {
		if m, err := jpeg.DecodeBytes(f.b[off : off+n]); err == nil {
			return m, nil
		}
	}
	m, err := jpeg.DecodeBytes(f.b[off:])
	if err != nil {
		return nil, UnsupportedError("old-style JPEG")
	}
	return m, nil
}
