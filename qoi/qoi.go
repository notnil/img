// Package qoi implements the Quite OK Image format.
package qoi

import (
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"io"
	"sync"

	"github.com/notnil/img/internal/input"
	"github.com/notnil/img/internal/par"
	"github.com/notnil/img/internal/pix"
)

const (
	opIndex = 0x00
	opDiff  = 0x40
	opLuma  = 0x80
	opRun   = 0xc0
	opRGB   = 0xfe
	opRGBA  = 0xff

	headerSize = 14
	tail       = "\x00\x00\x00\x00\x00\x00\x00\x01"
)

// FormatError reports that the input is not a valid QOI image.
type FormatError string

func (e FormatError) Error() string { return "qoi: invalid format: " + string(e) }

func init() { image.RegisterFormat("qoi", "qoif", Decode, DecodeConfig) }

func parseHeader(b []byte) (w, h int, err error) {
	if string(b[:4]) != "qoif" {
		return 0, 0, FormatError("missing magic")
	}
	uw, uh := binary.BigEndian.Uint32(b[4:]), binary.BigEndian.Uint32(b[8:])
	if uw == 0 || uh == 0 || uw > 1<<31-1 || uh > 1<<31-1 || uint64(uw)*uint64(uh) > uint64(^uint(0)>>1)/4 {
		return 0, 0, FormatError("bad dimensions")
	}
	if b[12] != 3 && b[12] != 4 || b[13] > 1 {
		return 0, 0, FormatError("bad channel or colour space field")
	}
	return int(uw), int(uh), nil
}

// DecodeConfig returns the colour model and dimensions of a QOI image.
func DecodeConfig(r io.Reader) (image.Config, error) {
	var b [headerSize]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return image.Config{}, err
	}
	w, h, err := parseHeader(b[:])
	return image.Config{ColorModel: color.NRGBAModel, Width: w, Height: h}, err
}

// Decode reads a QOI image from r. The result is always an *image.NRGBA.
func Decode(r io.Reader) (image.Image, error) {
	data, release, err := input.ReadAll(r)
	if err != nil {
		return nil, err
	}
	defer release()
	return DecodeBytes(data)
}

func hash(px uint32) uint32 {
	// (r*3 + g*5 + b*7 + a*11) % 64, computed on two halves at once.
	x := uint64(px)
	x = (x | x<<24) & 0x00ff00ff00ff00ff
	return uint32(x * hashMul >> 48 & 63)
}

// With px = a<<24|b<<16|g<<8|r, the expression above leaves r at bit 0, b at
// bit 16, g at bit 32 and a at bit 48; the product gathers the weighted sum in
// the top 16 bits.
const hashMul = 3<<48 | 7<<32 | 5<<16 | 11

// DecodeBytes decodes a QOI image held in memory.
func DecodeBytes(data []byte) (image.Image, error) {
	if len(data) < headerSize {
		return nil, io.ErrUnexpectedEOF
	}
	w, h, err := parseHeader(data)
	if err != nil {
		return nil, err
	}
	n := w * h
	p := data[headerSize:]
	// One byte covers at most 62 pixels.
	if n/62 > len(p) {
		return nil, io.ErrUnexpectedEOF
	}
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	out := m.Pix[:4*n]
	var index [64]uint32
	px := uint32(0xff000000)
	i, o := 0, 0
	for o < len(out) {
		if i+5 > len(p) {
			// The end marker guarantees this much in a complete file.
			return nil, io.ErrUnexpectedEOF
		}
		b := p[i]
		switch {
		case b < opDiff:
			px = index[b]
			i++
			// An index hit leaves the table unchanged unless the slot was
			// never written.
			index[hash(px)&63] = px
			binary.LittleEndian.PutUint32(out[o:], px)
			o += 4
			continue
		case b >= opRun:
			switch b {
			case opRGB:
				px = px&0xff000000 | binary.LittleEndian.Uint32(p[i+1:])&0xffffff
				i += 4
			case opRGBA:
				px = binary.LittleEndian.Uint32(p[i+1:])
				i += 5
			default:
				run := int(b&63) + 1
				i++
				index[hash(px)&63] = px
				q := out[o:]
				run = min(run*4, len(q))
				q = q[:run]
				o += run
				x := uint64(px) | uint64(px)<<32
				for len(q) >= 8 {
					binary.LittleEndian.PutUint64(q, x)
					q = q[8:]
				}
				if len(q) > 0 {
					binary.LittleEndian.PutUint32(q, px)
				}
				continue
			}
		case b < opLuma:
			px = add(px, diffTab[b&63])
			i++
		default:
			px = add(px, lumaTab[uint(b&63)<<8|uint(p[i+1])])
			i += 2
		}
		index[hash(px)&63] = px
		binary.LittleEndian.PutUint32(out[o:], px)
		o += 4
	}
	return m, nil
}

// add sums the colour channels bytewise.
func add(a, b uint32) uint32 {
	return (a&0x7f7f7f7f + b&0x7f7f7f7f) ^ (a^b)&0x80808080
}

var diffTab = func() (t [64]uint32) {
	for i := range uint32(64) {
		t[i] = delta(int(i>>4)-2, int(i>>2&3)-2, int(i&3)-2)
	}
	return
}()

var lumaTab = func() (t [1 << 14]uint32) {
	for i := range t {
		g := i>>8 - 32
		t[i] = delta(g+i>>4&15-8, g, g+i&15-8)
	}
	return
}()

func delta(r, g, b int) uint32 {
	return uint32(uint8(r)) | uint32(uint8(g))<<8 | uint32(uint8(b))<<16
}

// chunkPixels is the unit of parallel encoding.
const chunkPixels = 512 << 10

var outBufs = sync.Pool{New: func() any { return new([]byte) }}

// Encode writes m to w in QOI format. Images beyond half a megapixel are
// encoded in pieces on several goroutines; each piece avoids references to
// earlier table entries, which costs a few hundred bytes per piece.
func Encode(w io.Writer, m image.Image) error {
	b := m.Bounds()
	width, height := b.Dx(), b.Dy()
	if width <= 0 || height <= 0 || width > 1<<31-1 || height > 1<<31-1 {
		return errors.New("qoi: bad dimensions")
	}
	p, stride, opaque := pix.NRGBA(m)
	var head [headerSize]byte
	copy(head[:], "qoif")
	binary.BigEndian.PutUint32(head[4:], uint32(width))
	binary.BigEndian.PutUint32(head[8:], uint32(height))
	head[12] = 4
	if opaque {
		head[12] = 3
	}
	rows := max(1, chunkPixels/width)
	n := (height + rows - 1) / rows
	parts := make([]*[]byte, n)
	par.Each(n, 0, func(i int) {
		buf := outBufs.Get().(*[]byte)
		lo, hi := i*rows, min(height, (i+1)*rows)
		px := uint32(0xff000000)
		if lo > 0 {
			px = binary.LittleEndian.Uint32(p[(lo-1)*stride+4*(width-1):])
		}
		*buf = encode((*buf)[:0], p[lo*stride:], stride, width, hi-lo, px, i == 0)
		parts[i] = buf
	})
	total := headerSize + len(tail)
	for _, q := range parts {
		total += len(*q)
	}
	first := parts[0]
	var err error
	if n == 1 {
		out := outBufs.Get().(*[]byte)
		*out = append(append(append((*out)[:0], head[:]...), *first...), tail...)
		_, err = w.Write(*out)
		outBufs.Put(out)
	} else {
		if _, err = w.Write(head[:]); err == nil {
			for _, q := range parts {
				if _, err = w.Write(*q); err != nil {
					break
				}
			}
		}
		if err == nil {
			_, err = io.WriteString(w, tail)
		}
	}
	for _, q := range parts {
		outBufs.Put(q)
	}
	return err
}

func encode(dst, p []byte, stride, w, h int, prev uint32, first bool) []byte {
	var index [64]uint32
	if !first {
		// Slots this piece has not written are unknown. Fill each with a
		// pixel that hashes elsewhere, so that no lookup matches it.
		for i := range index {
			index[i] = uint32(1)
			if hash(index[i]) == uint32(i) {
				index[i] = 2
			}
		}
	}
	run := 0
	for y := range h {
		row := p[y*stride:][:4*w]
		if need := 5*w + 8; cap(dst)-len(dst) < need {
			g := make([]byte, len(dst), 2*cap(dst)+need)
			copy(g, dst)
			dst = g
		}
		out := dst[:cap(dst)]
		o := len(dst)
		for x := 0; x+4 <= len(row); x += 4 {
			px := binary.LittleEndian.Uint32(row[x:])
			if px == prev {
				if run++; run == 62 {
					out[o] = opRun | 61
					o++
					run = 0
				}
				continue
			}
			if run > 0 {
				out[o] = byte(opRun | (run - 1))
				o++
				run = 0
			}
			h := hash(px) & 63
			if index[h] == px {
				out[o] = byte(h)
				o++
				prev = px
				continue
			}
			index[h] = px
			if (px^prev)>>24 == 0 {
				dr := int8(px - prev)
				dg := int8(px>>8) - int8(prev>>8)
				db := int8(px>>16) - int8(prev>>16)
				if uint8(dr+2)|uint8(dg+2)|uint8(db+2) < 4 {
					out[o] = opDiff | byte(dr+2)<<4 | byte(dg+2)<<2 | byte(db+2)
					o++
				} else if a, b := uint8(dr-dg+8), uint8(db-dg+8); uint8(dg+32) < 64 && a|b < 16 {
					q := out[o : o+2]
					q[0], q[1] = opLuma|byte(dg+32), a<<4|b
					o += 2
				} else {
					binary.LittleEndian.PutUint32(out[o:], px<<8|opRGB)
					o += 4
				}
			} else {
				out[o] = opRGBA
				binary.LittleEndian.PutUint32(out[o+1:], px)
				o += 5
			}
			prev = px
		}
		dst = out[:o]
	}
	if run > 0 {
		dst = append(dst, byte(opRun|(run-1)))
	}
	return dst
}
