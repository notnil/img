// Package bmp implements the Windows and OS/2 bitmap formats.
//
// It reads 1, 2, 4, 8, 16, 24 and 32 bits per pixel, bit fields, and RLE4 and
// RLE8 compression, in either row order. It writes 8, 24 and 32 bits.
package bmp

import (
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"io"
	"math"
	"math/bits"
	"sync"

	"github.com/notnil/img/internal/input"
	"github.com/notnil/img/internal/par"
	"github.com/notnil/img/internal/pix"
)

// FormatError reports that the input is not a valid BMP.
type FormatError string

func (e FormatError) Error() string { return "bmp: invalid format: " + string(e) }

// UnsupportedError reports a valid but unimplemented BMP feature.
type UnsupportedError string

func (e UnsupportedError) Error() string { return "bmp: unsupported feature: " + string(e) }

func init() {
	image.RegisterFormat("bmp", "BM????\x00\x00\x00\x00", Decode, DecodeConfig)
}

const (
	biRGB       = 0
	biRLE8      = 1
	biRLE4      = 2
	biBitfields = 3
	biAlphaBits = 6

	fileHeader = 14
	maxHeader  = fileHeader + 124 + 16 + 256*4
	minWork    = 1 << 18
)

type header struct {
	w, h    int
	topDown bool
	bpp     int
	comp    uint32
	mask    [4]uint32 // red, green, blue, alpha
	pal     color.Palette
	offset  int
}

func u16(b []byte) uint32 { return uint32(binary.LittleEndian.Uint16(b)) }
func u32(b []byte) uint32 { return binary.LittleEndian.Uint32(b) }

func parse(b []byte) (h header, err error) {
	if len(b) < fileHeader+12 {
		return h, io.ErrUnexpectedEOF
	}
	if string(b[:2]) != "BM" {
		return h, FormatError("missing magic")
	}
	h.offset = int(u32(b[10:]))
	d := b[fileHeader:]
	size := int(u32(d))
	if size < 12 || size > 1<<16 {
		return h, FormatError("bad header size")
	}
	if size > 124 {
		return h, UnsupportedError("header version")
	}
	if len(d) < size {
		return h, io.ErrUnexpectedEOF
	}
	entry, colors := 4, 0
	var planes uint32
	if size == 12 {
		h.w, h.h = int(u16(d[4:])), int(u16(d[6:]))
		planes, h.bpp = u16(d[8:]), int(u16(d[10:]))
		entry = 3
	} else {
		if size < 16 {
			return h, FormatError("bad header size")
		}
		w, ht := int32(u32(d[4:])), int32(u32(d[8:]))
		if ht < 0 {
			h.topDown = true
			ht = -ht
		}
		if w <= 0 || ht <= 0 {
			return h, FormatError("bad dimensions")
		}
		h.w, h.h = int(w), int(ht)
		planes, h.bpp = u16(d[12:]), int(u16(d[14:]))
		// Short OS/2 2.x headers leave the remaining fields at zero.
		if size >= 20 {
			h.comp = u32(d[16:])
		}
		if size >= 36 {
			if n := u32(d[32:]); n <= 1<<16 {
				colors = int(n)
			} else {
				return h, FormatError("bad palette size")
			}
		}
	}
	if h.w == 0 || h.h == 0 {
		return h, FormatError("bad dimensions")
	}
	if planes != 1 {
		return h, FormatError("bad number of planes")
	}
	switch h.bpp {
	case 1, 2, 4, 8, 16, 24, 32:
	default:
		return h, FormatError("bad bit depth")
	}
	if uint64(h.w)*uint64(h.h) > uint64(^uint(0)>>1)/8 {
		return h, FormatError("bad dimensions")
	}
	at := size
	switch h.comp {
	case biRGB:
		if h.bpp == 16 {
			h.mask = [4]uint32{0x7c00, 0x3e0, 0x1f, 0}
		} else {
			h.mask = [4]uint32{0xff0000, 0xff00, 0xff, 0}
		}
	case biRLE8, biRLE4:
		if h.comp == biRLE8 && h.bpp != 8 || h.comp == biRLE4 && h.bpp != 4 {
			return h, UnsupportedError("compression for this bit depth")
		}
		if h.topDown {
			return h, FormatError("compressed top-down bitmap")
		}
	case biBitfields, biAlphaBits:
		if h.bpp != 16 && h.bpp != 32 {
			return h, UnsupportedError("compression for this bit depth")
		}
		if size < 40 {
			return h, FormatError("bad header size")
		}
		n := 3
		if h.comp == biAlphaBits || size >= 56 {
			n = 4
		}
		m := d[40:]
		if size == 40 {
			at += 4 * n
		}
		if len(m) < 4*n {
			return h, io.ErrUnexpectedEOF
		}
		for i := range n {
			h.mask[i] = u32(m[4*i:])
		}
	default:
		return h, UnsupportedError("compression method")
	}
	if h.bpp <= 8 {
		n := 1 << h.bpp
		if colors == 0 {
			colors = n
		}
		p := d[at:]
		// Some writers leave less room than the header claims.
		avail := len(p) / entry
		if h.offset > fileHeader+at {
			avail = min(avail, (h.offset-fileHeader-at)/entry)
		}
		colors = min(colors, avail)
		if colors == 0 {
			return h, FormatError("missing palette")
		}
		h.pal = make(color.Palette, n)
		for i := range h.pal {
			c := color.RGBA{A: 0xff}
			if i < colors {
				c.B, c.G, c.R = p[i*entry], p[i*entry+1], p[i*entry+2]
			}
			h.pal[i] = c
		}
		at += colors * entry
	}
	if h.offset < fileHeader+size {
		// Known to occur in the wild; the pixels follow the headers.
		h.offset = fileHeader + at
	}
	return h, nil
}

func (h *header) model() color.Model {
	switch {
	case h.bpp <= 8:
		return h.pal
	case h.mask[3] != 0:
		return color.NRGBAModel
	}
	return color.RGBAModel
}

// DecodeConfig returns the colour model and dimensions of a BMP image.
func DecodeConfig(r io.Reader) (image.Config, error) {
	buf := make([]byte, maxHeader)
	n, err := io.ReadFull(r, buf)
	if err != nil && err != io.ErrUnexpectedEOF {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return image.Config{}, err
	}
	h, err := parse(buf[:n])
	if err != nil {
		return image.Config{}, err
	}
	return image.Config{ColorModel: h.model(), Width: h.w, Height: h.h}, nil
}

// Decode reads a BMP image from r. Images with a palette decode to
// *image.Paletted, those with an alpha channel to *image.NRGBA, and all
// others to *image.RGBA.
func Decode(r io.Reader) (image.Image, error) {
	data, release, err := input.ReadAll(r)
	if err != nil {
		return nil, err
	}
	defer release()
	return DecodeBytes(data)
}

// DecodeBytes decodes a BMP image held in memory. The result does not alias
// data.
func DecodeBytes(data []byte) (image.Image, error) {
	h, err := parse(data)
	if err != nil {
		return nil, err
	}
	if h.offset > len(data) {
		return nil, io.ErrUnexpectedEOF
	}
	p := data[h.offset:]
	rect := image.Rect(0, 0, h.w, h.h)
	if h.comp == biRLE8 || h.comp == biRLE4 {
		// Two bytes can skip at most 255 rows, so tiny files cannot justify
		// huge images.
		if h.h/255 > len(p) || int64(h.w)*int64(h.h)/(255*255) > int64(len(p)+1) {
			return nil, io.ErrUnexpectedEOF
		}
		m := image.NewPaletted(rect, h.pal)
		return m, h.rle(m, p)
	}
	stride := (h.w*h.bpp + 31) / 32 * 4
	// The padding of the last row may be missing.
	if len(p) < stride*(h.h-1)+(h.w*h.bpp+7)/8 {
		return nil, io.ErrUnexpectedEOF
	}
	row := func(y int) []byte {
		if !h.topDown {
			y = h.h - 1 - y
		}
		return p[y*stride:][:(h.w*h.bpp+7)/8]
	}
	rows := func(fn func(y int)) {
		par.Rows(h.h, max(1, minWork/h.w), 0, func(lo, hi int) {
			for y := lo; y < hi; y++ {
				fn(y)
			}
		})
	}
	if h.bpp <= 8 {
		m := image.NewPaletted(rect, h.pal)
		rows(func(y int) { unpack(m.Pix[y*m.Stride:][:h.w], row(y), h.bpp) })
		return m, nil
	}
	var out []byte
	var img image.Image
	if h.mask[3] != 0 {
		m := image.NewNRGBA(rect)
		out, img = m.Pix, m
	} else {
		m := image.NewRGBA(rect)
		out, img = m.Pix, m
	}
	switch {
	case h.bpp == 24:
		rows(func(y int) { pix.Expand(out[4*y*h.w:][:4*h.w], row(y), true) })
	case h.bpp == 32 && h.mask == [4]uint32{0xff0000, 0xff00, 0xff, 0xff000000}:
		rows(func(y int) { pix.SwapRB(out[4*y*h.w:][:4*h.w], row(y)) })
	case h.bpp == 32 && h.mask == [4]uint32{0xff0000, 0xff00, 0xff, 0}:
		rows(func(y int) {
			dst := out[4*y*h.w:][:4*h.w]
			pix.SwapRB(dst, row(y))
			pix.SetOpaque(dst)
		})
	default:
		var f [4]field
		for i := range f {
			f[i] = newField(h.mask[i])
		}
		if h.mask[3] == 0 {
			f[3] = field{table: opaqueTable}
		}
		rows(func(y int) {
			src, dst := row(y), out[4*y*h.w:][:4*h.w]
			for x := range h.w {
				var v uint32
				if h.bpp == 16 {
					v = u16(src[2*x:])
				} else {
					v = u32(src[4*x:])
				}
				q := dst[4*x : 4*x+4]
				q[0], q[1], q[2], q[3] = f[0].get(v), f[1].get(v), f[2].get(v), f[3].get(v)
			}
		})
	}
	return img, nil
}

// field extracts one channel, keeping its top eight bits at most.
type field struct {
	mask  uint32
	shift uint
	table *[256]uint8
}

var opaqueTable = func() *[256]uint8 {
	t := new([256]uint8)
	for i := range t {
		t[i] = 0xff
	}
	return t
}()

func newField(m uint32) field {
	t := new([256]uint8)
	if m == 0 {
		return field{table: t}
	}
	lo := bits.TrailingZeros32(m)
	n := bits.Len32(m) - lo
	if n > 8 {
		lo += n - 8
		n = 8
	}
	top := 1<<n - 1
	for i := range t {
		v := min(i, top)
		t[i] = uint8((v*255 + top/2) / top)
	}
	return field{mask: m, shift: uint(lo), table: t}
}

func (f *field) get(v uint32) uint8 { return f.table[uint8((v&f.mask)>>(f.shift&31))] }

func unpack(dst, src []byte, bpp int) {
	switch bpp {
	case 8:
		copy(dst, src)
	case 4:
		for i := range dst {
			dst[i] = src[i>>1] >> (4 &^ (i << 2)) & 15
		}
	case 2:
		for i := range dst {
			dst[i] = src[i>>2] >> (6 - i&3*2) & 3
		}
	case 1:
		for i := range dst {
			dst[i] = src[i>>3] >> (7 - i&7) & 1
		}
	}
}

func (h *header) rle(m *image.Paletted, p []byte) error {
	x, y := 0, h.h-1
	four := h.comp == biRLE4
	put := func(v byte) {
		if x < h.w {
			m.Pix[y*m.Stride+x] = v
		}
		x++
	}
	for {
		if len(p) < 2 {
			return io.ErrUnexpectedEOF
		}
		n, v := int(p[0]), p[1]
		p = p[2:]
		if n > 0 {
			if y < 0 {
				return FormatError("data beyond the last row")
			}
			for i := range n {
				if !four {
					put(v)
				} else {
					put(v >> (4 &^ (i << 2)) & 15)
				}
			}
			continue
		}
		switch v {
		case 0:
			x = 0
			y--
		case 1:
			return nil
		case 2:
			if len(p) < 2 {
				return io.ErrUnexpectedEOF
			}
			x += int(p[0])
			y -= int(p[1])
			p = p[2:]
		default:
			n := int(v)
			size := n
			if four {
				size = (n + 1) / 2
			}
			if len(p) < size {
				return io.ErrUnexpectedEOF
			}
			if y < 0 {
				return FormatError("data beyond the last row")
			}
			for i := range n {
				if !four {
					put(p[i])
				} else {
					put(p[i>>1] >> (4 &^ (i << 2)) & 15)
				}
			}
			p = p[min(len(p), size+size&1):]
		}
		if y < -1 {
			y = -1
		}
	}
}

var bufs = sync.Pool{New: func() any { return new([]byte) }}

// Encode writes m to w. Grey and paletted images are written with 8 bits per
// pixel, opaque ones with 24, and all others with 32 bits including alpha.
func Encode(w io.Writer, m image.Image) error {
	b := m.Bounds()
	width, height := b.Dx(), b.Dy()
	if width <= 0 || height <= 0 || uint64(width)*uint64(height)*4 > 1<<32-1-maxHeader {
		return errors.New("bmp: bad dimensions")
	}
	var pal []byte
	var p []byte
	var stride, bpp int
	switch m := m.(type) {
	case *image.Gray:
		pal = make([]byte, 1024)
		for i := range 256 {
			binary.LittleEndian.PutUint32(pal[4*i:], uint32(i)*0x010101)
		}
		p, stride, bpp = m.Pix[m.PixOffset(b.Min.X, b.Min.Y):], m.Stride, 8
	case *image.Paletted:
		if len(m.Palette) == 0 || len(m.Palette) > 256 {
			return errors.New("bmp: bad palette length")
		}
		opaque := true
		pal = make([]byte, 1024)
		for i, c := range m.Palette {
			n := color.NRGBAModel.Convert(c).(color.NRGBA)
			opaque = opaque && n.A == 0xff
			pal[4*i], pal[4*i+1], pal[4*i+2] = n.B, n.G, n.R
		}
		if opaque {
			p, stride, bpp = m.Pix[m.PixOffset(b.Min.X, b.Min.Y):], m.Stride, 8
		} else {
			pal = nil
		}
	}
	if bpp == 0 {
		var opaque bool
		p, stride, opaque = pix.NRGBA(m)
		bpp = 32
		if opaque {
			bpp = 24
		}
	}
	head := 40
	if bpp == 32 {
		head = 108 // V4, the first to define alpha
	}
	offset := fileHeader + head + len(pal)
	step := (width*bpp + 31) / 32 * 4
	size := offset + step*height
	if uint64(size) > math.MaxUint32 {
		return errors.New("bmp: image too large")
	}
	buf := bufs.Get().(*[]byte)
	defer bufs.Put(buf)
	if cap(*buf) < size {
		*buf = make([]byte, size)
	}
	out := (*buf)[:size]
	le := binary.LittleEndian
	clear(out[:offset])
	copy(out, "BM")
	le.PutUint32(out[2:], uint32(size))
	le.PutUint32(out[10:], uint32(offset))
	d := out[fileHeader:]
	le.PutUint32(d, uint32(head))
	le.PutUint32(d[4:], uint32(width))
	le.PutUint32(d[8:], uint32(height))
	le.PutUint16(d[12:], 1)
	le.PutUint16(d[14:], uint16(bpp))
	le.PutUint32(d[20:], uint32(step*height))
	if bpp == 32 {
		le.PutUint32(d[16:], biBitfields)
		le.PutUint32(d[40:], 0xff0000)
		le.PutUint32(d[44:], 0xff00)
		le.PutUint32(d[48:], 0xff)
		le.PutUint32(d[52:], 0xff000000)
		copy(d[56:], "BGRs") // sRGB
	}
	copy(d[head:], pal)
	par.Rows(height, max(1, minWork/width), 0, func(lo, hi int) {
		for y := lo; y < hi; y++ {
			dst := out[offset+(height-1-y)*step:][:step]
			src := p[y*stride:]
			n := width * bpp / 8
			switch bpp {
			case 8:
				copy(dst, src[:width])
			case 24:
				pix.Squeeze(dst[:n], src[:4*width], true)
			default:
				pix.SwapRB(dst, src[:4*width])
			}
			clear(dst[n:])
		}
	})
	_, err := w.Write(out)
	return err
}
