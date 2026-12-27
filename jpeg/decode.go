package jpeg

import (
	"bytes"
	"image"
	"image/color"
	"io"
	"sync"

	"github.com/notnil/img/internal/input"
	"github.com/notnil/img/internal/par"
)

type component struct {
	id, tq uint8
	h, v   int
	// Plane geometry in blocks, padded to whole MCUs.
	bw, bh int
	pix    []byte
	stride int
	coef   []int16 // progressive only, natural order
}

type decoder struct {
	width, height int
	nComp         int
	baseline      bool
	progressive   bool
	comp          [4]component
	maxH, maxV    int
	mx, my        int // MCUs
	flex          bool
	ratio         image.YCbCrSubsampleRatio

	jfif       bool
	adobe      bool
	adobeTrans uint8

	ri    int
	quant [4][64]uint16 // zig-zag order
	huff  [2][4]*huffTable

	allocated bool
	scans     progScheduler
}

// Decode reads a JPEG image from r.
func Decode(r io.Reader) (image.Image, error) {
	data, release, err := input.ReadAll(r)
	if err != nil {
		return nil, err
	}
	defer release()
	return DecodeBytes(data)
}

// DecodeBytes decodes a JPEG image held in memory. The result does not alias
// data.
func DecodeBytes(data []byte) (image.Image, error) {
	d := new(decoder)
	err := d.decode(data)
	if e := d.scans.wait(); err == nil {
		err = e
	}
	if err != nil {
		return nil, err
	}
	return d.finish()
}

func (d *decoder) decode(data []byte) error {
	if len(data) < 2 {
		return io.ErrUnexpectedEOF
	}
	if data[0] != 0xff || data[1] != mSOI {
		return FormatError("missing SOI marker")
	}
	p := 2
	for {
		// Skip extraneous bytes up to the next marker.
		for {
			i := bytes.IndexByte(data[p:], 0xff)
			if i < 0 {
				return io.ErrUnexpectedEOF
			}
			p += i
			for p < len(data) && data[p] == 0xff {
				p++
			}
			if p >= len(data) {
				return io.ErrUnexpectedEOF
			}
			p++
			if data[p-1] != 0 {
				break
			}
		}
		m := data[p-1]
		if m == mEOI {
			return nil
		}
		if m >= mRST0 && m <= mRST7 {
			continue
		}
		if p+2 > len(data) {
			return io.ErrUnexpectedEOF
		}
		n := int(data[p])<<8 | int(data[p+1])
		if n < 2 {
			return FormatError("short segment length")
		}
		if p+n > len(data) {
			return io.ErrUnexpectedEOF
		}
		body := data[p+2 : p+n]
		p += n
		if m == mSOS {
			used, err := d.scan(body, data[p:])
			if err != nil {
				return err
			}
			p += used
			continue
		}
		if err := d.segment(m, body); err != nil {
			return err
		}
	}
}

func (d *decoder) segment(m uint8, b []byte) error {
	switch m {
	case mSOF0, mSOF1, mSOF2:
		d.baseline, d.progressive = m == mSOF0, m == mSOF2
		return d.frame(b)
	case mDHT:
		return d.defineHuffman(b)
	case mDQT:
		return d.defineQuant(b)
	case mDRI:
		if len(b) != 2 {
			return FormatError("DRI has wrong length")
		}
		d.ri = int(b[0])<<8 | int(b[1])
	case mAPP0:
		if len(b) >= 5 {
			d.jfif = string(b[:5]) == "JFIF\x00"
		}
	case mAPP0 + 14:
		if len(b) >= 12 && string(b[:5]) == "Adobe" {
			d.adobe, d.adobeTrans = true, b[11]
		}
	default:
		if m >= mAPP0 && m <= mAPP0+15 || m == mCOM {
			return nil
		}
		if m < 0xc0 {
			return FormatError("unknown marker")
		}
		return UnsupportedError("marker")
	}
	return nil
}

func (d *decoder) defineQuant(b []byte) error {
	for len(b) > 0 {
		x := b[0]
		b = b[1:]
		if x&15 > 3 {
			return FormatError("bad Tq value")
		}
		q := &d.quant[x&15]
		switch x >> 4 {
		case 0:
			if len(b) < 64 {
				return FormatError("DQT has wrong length")
			}
			for i := range q {
				q[i] = uint16(b[i])
			}
			b = b[64:]
		case 1:
			if len(b) < 128 {
				return FormatError("DQT has wrong length")
			}
			for i := range q {
				q[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
			}
			b = b[128:]
		default:
			return FormatError("bad Pq value")
		}
	}
	return nil
}

func (d *decoder) defineHuffman(b []byte) error {
	for len(b) > 0 {
		if len(b) < 17 {
			return FormatError("DHT has wrong length")
		}
		tc, th := b[0]>>4, b[0]&15
		if tc > 1 {
			return FormatError("bad Tc value")
		}
		if th > 3 || (d.baseline && th > 1) {
			return FormatError("bad Th value")
		}
		// Scans still being decoded may refer to the old table.
		t := new(huffTable)
		if err := t.init((*[16]uint8)(b[1:17]), b[17:]); err != nil {
			return err
		}
		d.huff[tc][th] = t
		b = b[17+t.n:]
	}
	return nil
}

func (d *decoder) frame(b []byte) error {
	if d.nComp != 0 {
		return FormatError("multiple SOF markers")
	}
	if len(b) != 6+3*1 && len(b) != 6+3*3 && len(b) != 6+3*4 {
		return UnsupportedError("number of components")
	}
	if b[0] != 8 {
		return UnsupportedError("precision")
	}
	d.height = int(b[1])<<8 | int(b[2])
	d.width = int(b[3])<<8 | int(b[4])
	n := (len(b) - 6) / 3
	if int(b[5]) != n {
		return FormatError("SOF has wrong length")
	}
	for i := range n {
		c := &d.comp[i]
		c.id, c.tq = b[6+3*i], b[8+3*i]
		for j := range i {
			if d.comp[j].id == c.id {
				return FormatError("repeated component identifier")
			}
		}
		if c.tq > 3 {
			return FormatError("bad Tq value")
		}
		hv := b[7+3*i]
		c.h, c.v = int(hv>>4), int(hv&15)
		if c.h < 1 || c.h > 4 || c.v < 1 || c.v > 4 {
			return FormatError("luma/chroma subsampling ratio")
		}
		if c.h == 3 || c.v == 3 {
			return UnsupportedError("luma/chroma subsampling ratio")
		}
		if n == 1 {
			// A single component scan is not interleaved, so the sampling
			// factors have no meaning.
			c.h, c.v = 1, 1
		}
		if n == 4 {
			bad := false
			switch i {
			case 0:
				bad = hv != 0x11 && hv != 0x22
			case 1, 2:
				bad = hv != 0x11
			case 3:
				bad = c.h != d.comp[0].h || c.v != d.comp[0].v
			}
			if bad {
				return UnsupportedError("luma/chroma subsampling ratio")
			}
		}
		d.maxH, d.maxV = max(d.maxH, c.h), max(d.maxV, c.v)
	}
	d.nComp = n
	d.mx = (d.width + 8*d.maxH - 1) / (8 * d.maxH)
	d.my = (d.height + 8*d.maxV - 1) / (8 * d.maxV)
	for i := range n {
		c := &d.comp[i]
		c.bw, c.bh = d.mx*c.h, d.my*c.v
	}
	return nil
}

func (d *decoder) isRGB() bool {
	if d.jfif {
		return false
	}
	if d.adobe && d.adobeTrans == 0 {
		return true
	}
	return d.comp[0].id == 'R' && d.comp[1].id == 'G' && d.comp[2].id == 'B'
}

// allocate creates the sample planes once the first scan arrives.
func (d *decoder) allocate() {
	if d.allocated {
		return
	}
	d.allocated = true
	total := 0
	for i := range d.nComp {
		c := &d.comp[i]
		total += c.bw * c.bh * 64
	}
	buf := make([]byte, total)
	for i := range d.nComp {
		c := &d.comp[i]
		n := c.bw * c.bh * 64
		c.pix, buf = buf[:n:n], buf[n:]
		c.stride = c.bw * 8
		if d.progressive {
			c.coef = make([]int16, n)
		}
	}
	if d.nComp < 3 {
		return
	}
	y, cb, cr := &d.comp[0], &d.comp[1], &d.comp[2]
	d.flex = cb.h != cr.h || cb.v != cr.v || y.h != d.maxH || y.v != d.maxV
	if !d.flex {
		switch d.maxH/cb.h<<4 | d.maxV/cb.v {
		case 0x11:
			d.ratio = image.YCbCrSubsampleRatio444
		case 0x12:
			d.ratio = image.YCbCrSubsampleRatio440
		case 0x21:
			d.ratio = image.YCbCrSubsampleRatio422
		case 0x22:
			d.ratio = image.YCbCrSubsampleRatio420
		case 0x41:
			d.ratio = image.YCbCrSubsampleRatio411
		case 0x42:
			d.ratio = image.YCbCrSubsampleRatio410
		default:
			d.flex = true
		}
	}
}

func (d *decoder) finish() (image.Image, error) {
	if !d.allocated {
		return nil, FormatError("missing SOS marker")
	}
	if d.progressive {
		d.reconstruct()
	}
	r := image.Rect(0, 0, d.width, d.height)
	y := &d.comp[0]
	if d.nComp == 1 {
		return &image.Gray{Pix: y.pix, Stride: y.stride, Rect: r}, nil
	}
	if d.flex {
		// Replicate samples to a uniform 4:4:4 layout.
		for i := range d.nComp {
			d.expand(&d.comp[i])
		}
		d.ratio = image.YCbCrSubsampleRatio444
	}
	cb, cr := &d.comp[1], &d.comp[2]
	m := &image.YCbCr{Y: y.pix, Cb: cb.pix, Cr: cr.pix, YStride: y.stride, CStride: cb.stride, SubsampleRatio: d.ratio, Rect: r}
	switch {
	case d.nComp == 4:
		return d.cmyk(m)
	case d.isRGB():
		out := image.NewRGBA(r)
		for i := range d.height {
			dst := out.Pix[i*out.Stride:][:4*d.width]
			ro := i * m.YStride
			for x := range d.width {
				c := m.COffset(x, i)
				q := dst[4*x : 4*x+4]
				q[0], q[1], q[2], q[3] = m.Y[ro+x], m.Cb[c], m.Cr[c], 0xff
			}
		}
		return out, nil
	}
	return m, nil
}

func (d *decoder) expand(c *component) {
	eh, ev := d.maxH/c.h, d.maxV/c.v
	if eh == 1 && ev == 1 {
		return
	}
	w, h := c.stride*eh, c.bh*8*ev
	out := make([]byte, w*h)
	for y := range h {
		src := c.pix[y/ev*c.stride:][:c.stride]
		dst := out[y*w:][:w]
		for x := range dst {
			dst[x] = src[x/eh]
		}
	}
	c.pix, c.stride = out, w
}

func (d *decoder) cmyk(m *image.YCbCr) (image.Image, error) {
	if !d.adobe {
		return nil, UnsupportedError("unknown colour model: 4-component JPEG without Adobe APP14 metadata")
	}
	out := image.NewCMYK(m.Rect)
	k := &d.comp[3]
	if d.adobeTrans != 0 {
		// Inverting RGB to CMY cancels Adobe's own inversion.
		for y := range d.height {
			dst := out.Pix[y*out.Stride:][:4*d.width]
			for x := range d.width {
				c := m.YCbCrAt(x, y)
				r, g, b := color.YCbCrToRGB(c.Y, c.Cb, c.Cr)
				q := dst[4*x : 4*x+4]
				q[0], q[1], q[2], q[3] = r, g, b, 255-k.pix[y*k.stride+x]
			}
		}
		return out, nil
	}
	for y := range d.height {
		dst := out.Pix[y*out.Stride:][:4*d.width]
		for x := range d.width {
			yo, co := m.YOffset(x, y), m.COffset(x, y)
			q := dst[4*x : 4*x+4]
			q[0], q[1], q[2], q[3] = 255-m.Y[yo], 255-m.Cb[co], 255-m.Cr[co], 255-k.pix[y*k.stride+x]
		}
	}
	return out, nil
}

// reconstruct dequantizes and transforms the coefficients of a progressive
// image.
func (d *decoder) reconstruct() {
	for i := range d.nComp {
		c := &d.comp[i]
		var q [64]int16
		for z, v := range d.quant[c.tq] {
			q[unzig[z]] = int16(v)
		}
		par.Rows(c.bh, max(1, 512/max(1, c.bw)), 0, func(lo, hi int) {
			for by := lo; by < hi; by++ {
				for bx := range c.bw {
					b := (*[64]int16)(c.coef[(by*c.bw+bx)*64:])
					for k := range b {
						b[k] *= q[k]
					}
					idct(c.pix[by*8*c.stride+bx*8:], c.stride, b)
				}
			}
		})
	}
}

var cleanBufs = sync.Pool{New: func() any { return new([]byte) }}
