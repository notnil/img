// Package gif implements a GIF encoder and decoder.
//
// The encoder derives a palette from the image instead of using a fixed one,
// and keeps images with at most 256 colours intact.
package gif

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"io"
	"sync/atomic"

	"github.com/notnil/img/internal/bitio"
	"github.com/notnil/img/internal/input"
	"github.com/notnil/img/internal/lzw"
	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
)

// FormatError reports that the input is not a valid GIF.
type FormatError string

func (e FormatError) Error() string { return "gif: invalid format: " + string(e) }

func init() {
	image.RegisterFormat("gif", "GIF8?a", Decode, DecodeConfig)
}

// Disposal methods.
const (
	DisposalNone       = 0x01
	DisposalBackground = 0x02
	DisposalPrevious   = 0x03
)

// GIF represents the possibly multiple images of a file. It has the fields of
// the standard library's gif.GIF, so one can be converted to the other.
type GIF struct {
	Image []*image.Paletted // the successive images
	Delay []int             // delay times, one per frame, in 100ths of a second
	// LoopCount is the number of times an animation is restarted: 0 means
	// forever, -1 shows each frame once, and n loops n+1 times.
	LoopCount int
	// Disposal holds the disposal methods, one per frame. When encoding, nil
	// leaves them unspecified.
	Disposal []byte
	// Config holds the global colour table, if any, and the canvas size.
	Config image.Config
	// BackgroundIndex is the background colour's index in the global table.
	BackgroundIndex byte
}

type frame struct {
	r         image.Rectangle
	pal       color.Palette
	interlace bool
	litWidth  int
	data      []byte // the first sub-block's length byte onwards
	delay     int
	disposal  byte
}

type parser struct {
	b          []byte
	w, h       int
	global     color.Palette
	background byte
	loop       int
}

func (p *parser) take(n int) ([]byte, error) {
	if len(p.b) < n {
		return nil, io.ErrUnexpectedEOF
	}
	v := p.b[:n]
	p.b = p.b[n:]
	return v, nil
}

func (p *parser) palette(flags byte) (color.Palette, error) {
	if flags&0x80 == 0 {
		return nil, nil
	}
	n := 2 << (flags & 7)
	b, err := p.take(3 * n)
	if err != nil {
		return nil, err
	}
	pal := make(color.Palette, n)
	for i := range pal {
		pal[i] = color.RGBA{R: b[3*i], G: b[3*i+1], B: b[3*i+2], A: 0xFF}
	}
	return pal, nil
}

func (p *parser) header() error {
	h, err := p.take(13)
	if err != nil {
		return err
	}
	if s := string(h[:6]); s != "GIF87a" && s != "GIF89a" {
		return FormatError("not a GIF file")
	}
	p.w, p.h = int(h[6])|int(h[7])<<8, int(h[8])|int(h[9])<<8
	p.global, err = p.palette(h[10])
	if p.global != nil {
		p.background = h[11]
	}
	p.loop = -1
	return err
}

// skipBlocks passes over sub-blocks up to and including the terminator.
func (p *parser) skipBlocks() error {
	for {
		n, err := p.take(1)
		if err != nil {
			return err
		}
		if n[0] == 0 {
			return nil
		}
		if _, err := p.take(int(n[0])); err != nil {
			return err
		}
	}
}

// frames parses up to limit frames.
func (p *parser) frames(limit int) ([]frame, error) {
	var out []frame
	var gce []byte
	for {
		c, err := p.take(1)
		if err != nil {
			if len(out) > 0 {
				// Files without a trailer are common.
				return out, nil
			}
			return nil, err
		}
		switch c[0] {
		case 0x21:
			kind, err := p.take(1)
			if err != nil {
				return out, err
			}
			switch kind[0] {
			case 0xF9:
				if len(p.b) >= 6 && p.b[0] == 4 {
					gce = p.b[1:5]
				}
			case 0xFF:
				if len(p.b) >= 16 && p.b[0] == 11 && (string(p.b[1:12]) == "NETSCAPE2.0" || string(p.b[1:12]) == "ANIMEXTS1.0") && p.b[12] == 3 && p.b[13] == 1 {
					p.loop = int(p.b[14]) | int(p.b[15])<<8
				}
			case 0x01, 0xFE:
			default:
				return out, FormatError("unknown extension")
			}
			if err := p.skipBlocks(); err != nil {
				return out, err
			}
		case 0x2C:
			d, err := p.take(9)
			if err != nil {
				return out, err
			}
			x, y := int(d[0])|int(d[1])<<8, int(d[2])|int(d[3])<<8
			w, h := int(d[4])|int(d[5])<<8, int(d[6])|int(d[7])<<8
			f := frame{r: image.Rect(x, y, x+w, y+h), interlace: d[8]&0x40 != 0}
			f.pal, err = p.palette(d[8])
			if err != nil {
				return out, err
			}
			shared := f.pal == nil
			if shared {
				f.pal = p.global
			}
			if len(f.pal) == 0 {
				return out, FormatError("no colour table")
			}
			if gce != nil {
				f.delay = int(gce[1]) | int(gce[2])<<8
				f.disposal = gce[0] >> 2 & 7
				if gce[0]&1 != 0 {
					t := int(gce[3])
					if shared {
						f.pal = append(color.Palette(nil), f.pal...)
					}
					for len(f.pal) <= t {
						f.pal = append(f.pal, color.RGBA{A: 0xFF})
					}
					f.pal[t] = color.RGBA{}
				}
				gce = nil
			}
			lw, err := p.take(1)
			if err != nil {
				return out, err
			}
			f.litWidth = int(lw[0])
			if f.litWidth < 1 || f.litWidth > 8 {
				return out, FormatError("bad code size")
			}
			f.data = p.b
			if err := p.skipBlocks(); err != nil {
				if limit != 1 {
					return out, err
				}
			}
			f.data = f.data[:len(f.data)-len(p.b)]
			if x+w > p.w || y+h > p.h {
				return out, FormatError("frame outside the canvas")
			}
			out = append(out, f)
			if len(out) == limit {
				return out, nil
			}
		case 0x3B:
			if len(out) == 0 {
				return nil, FormatError("no image")
			}
			return out, nil
		default:
			if len(out) > 0 && limit == 0 {
				return out, FormatError("unknown block")
			}
			return out, FormatError("unknown block")
		}
	}
}

func (f *frame) decode() (*image.Paletted, error) {
	w, h := f.r.Dx(), f.r.Dy()
	// A 12-bit code covers fewer than 4096 pixels.
	if int64(w)*int64(h)/2731 > int64(len(f.data)) {
		return nil, io.ErrUnexpectedEOF
	}
	data := make([]byte, 0, len(f.data))
	for b := f.data; len(b) > 0 && b[0] != 0; {
		n := min(int(b[0]), len(b)-1)
		data = append(data, b[1:1+n]...)
		b = b[1+n:]
	}
	m := image.NewPaletted(f.r, f.pal)
	pix := m.Pix
	n, err := lzw.DecodeGIF(pix, data, f.litWidth)
	if n < len(pix) {
		if err == nil {
			err = FormatError("not enough image data")
		}
		return nil, err
	}
	if 1<<f.litWidth > len(f.pal) {
		for _, v := range pix {
			if int(v) >= len(f.pal) {
				return nil, FormatError("pixel outside the colour table")
			}
		}
	}
	if f.interlace && h > 1 {
		out := make([]byte, len(pix))
		y := 0
		for _, pass := range [4][2]int{{0, 8}, {4, 8}, {2, 4}, {1, 2}} {
			for d := pass[0]; d < h; d += pass[1] {
				copy(out[d*w:(d+1)*w], pix[y*w:])
				y++
			}
		}
		m.Pix = out
	}
	return m, nil
}

// Decode reads the first image of a GIF file from r. The result is an
// *image.Paletted.
func Decode(r io.Reader) (image.Image, error) {
	data, release, err := input.ReadAll(r)
	if err != nil {
		return nil, err
	}
	defer release()
	return DecodeBytes(data)
}

// DecodeBytes decodes the first image of a GIF file held in memory. The
// result does not alias data.
func DecodeBytes(data []byte) (image.Image, error) {
	p := parser{b: data}
	if err := p.header(); err != nil {
		return nil, err
	}
	f, err := p.frames(1)
	if err != nil {
		return nil, err
	}
	m, err := f[0].decode()
	if err != nil {
		return nil, err
	}
	return m, nil
}

// DecodeAll reads every frame of a GIF file, decoding frames concurrently.
func DecodeAll(r io.Reader) (*GIF, error) {
	data, release, err := input.ReadAll(r)
	if err != nil {
		return nil, err
	}
	defer release()
	p := parser{b: data}
	if err := p.header(); err != nil {
		return nil, err
	}
	fs, err := p.frames(0)
	if err != nil {
		return nil, err
	}
	g := &GIF{
		Image:           make([]*image.Paletted, len(fs)),
		Delay:           make([]int, len(fs)),
		Disposal:        make([]byte, len(fs)),
		LoopCount:       p.loop,
		BackgroundIndex: p.background,
		Config:          image.Config{ColorModel: p.global, Width: p.w, Height: p.h},
	}
	total := 0
	for i, f := range fs {
		g.Delay[i], g.Disposal[i] = f.delay, f.disposal
		total += f.r.Dx() * f.r.Dy()
	}
	workers := 0
	if total < 1<<15 {
		workers = 1
	}
	var failed atomic.Pointer[error]
	par.Each(len(fs), workers, func(i int) {
		if failed.Load() != nil {
			return
		}
		m, err := fs[i].decode()
		if err != nil {
			failed.CompareAndSwap(nil, &err)
			return
		}
		g.Image[i] = m
	})
	if e := failed.Load(); e != nil {
		return nil, *e
	}
	return g, nil
}

// DecodeConfig returns the global colour table and dimensions of a GIF file.
func DecodeConfig(r io.Reader) (image.Config, error) {
	// The header and the largest table.
	b, err := io.ReadAll(io.LimitReader(r, 13+768))
	if err != nil {
		return image.Config{}, err
	}
	p := parser{b: b}
	if err := p.header(); err != nil {
		return image.Config{}, err
	}
	return image.Config{ColorModel: p.global, Width: p.w, Height: p.h}, nil
}

// Options configures Encode. A nil pointer selects the defaults.
type Options struct {
	// NumColors is the largest palette to use, 1 to 256; 0 means 256.
	NumColors int
	// Dither diffuses the quantization error, which hides banding in smooth
	// areas at the price of noise and larger files.
	Dither bool
	// Workers bounds the number of goroutines; 0 means GOMAXPROCS. The
	// output does not depend on it.
	Workers int
}

// Encode writes m to w as a single GIF image. Pixels less than half opaque
// become transparent, and the rest opaque.
func Encode(w io.Writer, m image.Image, o *Options) error {
	var opt Options
	if o != nil {
		opt = *o
	}
	if opt.NumColors < 1 || opt.NumColors > 256 {
		opt.NumColors = 256
	}
	b := m.Bounds()
	if b.Empty() || b.Dx() >= 1<<16 || b.Dy() >= 1<<16 {
		return errors.New("gif: image size out of range")
	}
	p, ok := m.(*image.Paletted)
	if !ok || len(p.Palette) > opt.NumColors || len(p.Palette) == 0 {
		p = quantize(m, opt.NumColors, opt.Dither, opt.Workers)
		defer mem.Bytes.Put(p.Pix)
	}
	p = &image.Paletted{Pix: p.Pix, Stride: p.Stride, Rect: p.Rect.Sub(p.Rect.Min), Palette: p.Palette}
	return encodeAll(w, &GIF{Image: []*image.Paletted{p}, LoopCount: -1}, opt.Workers)
}

// EncodeAll writes the images in g to w, with the given delays between them.
func EncodeAll(w io.Writer, g *GIF) error { return encodeAll(w, g, 0) }

const chunkPixels = 256 << 10

func encodeAll(w io.Writer, g *GIF, workers int) error {
	if len(g.Image) == 0 {
		return errors.New("gif: no images")
	}
	if len(g.Image) > 1 && len(g.Delay) != len(g.Image) {
		return errors.New("gif: mismatched image and delay lengths")
	}
	if g.Disposal != nil && len(g.Disposal) != len(g.Image) {
		return errors.New("gif: mismatched image and disposal lengths")
	}
	cw, ch := g.Config.Width, g.Config.Height
	if cw == 0 && ch == 0 {
		p := g.Image[0].Rect.Max
		cw, ch = p.X, p.Y
	}
	if cw < 0 || ch < 0 || cw >= 1<<16 || ch >= 1<<16 {
		return errors.New("gif: image size out of range")
	}
	global, _ := g.Config.ColorModel.(color.Palette)
	if len(global) > 256 {
		return errors.New("gif: palette too large")
	}
	canvas := image.Rect(0, 0, cw, ch)

	// Every frame is compressed in pieces.
	type piece struct{ frame, lo, hi int }
	var pieces []piece
	pals := make([][]byte, len(g.Image))
	total := 0
	for i, m := range g.Image {
		if m.Rect.Empty() || !m.Rect.In(canvas) {
			return errors.New("gif: frame outside the canvas")
		}
		if len(m.Palette) == 0 || len(m.Palette) > 256 {
			return errors.New("gif: bad palette size")
		}
		pals[i] = table(m.Palette)
		n := m.Rect.Dx() * m.Rect.Dy()
		total += n
		rows := max(1, chunkPixels/m.Rect.Dx())
		for y := 0; y < m.Rect.Dy(); y += rows {
			pieces = append(pieces, piece{i, y, min(y+rows, m.Rect.Dy())})
		}
	}
	if total < 1<<16 {
		workers = 1
	}
	out := make([]bitio.Bits, len(pieces))
	bad := make([]bool, len(pieces))
	work := func(i int) {
		c := pieces[i]
		m := g.Image[c.frame]
		dx := m.Rect.Dx()
		var src []byte
		if m.Stride == dx {
			src = m.Pix[c.lo*dx : c.hi*dx]
		} else {
			src = mem.Bytes.Get((c.hi - c.lo) * dx)[:0]
			defer func() { mem.Bytes.Put(src) }()
			for y := c.lo; y < c.hi; y++ {
				src = append(src, m.Pix[y*m.Stride:][:dx]...)
			}
		}
		if len(m.Palette) < 256 {
			for _, v := range src {
				if int(v) >= len(m.Palette) {
					bad[i] = true
					return
				}
			}
		}
		lw := max(2, tableBits(len(m.Palette)))
		// Codes have at most 12 bits.
		out[i] = lzw.EncodeGIF(mem.Bytes.Get(len(src)*3/2 + 64)[:0], src, lw, c.hi == m.Rect.Dy())
	}

	b := bytes.NewBuffer(make([]byte, 0, 1024))
	b.WriteString("GIF89a")
	put16 := func(v int) { b.WriteByte(byte(v)); b.WriteByte(byte(v >> 8)) }
	put16(cw)
	put16(ch)
	var gt []byte
	if len(global) > 0 {
		gt = table(global)
	} else if len(g.Image) > 0 {
		gt = pals[0]
	}
	b.WriteByte(0x80 | 0x70 | byte(tableBits(len(gt)/3)-1))
	b.WriteByte(g.BackgroundIndex)
	b.WriteByte(0)
	b.Write(gt)
	if len(g.Image) > 1 && g.LoopCount >= 0 {
		b.WriteString("\x21\xFF\x0BNETSCAPE2.0\x03\x01")
		put16(g.LoopCount)
		b.WriteByte(0)
	}
	frameHead := func(i int, m *image.Paletted) {
		trans := -1
		for j, c := range m.Palette {
			if _, _, _, a := c.RGBA(); a == 0 {
				trans = j
				break
			}
		}
		delay, disposal := 0, byte(0)
		if len(g.Delay) > i {
			delay = g.Delay[i]
		}
		if g.Disposal != nil {
			disposal = g.Disposal[i]
		}
		if delay > 0 || disposal != 0 || trans >= 0 {
			b.WriteString("\x21\xF9\x04")
			if trans >= 0 {
				b.WriteByte(disposal<<2 | 1)
			} else {
				b.WriteByte(disposal << 2)
				trans = 0
			}
			put16(delay)
			b.WriteByte(byte(trans))
			b.WriteByte(0)
		}
		b.WriteByte(0x2C)
		put16(m.Rect.Min.X)
		put16(m.Rect.Min.Y)
		put16(m.Rect.Dx())
		put16(m.Rect.Dy())
		if bytes.Equal(pals[i], gt) {
			b.WriteByte(0)
		} else {
			b.WriteByte(0x80 | byte(tableBits(len(pals[i])/3)-1))
			b.Write(pals[i])
		}
		b.WriteByte(byte(max(2, tableBits(len(m.Palette)))))
	}
	var bits bitio.Bits // what does not fill a block of the frame yet
	err := par.Ordered(len(pieces), workers, work, func(k int) error {
		c := pieces[k]
		if bad[k] {
			return errors.New("gif: pixel outside the palette")
		}
		m := g.Image[c.frame]
		if c.lo == 0 {
			frameHead(c.frame, m)
			bits = bitio.Bits{B: bits.B[:0]}
		}
		last := c.hi == m.Rect.Dy()
		bits.Append(out[k])
		mem.Bytes.Put(out[k].B)
		out[k].B = nil
		whole := bits.N >> 3
		if last {
			whole = len(bits.B)
		}
		data := bits.B[:whole]
		for len(data) >= 255 || last && len(data) > 0 {
			n := min(255, len(data))
			b.WriteByte(byte(n))
			b.Write(data[:n])
			data = data[n:]
		}
		if last {
			b.WriteByte(0)
		} else {
			// Keep what is left at the front.
			done := whole - len(data)
			bits.B = bits.B[:copy(bits.B, bits.B[done:])]
			bits.N -= 8 * done
		}
		if b.Len() > 1<<16 {
			if _, err := w.Write(b.Bytes()); err != nil {
				return err
			}
			b.Reset()
		}
		return nil
	})
	if err != nil {
		return err
	}
	b.WriteByte(0x3B)
	_, err = w.Write(b.Bytes())
	return err
}

// tableBits returns the smallest number of bits, from 1, that indexes n
// colours.
func tableBits(n int) int {
	b := 1
	for 1<<b < n {
		b++
	}
	return b
}

// table returns a colour table padded to a power of two.
func table(p color.Palette) []byte {
	t := make([]byte, 3<<tableBits(len(p)))
	for i, c := range p {
		n := color.NRGBAModel.Convert(c).(color.NRGBA)
		t[3*i], t[3*i+1], t[3*i+2] = n.R, n.G, n.B
	}
	return t
}
