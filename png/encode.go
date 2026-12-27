package png

import (
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"io"
	"sync"

	"github.com/notnil/img/internal/flate"
	"github.com/notnil/img/internal/par"
)

// Level trades encoding speed for file size.
type Level int

const (
	// Default filters adaptively and searches hash chains lazily.
	Default Level = iota
	// Fast filters adaptively and probes a single match candidate.
	Fast
	// Best searches long hash chains.
	Best
	// Store writes uncompressed data.
	Store
)

// Options configures Encode. The zero value, or a nil pointer, selects the
// defaults.
type Options struct {
	Level Level
	// Workers bounds the number of goroutines; 0 means GOMAXPROCS. The
	// output does not depend on it.
	Workers int
}

// minRowsWork is the number of filtered bytes worth handing to a goroutine.
const minWork = 128 << 10

type source struct {
	w, h   int
	depth  int
	ct     int
	pal    color.Palette
	rowLen int // packed bytes in a row, without the filter byte
	// direct, when set, holds rows that already have the PNG layout.
	direct []byte
	stride int
	// fill writes row y into dst otherwise.
	fill func(dst []byte, y int)
}

var scratch = sync.Pool{New: func() any { return new([]byte) }}

func getScratch(n int) *[]byte {
	p := scratch.Get().(*[]byte)
	if cap(*p) < n {
		*p = make([]byte, n)
	}
	*p = (*p)[:n]
	return p
}

// Encode writes m to w in PNG format. Alpha is dropped when m reports itself
// opaque.
func Encode(w io.Writer, m image.Image, o *Options) error {
	var opt Options
	if o != nil {
		opt = *o
	}
	b := m.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 || uint64(b.Dx()) > 1<<31-1 || uint64(b.Dy()) > 1<<31-1 {
		return FormatError("bad dimensions")
	}
	src, err := newSource(m)
	if err != nil {
		return err
	}

	filtered := getScratch((src.rowLen + 1) * src.h)
	defer scratch.Put(filtered)
	src.filter(*filtered, opt)

	head := make([]byte, 0, 1200)
	head = append(head, signature...)
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[:], uint32(src.w))
	binary.BigEndian.PutUint32(ihdr[4:], uint32(src.h))
	ihdr[8], ihdr[9] = byte(src.depth), byte(src.ct)
	head = appendChunk(head, "IHDR", ihdr[:])
	if src.ct == ctPalette {
		head = appendPalette(head, src.pal)
	}
	if _, err := w.Write(head); err != nil {
		return err
	}

	level := flate.Default
	switch opt.Level {
	case Fast:
		level = flate.Fast
	case Best:
		level = flate.Best
	case Store:
		level = flate.Store
	}
	out := scratch.Get().(*[]byte)
	defer scratch.Put(out)
	*out = append((*out)[:0], "\x00\x00\x00\x00IDAT"...)
	*out = flate.Compress(*out, *filtered, level, opt.Workers)
	if len(*out)-8 <= 1<<31-1 {
		binary.BigEndian.PutUint32(*out, uint32(len(*out)-8))
		*out = binary.BigEndian.AppendUint32(*out, crc32.ChecksumIEEE((*out)[4:]))
		*out = append(*out, "\x00\x00\x00\x00IEND\xaeB`\x82"...)
		_, err = w.Write(*out)
		return err
	}
	// Gigantic images need several IDAT chunks.
	for rest := (*out)[8:]; len(rest) > 0; {
		n := min(len(rest), 1<<30)
		if _, err := w.Write(appendChunk(nil, "IDAT", rest[:n])); err != nil {
			return err
		}
		rest = rest[n:]
	}
	_, err = w.Write(appendChunk(nil, "IEND", nil))
	return err
}

func appendChunk(dst []byte, typ string, body []byte) []byte {
	dst = binary.BigEndian.AppendUint32(dst, uint32(len(body)))
	at := len(dst)
	dst = append(dst, typ...)
	dst = append(dst, body...)
	return binary.BigEndian.AppendUint32(dst, crc32.ChecksumIEEE(dst[at:]))
}

func appendPalette(dst []byte, pal color.Palette) []byte {
	var rgb [768]byte
	var a [256]byte
	last := -1
	for i, c := range pal {
		n := color.NRGBAModel.Convert(c).(color.NRGBA)
		rgb[3*i], rgb[3*i+1], rgb[3*i+2], a[i] = n.R, n.G, n.B, n.A
		if n.A != 0xff {
			last = i
		}
	}
	dst = appendChunk(dst, "PLTE", rgb[:3*len(pal)])
	if last >= 0 {
		dst = appendChunk(dst, "tRNS", a[:last+1])
	}
	return dst
}

func opaque(m image.Image) bool {
	o, ok := m.(interface{ Opaque() bool })
	return ok && o.Opaque()
}

func newSource(m image.Image) (*source, error) {
	b := m.Bounds()
	s := &source{w: b.Dx(), h: b.Dy(), depth: 8}
	x0, y0 := b.Min.X, b.Min.Y
	w := s.w
	switch m := m.(type) {
	case *image.Gray:
		s.ct = ctGray
		s.direct, s.stride = m.Pix[m.PixOffset(x0, y0):], m.Stride
	case *image.Gray16:
		s.ct, s.depth = ctGray, 16
		s.direct, s.stride = m.Pix[m.PixOffset(x0, y0):], m.Stride
	case *image.NRGBA:
		pix := m.Pix[m.PixOffset(x0, y0):]
		if m.Opaque() {
			s.ct = ctRGB
			s.fill = func(dst []byte, y int) { packRGB(dst, pix[y*m.Stride:][:4*w]) }
		} else {
			s.ct = ctRGBA
			s.direct, s.stride = pix, m.Stride
		}
	case *image.RGBA:
		pix := m.Pix[m.PixOffset(x0, y0):]
		if m.Opaque() {
			s.ct = ctRGB
			s.fill = func(dst []byte, y int) { packRGB(dst, pix[y*m.Stride:][:4*w]) }
		} else {
			s.ct = ctRGBA
			s.fill = func(dst []byte, y int) { unpremultiply(dst, pix[y*m.Stride:][:4*w]) }
		}
	case *image.NRGBA64:
		pix := m.Pix[m.PixOffset(x0, y0):]
		s.depth = 16
		if m.Opaque() {
			s.ct = ctRGB
			s.fill = func(dst []byte, y int) { packRGB16(dst, pix[y*m.Stride:][:8*w]) }
		} else {
			s.ct = ctRGBA
			s.direct, s.stride = pix, m.Stride
		}
	case *image.Paletted:
		if len(m.Palette) == 0 || len(m.Palette) > 256 {
			return nil, FormatError("bad palette length")
		}
		s.ct, s.pal = ctPalette, m.Palette
		pix := m.Pix[m.PixOffset(x0, y0):]
		switch n := len(m.Palette); {
		case n <= 2:
			s.depth = 1
		case n <= 4:
			s.depth = 2
		case n <= 16:
			s.depth = 4
		}
		if s.depth == 8 {
			s.direct, s.stride = pix, m.Stride
		} else {
			s.fill = func(dst []byte, y int) { packBits(dst, pix[y*m.Stride:][:w], s.depth) }
		}
	case *image.YCbCr:
		s.ct = ctRGB
		s.fill = func(dst []byte, y int) {
			for x := range w {
				yi, ci := m.YOffset(x0+x, y0+y), m.COffset(x0+x, y0+y)
				r, g, b := color.YCbCrToRGB(m.Y[yi], m.Cb[ci], m.Cr[ci])
				dst[3*x], dst[3*x+1], dst[3*x+2] = r, g, b
			}
		}
	default:
		return s.generic(m), nil
	}
	s.rowLen = (w*s.channels()*s.depth + 7) / 8
	return s, nil
}

func (s *source) channels() int { return (&header{ct: s.ct}).channels() }

func (s *source) generic(m image.Image) *source {
	b := m.Bounds()
	wide := false
	switch m.ColorModel() {
	case color.RGBA64Model, color.NRGBA64Model, color.Gray16Model, color.Alpha16Model:
		wide = true
		s.depth = 16
	}
	s.ct = ctRGBA
	n := 4
	if opaque(m) {
		s.ct = ctRGB
		n = 3
	}
	s.rowLen = s.w * n * s.depth / 8
	s.fill = func(dst []byte, y int) {
		for x := range s.w {
			c := color.NRGBA64Model.Convert(m.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA64)
			v := [4]uint16{c.R, c.G, c.B, c.A}
			for k := range n {
				if wide {
					binary.BigEndian.PutUint16(dst[2*(n*x+k):], v[k])
				} else {
					dst[n*x+k] = byte(v[k] >> 8)
				}
			}
		}
	}
	if !wide {
		s.fill = func(dst []byte, y int) {
			for x := range s.w {
				c := color.NRGBAModel.Convert(m.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
				v := [4]uint8{c.R, c.G, c.B, c.A}
				copy(dst[n*x:n*x+n], v[:n])
			}
		}
	}
	return s
}

func packRGBScalar(dst, src []byte) {
	n := len(src) / 4
	for i := range n {
		s, d := src[4*i:4*i+4], dst[3*i:3*i+3]
		d[0], d[1], d[2] = s[0], s[1], s[2]
	}
}

func packRGB16(dst, src []byte) {
	for i := range len(src) / 8 {
		copy(dst[6*i:6*i+6], src[8*i:])
	}
}

func unpremultiply(dst, src []byte) {
	for i := 0; i+4 <= len(src); i += 4 {
		s, d := src[i:i+4], dst[i:i+4]
		switch a := uint32(s[3]); a {
		case 0:
			d[0], d[1], d[2], d[3] = 0, 0, 0, 0
		case 255:
			d[0], d[1], d[2], d[3] = s[0], s[1], s[2], 255
		default:
			// Matches color.NRGBAModel for valid premultiplied input.
			a16 := a * 0x101
			for k := range 3 {
				d[k] = byte(min(uint32(s[k])*0x101, a16) * 0xffff / a16 >> 8)
			}
			d[3] = s[3]
		}
	}
}

func packBits(dst, src []byte, depth int) {
	clear(dst)
	per := 8 / depth
	for i, v := range src {
		dst[i/per] |= v << (8 - depth - i%per*depth)
	}
}

// filter writes all filtered rows, each led by its filter type, to out.
func (s *source) filter(out []byte, opt Options) {
	bpp := max(1, s.channels()*s.depth/8)
	stride := s.rowLen + 1
	adaptive := opt.Level != Store && s.ct != ctPalette && s.depth >= 8
	par.Rows(s.h, max(1, minWork/stride), opt.Workers, func(lo, hi int) {
		var buf *[]byte
		n := s.rowLen
		buf = getScratch(4 * n)
		defer scratch.Put(buf)
		prev, cur := (*buf)[:n:n], (*buf)[n:2*n:2*n]
		best, trial := (*buf)[2*n:3*n:3*n], (*buf)[3*n:4*n:4*n]
		row := func(dst []byte, y int) []byte {
			if s.direct != nil {
				return s.direct[y*s.stride:][:n]
			}
			s.fill(dst, y)
			return dst
		}
		if lo > 0 {
			prev = row(prev, lo-1)
		} else {
			clear(prev)
		}
		for y := lo; y < hi; y++ {
			cur = row(cur, y)
			dst := out[y*stride:][:stride]
			if !adaptive {
				dst[0] = ftNone
				copy(dst[1:], cur)
			} else {
				ft := s.choose(best, trial, cur, prev, bpp, opt.Level, dst[1:])
				dst[0] = ft
			}
			if s.direct != nil {
				prev = cur
			} else {
				prev, cur = cur, prev
			}
		}
	})
}

// choose filters cur into dst with the filter whose residuals have the
// smallest total magnitude.
func (s *source) choose(best, trial, cur, prev []byte, bpp int, level Level, dst []byte) byte {
	order := [...]byte{ftPaeth, ftSub, ftUp, ftAverage, ftNone}
	filters := order[:]
	if level == Fast {
		filters = order[:3]
	}
	ft := filters[0]
	sum := filterRow(ft, best, cur, prev, bpp)
	for _, f := range filters[1:] {
		if t := filterRow(f, trial, cur, prev, bpp); t < sum || (t == sum && f == ftNone) {
			sum, ft = t, f
			best, trial = trial, best
		}
	}
	copy(dst, best)
	return ft
}
