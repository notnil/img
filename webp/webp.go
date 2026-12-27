// Package webp implements a WebP encoder and decoder, lossy and lossless.
//
// The decoder returns the types used by golang.org/x/image/webp: *image.YCbCr
// for lossy images, *image.NYCbCrA for lossy images with an alpha channel and
// *image.NRGBA for lossless ones. For animations it returns the first frame.
// Unlike that package it scales the limited range luma and chroma of WebP to
// the full range that image.YCbCr stands for, so colours come out right.
package webp

import (
	"encoding/binary"
	"image"
	"image/color"
	"io"

	"github.com/notnil/img/internal/input"
)

// FormatError reports that the input is not a valid WebP.
type FormatError string

func (e FormatError) Error() string { return "webp: invalid format: " + string(e) }

func init() {
	image.RegisterFormat("webp", "RIFF????WEBPVP8", Decode, DecodeConfig)
}

const (
	flagAlpha     = 0x10
	flagAnimation = 0x02
	maxPixels     = 1 << 28 // the format's limit is 16384 squared
)

type container struct {
	w, h  int // canvas size, 0 if there is no extended header
	flags byte
	vp8   []byte
	vp8l  []byte
	alpha []byte
}

func parse(b []byte) (c container, err error) {
	if len(b) < 12 {
		return c, io.ErrUnexpectedEOF
	}
	if string(b[:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
		return c, FormatError("not a WebP file")
	}
	return c, c.chunks(b[12:], false)
}

func (c *container) chunks(b []byte, inFrame bool) error {
	for len(b) >= 8 {
		n := int(binary.LittleEndian.Uint32(b[4:]))
		id := string(b[:4])
		body := b[8:]
		short := n > len(body)
		if short {
			// Let the codec decide whether a cut chunk is still usable.
			n = len(body)
		}
		body = body[:n]
		switch id {
		case "VP8 ":
			c.vp8 = body
			return nil
		case "VP8L":
			c.vp8l = body
			return nil
		case "VP8X":
			if n < 10 {
				return FormatError("bad extended header")
			}
			if !inFrame {
				c.flags = body[0]
				c.w = 1 + (int(body[4]) | int(body[5])<<8 | int(body[6])<<16)
				c.h = 1 + (int(body[7]) | int(body[8])<<8 | int(body[9])<<16)
			}
		case "ALPH":
			c.alpha = body
		case "ANMF":
			if n < 16 || inFrame {
				return FormatError("bad animation frame")
			}
			return c.chunks(body[16:], true)
		}
		if short {
			return io.ErrUnexpectedEOF
		}
		b = b[min(len(b), 8+n+n&1):]
	}
	return io.ErrUnexpectedEOF
}

// Decode reads a WebP image from r.
func Decode(r io.Reader) (image.Image, error) {
	data, release, err := input.ReadAll(r)
	if err != nil {
		return nil, err
	}
	defer release()
	return DecodeBytes(data)
}

// DecodeBytes decodes a WebP image held in memory. The result does not alias
// data.
func DecodeBytes(data []byte) (image.Image, error) {
	c, err := parse(data)
	if err != nil {
		return nil, err
	}
	if c.vp8l != nil {
		return decodeLossless(c.vp8l)
	}
	m, err := decodeLossy(c.vp8)
	if err != nil {
		return nil, err
	}
	if len(c.alpha) == 0 {
		return m, nil
	}
	a, err := decodeAlpha(c.alpha, m.Rect.Dx(), m.Rect.Dy())
	if err != nil {
		return nil, err
	}
	return &image.NYCbCrA{YCbCr: *m, A: a, AStride: m.Rect.Dx()}, nil
}

// DecodeConfig returns the colour model and dimensions of a WebP image
// without decoding it.
func DecodeConfig(r io.Reader) (image.Config, error) {
	data, release, err := input.ReadAll(r)
	if err != nil {
		return image.Config{}, err
	}
	defer release()
	c, err := parse(data)
	if err != nil {
		return image.Config{}, err
	}
	if c.vp8l != nil {
		w, h, _, err := losslessHeader(c.vp8l)
		return image.Config{ColorModel: color.NRGBAModel, Width: w, Height: h}, err
	}
	w, h, err := lossyHeader(c.vp8)
	cfg := image.Config{ColorModel: color.YCbCrModel, Width: w, Height: h}
	if len(c.alpha) > 0 {
		cfg.ColorModel = color.NYCbCrAModel
	}
	return cfg, err
}

// decodeAlpha returns the w by h alpha plane stored in an ALPH chunk.
func decodeAlpha(b []byte, w, h int) ([]byte, error) {
	flags := b[0]
	b = b[1:]
	var a []byte
	switch flags & 3 {
	case 0:
		if len(b) < w*h {
			return nil, io.ErrUnexpectedEOF
		}
		a = append([]byte(nil), b[:w*h]...)
	case 1:
		argb, release, err := decodeARGB(b, w, h, 0)
		if err != nil {
			return nil, err
		}
		a = make([]byte, w*h)
		for i := range a {
			a[i] = byte(argb[i] >> 8)
		}
		release()
	default:
		return nil, FormatError("unknown alpha compression")
	}
	filter := flags >> 2 & 3
	if filter == 0 {
		return a, nil
	}
	// The first row is predicted from the left and the first column from
	// above, whatever the filter.
	left := func(row []byte) {
		v := row[0]
		for i, d := range row[1:] {
			v += d
			row[1+i] = v
		}
	}
	left(a[:w])
	for y := 1; y < h; y++ {
		up, row := a[(y-1)*w:y*w], a[y*w:(y+1)*w]
		row[0] += up[0]
		switch filter {
		case 1:
			left(row)
		case 2:
			for i := 1; i < w; i++ {
				row[i] += up[i]
			}
		case 3:
			l, tl := int(row[0]), int(up[0])
			for i := 1; i < w; i++ {
				t := int(up[i])
				l = int(row[i] + uint8(min(max(l+t-tl, 0), 255)))
				tl = t
				row[i] = byte(l)
			}
		}
	}
	return a, nil
}
