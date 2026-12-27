package png

import (
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"io"
	"runtime"
	"sync"

	"github.com/notnil/img/internal/flate"
	"github.com/notnil/img/internal/input"
)

const (
	history = 32 << 10
	segment = 256 << 10 // decompressed bytes handled per step
	// Above this many filtered bytes inflating and unfiltering run
	// concurrently.
	pipelineMin = 768 << 10
	slack       = 512 // room for the inflater's fast path
)

type decoder struct {
	header
	pal     color.Palette
	trns    []byte
	hasTRNS bool
	tr      [3]uint16
	idat    []byte
	sink    rowSink
}

// Decode reads a PNG image from r.
func Decode(r io.Reader) (image.Image, error) {
	data, release, err := input.ReadAll(r)
	if err != nil {
		return nil, err
	}
	defer release()
	return DecodeBytes(data)
}

// DecodeBytes decodes a PNG image held in memory. The result does not alias
// data.
func DecodeBytes(data []byte) (image.Image, error) {
	var d decoder
	if err := d.parse(data); err != nil {
		return nil, err
	}
	return d.pixels()
}

func (d *decoder) parse(data []byte) error {
	if len(data) < 8 {
		return io.ErrUnexpectedEOF
	}
	if string(data[:8]) != signature {
		return FormatError("not a PNG file")
	}
	p := data[8:]
	seen, seenIDAT, doneIDAT, joined := false, false, false, false
	for {
		if len(p) < 12 {
			return io.ErrUnexpectedEOF
		}
		n := int(binary.BigEndian.Uint32(p))
		if n > 1<<31-1 {
			return FormatError("bad chunk length")
		}
		if n > len(p)-12 {
			return io.ErrUnexpectedEOF
		}
		typ, body := string(p[4:8]), p[8:8+n:8+n]
		if crc32.ChecksumIEEE(p[4:8+n]) != binary.BigEndian.Uint32(p[8+n:]) {
			return errChecksum
		}
		p = p[12+n:]
		if (typ == "IHDR") == seen {
			return FormatError("chunk out of order")
		}
		if seenIDAT && typ != "IDAT" {
			doneIDAT = true
		}
		var err error
		switch typ {
		case "IHDR":
			seen = true
			if d.header, err = parseHeader(body); err != nil {
				return err
			}
		case "PLTE":
			if seenIDAT || d.pal != nil || d.hasTRNS {
				return FormatError("PLTE out of order")
			}
			switch d.ct {
			case ctPalette:
				if d.pal, err = parsePalette(body, d.depth); err != nil {
					return err
				}
			case ctGray, ctGrayAlpha:
				return FormatError("unexpected PLTE")
			}
		case "tRNS":
			if seenIDAT || d.hasTRNS {
				return FormatError("tRNS out of order")
			}
			switch d.ct {
			case ctPalette:
				if d.pal == nil {
					return FormatError("tRNS before PLTE")
				}
				if err := applyTRNS(d.pal, body); err != nil {
					return err
				}
			case ctGray, ctRGB:
				if n != 2*d.channels() {
					return FormatError("bad tRNS length")
				}
				for i := range d.channels() {
					d.tr[i] = binary.BigEndian.Uint16(body[2*i:])
				}
			default:
				return FormatError("unexpected tRNS")
			}
			d.hasTRNS = true
		case "IDAT":
			if doneIDAT {
				return FormatError("IDAT not consecutive")
			}
			if !seenIDAT {
				seenIDAT = true
				d.idat = body
			} else if n > 0 {
				if !joined {
					joined = true
					d.idat = append(make([]byte, 0, len(d.idat)+n+len(p)), d.idat...)
				}
				d.idat = append(d.idat, body...)
			}
		case "IEND":
			if !seenIDAT {
				return FormatError("missing IDAT")
			}
			if d.ct == ctPalette && d.pal == nil {
				return FormatError("missing PLTE")
			}
			return nil
		default:
			if typ[0]&0x20 == 0 {
				return FormatError("unknown critical chunk")
			}
		}
	}
}

func (d *decoder) pixels() (image.Image, error) {
	bpp := d.channels() * d.depth
	passes := []pass{{0, 0, 1, 1, d.w, d.h}}
	if d.interlaced {
		passes = adam7(d.w, d.h)
	}
	total := 0
	for _, p := range passes {
		total += ((p.w*bpp+7)/8 + 1) * p.h
	}
	payload, err := flate.ZlibHeader(d.idat)
	if err != nil {
		return nil, FormatError("bad zlib header")
	}
	// DEFLATE cannot expand by more than 1032:1, so refuse to allocate an
	// image that the data cannot possibly fill.
	if total/1032 > len(payload) {
		return nil, io.ErrUnexpectedEOF
	}
	img := d.sink.init(d, passes)
	if err := d.run(payload, total); err != nil {
		return nil, err
	}
	if p, ok := img.(*image.Paletted); ok {
		padPalette(p)
	}
	return img, nil
}

// padPalette extends the palette with opaque black so that every index that
// occurs is valid, as the PNG specification recommends.
func padPalette(m *image.Paletted) {
	n := len(m.Palette)
	if n == 256 {
		return
	}
	top := byte(0)
	for _, v := range m.Pix {
		top = max(top, v)
	}
	for ; n <= int(top); n++ {
		m.Palette = append(m.Palette, color.RGBA{A: 0xff})
	}
}

type pass struct{ x0, y0, dx, dy, w, h int }

func adam7(w, h int) []pass {
	var out []pass
	for _, p := range [7][4]int{{0, 0, 8, 8}, {4, 0, 8, 8}, {0, 4, 4, 8}, {2, 0, 4, 4}, {0, 2, 2, 4}, {1, 0, 2, 2}, {0, 1, 1, 2}} {
		pw := (w - p[0] + p[2] - 1) / p[2]
		ph := (h - p[1] + p[3] - 1) / p[3]
		if pw > 0 && ph > 0 {
			out = append(out, pass{p[0], p[1], p[2], p[3], pw, ph})
		}
	}
	return out
}

var segments = sync.Pool{New: func() any { return new([history + segment + slack]byte) }}
var inflaters = sync.Pool{New: func() any { return new(flate.Inflater) }}

type span struct {
	buf    *[history + segment + slack]byte
	lo, hi int
}

// run inflates payload, which must expand to exactly total bytes, and feeds
// the result to the sink.
func (d *decoder) run(payload []byte, total int) error {
	z := inflaters.Get().(*flate.Inflater)
	defer inflaters.Put(z)
	z.Reset(payload)

	sum := uint32(1)
	var sinkErr error
	consume := func(s span) {
		if sinkErr == nil {
			b := s.buf[s.lo:s.hi]
			sum = flate.Adler32(sum, b)
			sinkErr = d.sink.write(b)
		}
		segments.Put(s.buf)
	}
	emit, finish := consume, func() {}
	if total >= pipelineMin && runtime.GOMAXPROCS(0) > 1 {
		ch := make(chan span, 3)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for s := range ch {
				consume(s)
			}
		}()
		emit = func(s span) { ch <- s }
		finish = func() { close(ch); <-done }
	}

	cur := segments.Get().(*[history + segment + slack]byte)
	w, n := 0, 0
	var err error
	for {
		lo := w
		// Leave slack only at the end so that a full segment is typical.
		w, err = z.Inflate(cur[:], w)
		n += w - lo
		if n > total {
			w -= n - total
			err = FormatError("too much pixel data")
		}
		if err != nil || z.Done() {
			emit(span{cur, lo, w})
			break
		}
		next := segments.Get().(*[history + segment + slack]byte)
		keep := min(w, history)
		copy(next[:keep], cur[w-keep:w])
		emit(span{cur, lo, w})
		cur, w = next, keep
	}
	finish()
	if sinkErr != nil {
		return sinkErr
	}
	if err != nil {
		if err == flate.ErrShort {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	if n < total {
		return FormatError("not enough pixel data")
	}
	tail := z.Tail()
	if len(tail) < 4 {
		return io.ErrUnexpectedEOF
	}
	if binary.BigEndian.Uint32(tail) != sum {
		return errChecksum
	}
	return nil
}

// rowSink reassembles rows from inflated spans, reverses the filters and
// stores the pixels.
type rowSink struct {
	d       *decoder
	passes  []pass
	cur     pass
	y       int
	rowLen  int // including the filter byte
	bpp     int // filter distance in bytes
	carry   []byte
	carried int

	pix    []byte
	stride int
	img    image.Image
	mode   int
	prev   []byte // previous row: raw, or a row of pix in the direct modes
	zero   []byte
}

const (
	modeDirect  = iota // stored bytes equal PNG bytes
	modeRGB            // 8-bit RGB expanded to RGBA while unfiltering
	modeConvert        // unfilter in place, then convert
)

func (s *rowSink) init(d *decoder, passes []pass) image.Image {
	s.d, s.passes = d, passes
	s.bpp = max(1, d.channels()*d.depth/8)
	r := image.Rect(0, 0, d.w, d.h)
	s.mode = modeConvert
	switch d.model(d.hasTRNS && d.ct != ctPalette, d.pal) {
	case color.GrayModel:
		m := image.NewGray(r)
		s.img, s.pix, s.stride = m, m.Pix, m.Stride
		if d.depth == 8 {
			s.mode = modeDirect
		}
	case color.Gray16Model:
		m := image.NewGray16(r)
		s.img, s.pix, s.stride = m, m.Pix, m.Stride
		s.mode = modeDirect
	case color.RGBAModel:
		m := image.NewRGBA(r)
		s.img, s.pix, s.stride = m, m.Pix, m.Stride
		s.mode = modeRGB
	case color.RGBA64Model:
		m := image.NewRGBA64(r)
		s.img, s.pix, s.stride = m, m.Pix, m.Stride
	case color.NRGBAModel:
		m := image.NewNRGBA(r)
		s.img, s.pix, s.stride = m, m.Pix, m.Stride
		if d.ct == ctRGBA {
			s.mode = modeDirect
		}
	case color.NRGBA64Model:
		m := image.NewNRGBA64(r)
		s.img, s.pix, s.stride = m, m.Pix, m.Stride
		if d.ct == ctRGBA {
			s.mode = modeDirect
		}
	default:
		m := image.NewPaletted(r, d.pal)
		s.img, s.pix, s.stride = m, m.Pix, m.Stride
		if d.depth == 8 {
			s.mode = modeDirect
		}
	}
	if len(passes) > 1 || d.interlaced {
		s.mode = modeConvert
	}
	s.next()
	return s.img
}

func (s *rowSink) next() {
	s.cur, s.passes = s.passes[0], s.passes[1:]
	s.y = 0
	s.rowLen = (s.cur.w*s.d.channels()*s.d.depth+7)/8 + 1
	if s.mode == modeConvert {
		if cap(s.carry) < 2*s.rowLen+16 {
			s.carry = make([]byte, 2*s.rowLen+16)
			s.zero = make([]byte, s.rowLen)
		}
		clear(s.zero[:s.rowLen-1])
		s.prev = s.zero[:s.rowLen-1]
	} else {
		s.carry = make([]byte, s.rowLen+16)
		s.zero = make([]byte, s.stride)
		s.prev = s.zero
	}
}

func (s *rowSink) write(b []byte) error {
	for len(b) > 0 {
		if s.y == s.cur.h {
			if len(s.passes) == 0 {
				return FormatError("too much pixel data")
			}
			s.next()
		}
		if s.carried > 0 || len(b) < s.rowLen {
			n := copy(s.carry[s.carried:s.rowLen], b)
			s.carried += n
			b = b[n:]
			if s.carried < s.rowLen {
				return nil
			}
			s.carried = 0
			if err := s.row(s.carry[:s.rowLen]); err != nil {
				return err
			}
			continue
		}
		if err := s.row(b[:s.rowLen]); err != nil {
			return err
		}
		b = b[s.rowLen:]
	}
	return nil
}

func (s *rowSink) row(b []byte) error {
	ft, src := b[0], b[1:]
	if ft > ftPaeth {
		return FormatError("bad filter type")
	}
	y := s.y
	s.y++
	switch s.mode {
	case modeDirect:
		dst := s.pix[y*s.stride:][:len(src)]
		unfilter(ft, dst, src, s.prev[:len(src)], s.bpp)
		s.prev = dst
	case modeRGB:
		dst := s.pix[y*s.stride:][:s.stride]
		unfilterRGB(ft, dst, src, s.prev)
		s.prev = dst
	default:
		unfilter(ft, src, src, s.prev, s.bpp)
		if s.d.interlaced {
			s.scatter(src, y)
		} else {
			s.convert(s.pix[y*s.stride:][:s.stride], src, s.cur.w)
		}
		// src may live in a buffer about to be recycled.
		keep := s.carry[s.rowLen : 2*s.rowLen-1]
		copy(keep, src)
		s.prev = keep
	}
	return nil
}

// convert expands one unfiltered row of n pixels to the output format.
func (s *rowSink) convert(dst, src []byte, n int) {
	d := s.d
	switch d.ct {
	case ctPalette:
		unpack(dst[:n], src, d.depth, 1)
	case ctGray:
		if d.hasTRNS {
			if d.depth == 16 {
				for i := range n {
					hi, lo := src[2*i], src[2*i+1]
					a := byte(0xff)
					if uint16(hi)<<8|uint16(lo) == d.tr[0] {
						a = 0
					}
					copy(dst[8*i:], []byte{hi, lo, hi, lo, hi, lo, a, a})
				}
				return
			}
			g := src
			mul := byte(1)
			if d.depth < 8 {
				g = make([]byte, n)
				unpack(g, src, d.depth, 1)
				mul = byte(255 / (1<<d.depth - 1))
			}
			for i, v := range g[:n] {
				a := byte(0xff)
				if uint16(v) == d.tr[0] {
					a = 0
				}
				v *= mul
				dst[4*i], dst[4*i+1], dst[4*i+2], dst[4*i+3] = v, v, v, a
			}
			return
		}
		switch d.depth {
		case 16:
			copy(dst[:2*n], src)
		case 8:
			copy(dst[:n], src)
		default:
			unpack(dst[:n], src, d.depth, byte(255/(1<<d.depth-1)))
		}
	case ctGrayAlpha:
		if d.depth == 8 {
			for i := range n {
				v, a := src[2*i], src[2*i+1]
				binary.LittleEndian.PutUint32(dst[4*i:], uint32(v)*0x010101|uint32(a)<<24)
			}
			return
		}
		for i := range n {
			p, q := src[4*i:4*i+4], dst[8*i:8*i+8]
			q[0], q[1], q[2], q[3], q[4], q[5], q[6], q[7] = p[0], p[1], p[0], p[1], p[0], p[1], p[2], p[3]
		}
	case ctRGB:
		if d.depth == 8 {
			for i := range n {
				p, q := src[3*i:3*i+3], dst[4*i:4*i+4]
				q[0], q[1], q[2], q[3] = p[0], p[1], p[2], 0xff
				if d.hasTRNS && uint16(p[0]) == d.tr[0] && uint16(p[1]) == d.tr[1] && uint16(p[2]) == d.tr[2] {
					q[3] = 0
				}
			}
			return
		}
		for i := range n {
			p, q := src[6*i:6*i+6], dst[8*i:8*i+8]
			copy(q, p)
			q[6], q[7] = 0xff, 0xff
			if d.hasTRNS && binary.BigEndian.Uint16(p) == d.tr[0] && binary.BigEndian.Uint16(p[2:]) == d.tr[1] && binary.BigEndian.Uint16(p[4:]) == d.tr[2] {
				q[6], q[7] = 0, 0
			}
		}
	case ctRGBA:
		copy(dst, src)
	}
}

// scatter converts an interlaced row and distributes it over the image.
func (s *rowSink) scatter(src []byte, y int) {
	p := s.cur
	bpp := s.stride / s.d.w
	dst := s.pix[(p.y0+y*p.dy)*s.stride:][:s.stride]
	if p.dx == 1 {
		s.convert(dst, src, p.w)
		return
	}
	tmp := make([]byte, p.w*bpp)
	s.convert(tmp, src, p.w)
	for i := range p.w {
		copy(dst[(p.x0+i*p.dx)*bpp:][:bpp], tmp[i*bpp:])
	}
}

func unpack(dst, src []byte, depth int, mul byte) {
	switch depth {
	case 8:
		copy(dst, src)
	case 4:
		for i := range dst {
			dst[i] = src[i>>1] >> (4 &^ (i << 2)) & 15 * mul
		}
	case 2:
		for i := range dst {
			dst[i] = src[i>>2] >> (6 - i&3*2) & 3 * mul
		}
	case 1:
		for i := range dst {
			dst[i] = src[i>>3] >> (7 - i&7) & 1 * mul
		}
	}
}
