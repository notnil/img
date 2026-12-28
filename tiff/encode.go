package tiff

import (
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"io"
	"math"

	"github.com/notnil/img/internal/ccitt"
	"github.com/notnil/img/internal/flate"
	"github.com/notnil/img/internal/lzw"
	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
	"github.com/notnil/img/internal/pix"
)

// Compression selects how strips are compressed.
type Compression int

const (
	Uncompressed Compression = iota
	LZW
	Deflate
	PackBits
	// Group4 writes a bilevel fax image, thresholding at half intensity.
	Group4
)

// Options configures Encode. A nil pointer writes uncompressed data.
type Options struct {
	Compression Compression
	// Predictor stores differences between neighbouring pixels, which helps
	// LZW and Deflate on photographs. It is ignored otherwise and for
	// paletted images.
	Predictor bool
	// Level sets the Deflate effort from 1 (fast) to 3 (best); 0 means 2.
	Level int
	// Workers bounds the number of goroutines; 0 means GOMAXPROCS. The
	// output does not depend on it.
	Workers int
}

const stripBytes = 512 << 10

type source struct {
	w, h, spp, bps int
	photo          int
	extra          int // ExtraSamples value, 0 if there is none
	pal            color.Palette
	row            func(dst []byte, y int) // little endian samples
	direct         []byte                  // the pixels, if they need no conversion
	stride         int
}

func newSource(m image.Image, comp Compression) source {
	b := m.Bounds()
	s := source{w: b.Dx(), h: b.Dy(), spp: 3, bps: 8, photo: photoRGB}
	copyRow := func(p []byte, stride, n int) {
		s.direct, s.stride = p, stride
		s.row = func(dst []byte, y int) { copy(dst[:n], p[y*stride:]) }
	}
	swapRow := func(p []byte, stride, n int) {
		s.bps = 16
		s.row = func(dst []byte, y int) {
			in := p[y*stride:][:n]
			dst = dst[:n]
			for i := 0; i+1 < len(in); i += 2 {
				dst[i], dst[i+1] = in[i+1], in[i]
			}
		}
	}
	swapRow3 := func(p []byte, stride int) {
		s.bps = 16
		s.row = func(dst []byte, y int) {
			in := p[y*stride:][:8*s.w]
			for i, o := 0, 0; i < len(in); i, o = i+8, o+6 {
				v := in[i : i+6 : i+6]
				d := dst[o : o+6 : o+6]
				d[0], d[1], d[2], d[3], d[4], d[5] = v[1], v[0], v[3], v[2], v[5], v[4]
			}
		}
	}
	if comp == Group4 {
		s.spp, s.bps, s.photo = 1, 1, photoWhiteIsZero
		if g, ok := m.(*image.Gray); ok {
			s.row = func(dst []byte, y int) {
				clear(dst)
				for x, v := range g.Pix[y*g.Stride:][:s.w] {
					dst[x>>3] |= (^v >> 7) << (7 - x&7)
				}
			}
			return s
		}
		s.row = func(dst []byte, y int) {
			clear(dst)
			for x := range s.w {
				if color.GrayModel.Convert(m.At(b.Min.X+x, b.Min.Y+y)).(color.Gray).Y < 128 {
					dst[x>>3] |= 0x80 >> (x & 7)
				}
			}
		}
		return s
	}
	switch m := m.(type) {
	case *image.Gray:
		s.spp, s.photo = 1, photoBlackIsZero
		copyRow(m.Pix, m.Stride, s.w)
		return s
	case *image.Gray16:
		s.spp, s.photo = 1, photoBlackIsZero
		swapRow(m.Pix, m.Stride, 2*s.w)
		return s
	case *image.Paletted:
		opaque := true
		for _, c := range m.Palette {
			_, _, _, a := c.RGBA()
			opaque = opaque && a == 0xFFFF
		}
		if opaque && len(m.Palette) <= 256 {
			s.spp, s.photo, s.pal = 1, photoPalette, m.Palette
			copyRow(m.Pix, m.Stride, s.w)
			return s
		}
	case *image.CMYK:
		s.spp, s.photo = 4, photoCMYK
		copyRow(m.Pix, m.Stride, 4*s.w)
		return s
	case *image.RGBA:
		if !pix.OpaqueRows(m.Pix, m.Stride, s.w, s.h) {
			s.spp, s.extra = 4, 1
			copyRow(m.Pix, m.Stride, 4*s.w)
			return s
		}
	case *image.RGBA64:
		if m.Opaque() {
			swapRow3(m.Pix, m.Stride)
			return s
		}
		s.spp, s.extra = 4, 1
		swapRow(m.Pix, m.Stride, 8*s.w)
		return s
	case *image.NRGBA64:
		if m.Opaque() {
			swapRow3(m.Pix, m.Stride)
			return s
		}
		s.spp, s.extra = 4, 2
		swapRow(m.Pix, m.Stride, 8*s.w)
		return s
	}
	p, stride, opaque := pix.NRGBA(m)
	if opaque {
		s.row = func(dst []byte, y int) { pix.Squeeze(dst[:3*s.w], p[y*stride:][:4*s.w], false) }
		return s
	}
	s.spp, s.extra = 4, 2
	copyRow(p, stride, 4*s.w)
	return s
}

// predict replaces the samples of a row by differences, from the end.
func predict(row []byte, spp, bps int) {
	if bps == 16 {
		for i := len(row) - 2; i >= 2*spp; i -= 2 {
			v := binary.LittleEndian.Uint16(row[i:]) - binary.LittleEndian.Uint16(row[i-2*spp:])
			binary.LittleEndian.PutUint16(row[i:], v)
		}
		return
	}
	i := len(row)
	for ; i >= spp+8; i -= 8 {
		// Eight byte-wise subtractions at once.
		a, b := binary.LittleEndian.Uint64(row[i-8:]), binary.LittleEndian.Uint64(row[i-8-spp:])
		const hi = 0x8080808080808080
		binary.LittleEndian.PutUint64(row[i-8:], (a|hi)-(b&^hi)^(a^^b)&hi)
	}
	for i--; i >= spp; i-- {
		row[i] -= row[i-spp]
	}
}

func packBits(dst, row []byte) []byte {
	for i := 0; i < len(row); {
		j := i + 1
		for j < len(row) && j-i < 128 && row[j] == row[i] {
			j++
		}
		if j-i >= 2 {
			dst = append(dst, byte(1-(j-i)), row[i])
			i = j
			continue
		}
		// Literals up to the next run of three.
		for j < len(row) && j-i < 128 && !(j+2 < len(row) && row[j] == row[j+1] && row[j] == row[j+2]) {
			j++
		}
		dst = append(append(dst, byte(j-i-1)), row[i:j]...)
		i = j
	}
	return dst
}

// Encode writes m to w as a TIFF file.
func Encode(w io.Writer, m image.Image, o *Options) error {
	var opt Options
	if o != nil {
		opt = *o
	}
	b := m.Bounds()
	if b.Empty() {
		return FormatError("empty image")
	}
	s := newSource(m, opt.Compression)
	rowBytes := (s.w*s.spp*s.bps + 7) / 8
	rps := min(max(1, stripBytes/rowBytes), s.h)
	if opt.Compression == Group4 {
		rps = s.h
	}
	n := (s.h + rps - 1) / rps
	comp := compNone
	var level flate.Level
	switch opt.Compression {
	case Uncompressed:
	case LZW:
		comp = compLZW
	case Deflate:
		comp = compDeflate
		level = flate.Level(opt.Level)
		if opt.Level <= 0 || opt.Level > 3 {
			level = flate.Default
		}
	case PackBits:
		comp = compPackBits
	case Group4:
		comp = compG4
	default:
		return errors.New("tiff: unknown compression")
	}
	pred := opt.Predictor && (comp == compLZW || comp == compDeflate) && s.photo != photoPalette

	strips := make([][]byte, n)
	workers := opt.Workers
	if rowBytes*s.h < 128<<10 {
		workers = 1
	}
	offsets, counts := make([]uint32, n), make([]uint32, n)
	off := 8
	for i := range n {
		counts[i] = uint32(rowBytes * min(rps, s.h-i*rps))
	}
	if comp == compNone {
		// Sizes are known, so the rows can be written as they are converted.
		total := rowBytes * s.h
		if uint64(total)+1<<20 > math.MaxUint32 {
			return errors.New("tiff: image too large")
		}
		for i := range n {
			offsets[i] = uint32(off)
			off += int(counts[i])
		}
	} else {
		par.Each(n, workers, func(i int) {
			y0 := i * rps
			rows := min(rps, s.h-y0)
			raw := mem.Bytes.Get(rows * rowBytes)
			defer mem.Bytes.Put(raw)
			for y := range rows {
				row := raw[y*rowBytes : (y+1)*rowBytes]
				s.row(row, y0+y)
				if pred {
					predict(row, s.spp, s.bps)
				}
			}
			// Room for the worst case, which is LZW with 12 bits for a byte.
			out := mem.Bytes.Get(len(raw)*3/2 + 1024)[:0]
			switch comp {
			case compLZW:
				out = lzw.EncodeTIFF(out, raw)
			case compDeflate:
				out = flate.Compress(out, raw, level, 1)
			case compG4:
				out = ccitt.EncodeGroup4(out, raw, rowBytes, s.w)
			default:
				for y := range rows {
					out = packBits(out, raw[y*rowBytes:(y+1)*rowBytes])
				}
			}
			strips[i] = mem.Bytes.Get(len(out))
			copy(strips[i], out)
			mem.Bytes.Put(out)
		})
		for i, p := range strips {
			offsets[i], counts[i] = uint32(off), uint32(len(p))
			off += len(p)
		}
		if uint64(off)+1<<20 > math.MaxUint32 {
			return errors.New("tiff: image too large")
		}
	}

	pad := off & 1
	off += pad
	head := binary.LittleEndian.AppendUint32([]byte("II\x2a\x00"), uint32(off))
	if _, err := w.Write(head); err != nil {
		return err
	}
	if comp == compNone {
		if err := s.write(w, rowBytes, workers); err != nil {
			return err
		}
	} else {
		for _, p := range strips {
			if _, err := w.Write(p); err != nil {
				return err
			}
			mem.Bytes.Put(p)
		}
	}

	var d directory
	d.short(tagWidth, uint32(s.w))
	d.short(tagHeight, uint32(s.h))
	bps := make([]uint32, s.spp)
	for i := range bps {
		bps[i] = uint32(s.bps)
	}
	d.short(tagBitsPerSample, bps...)
	d.short(tagCompression, uint32(comp))
	d.short(tagPhotometric, uint32(s.photo))
	d.add(tagStripOffsets, 4, offsets...)
	d.short(tagSamplesPerPixel, uint32(s.spp))
	d.short(tagRowsPerStrip, uint32(rps))
	d.add(tagStripByteCounts, 4, counts...)
	d.add(tagXResolution, 5, 72, 1)
	d.add(tagYResolution, 5, 72, 1)
	d.short(tagResolutionUnit, 2)
	if pred {
		d.short(tagPredictor, 2)
	}
	if s.pal != nil {
		cm := make([]uint32, 768)
		for i, c := range s.pal {
			r, g, b, _ := c.RGBA()
			cm[i], cm[256+i], cm[512+i] = r, g, b
		}
		d.add(tagColorMap, 3, cm...)
	}
	if s.extra != 0 {
		d.short(tagExtraSamples, uint32(s.extra))
	}
	_, err := w.Write(d.bytes(pad, off))
	return err
}

// write sends all rows to w without compression. They are converted in pieces
// that stay in the processor cache.
func (s *source) write(w io.Writer, rowBytes, workers int) error {
	if s.direct != nil && s.stride == rowBytes {
		_, err := w.Write(s.direct[:rowBytes*s.h])
		return err
	}
	step := max(1, 1<<20/rowBytes)
	buf := mem.Bytes.Get(min(step, s.h) * rowBytes)
	defer mem.Bytes.Put(buf)
	for y0 := 0; y0 < s.h; y0 += step {
		n := min(step, s.h-y0)
		par.Rows(n, 1+(1<<17)/rowBytes, workers, func(lo, hi int) {
			for y := lo; y < hi; y++ {
				s.row(buf[y*rowBytes:(y+1)*rowBytes], y0+y)
			}
		})
		if _, err := w.Write(buf[:n*rowBytes]); err != nil {
			return err
		}
	}
	return nil
}

type entry struct {
	tag, typ uint16
	count    int
	data     []byte
}

type directory []entry

// short stores values as 16 bits, or as 32 if one of them does not fit.
func (d *directory) short(tag uint16, v ...uint32) {
	for _, x := range v {
		if x > 0xFFFF {
			d.add(tag, 4, v...)
			return
		}
	}
	d.add(tag, 3, v...)
}

func (d *directory) add(tag, typ uint16, v ...uint32) {
	var data []byte
	for _, x := range v {
		if typ == 3 {
			data = binary.LittleEndian.AppendUint16(data, uint16(x))
		} else {
			data = binary.LittleEndian.AppendUint32(data, x)
		}
	}
	n := len(v)
	if typ == 5 {
		n /= 2
	}
	*d = append(*d, entry{tag, typ, n, data})
}

func (d directory) bytes(pad, off int) []byte {
	le := binary.LittleEndian
	b := le.AppendUint16(make([]byte, pad), uint16(len(d)))
	extra := off + 2 + 12*len(d) + 4
	var tail []byte
	for _, e := range d {
		b = le.AppendUint16(b, e.tag)
		b = le.AppendUint16(b, e.typ)
		b = le.AppendUint32(b, uint32(e.count))
		if len(e.data) <= 4 {
			b = append(b, e.data...)
			b = append(b, make([]byte, 4-len(e.data))...)
			continue
		}
		b = le.AppendUint32(b, uint32(extra+len(tail)))
		tail = append(tail, e.data...)
	}
	b = le.AppendUint32(b, 0)
	return append(b, tail...)
}
