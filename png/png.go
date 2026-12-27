// Package png implements a fast PNG encoder and decoder.
//
// Decode returns the same concrete image types as the standard library's
// image/png, so it can be used as a drop-in replacement.
package png

import (
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"io"
)

const signature = "\x89PNG\r\n\x1a\n"

const (
	ctGray      = 0
	ctRGB       = 2
	ctPalette   = 3
	ctGrayAlpha = 4
	ctRGBA      = 6
)

// Filter types.
const (
	ftNone = iota
	ftSub
	ftUp
	ftAverage
	ftPaeth
)

// FormatError reports that the input is not a valid PNG.
type FormatError string

func (e FormatError) Error() string { return "png: invalid format: " + string(e) }

var (
	errTooLarge = errors.New("png: image dimensions overflow")
	errChecksum = FormatError("checksum mismatch")
)

func init() {
	image.RegisterFormat("png", signature, Decode, DecodeConfig)
}

type header struct {
	w, h       int
	depth, ct  int
	interlaced bool
}

func (h *header) channels() int {
	switch h.ct {
	case ctRGB:
		return 3
	case ctGrayAlpha:
		return 2
	case ctRGBA:
		return 4
	}
	return 1
}

func parseHeader(b []byte) (h header, err error) {
	if len(b) != 13 {
		return h, FormatError("bad IHDR length")
	}
	w, ht := binary.BigEndian.Uint32(b), binary.BigEndian.Uint32(b[4:])
	if w == 0 || ht == 0 || w > 1<<31-1 || ht > 1<<31-1 {
		return h, FormatError("bad dimensions")
	}
	h.w, h.h, h.depth, h.ct = int(w), int(ht), int(b[8]), int(b[9])
	if b[10] != 0 || b[11] != 0 || b[12] > 1 {
		return h, FormatError("unsupported method")
	}
	h.interlaced = b[12] == 1
	ok := false
	switch h.ct {
	case ctGray:
		ok = h.depth == 1 || h.depth == 2 || h.depth == 4 || h.depth == 8 || h.depth == 16
	case ctPalette:
		ok = h.depth == 1 || h.depth == 2 || h.depth == 4 || h.depth == 8
	case ctRGB, ctGrayAlpha, ctRGBA:
		ok = h.depth == 8 || h.depth == 16
	}
	if !ok {
		return h, FormatError("bad colour type or bit depth")
	}
	// Eight output bytes per pixel must fit comfortably in an int.
	if uint64(w)*uint64(ht) > (1<<62)/8 || uint64(h.w)*uint64(h.h)*8 > uint64(^uint(0)>>1) {
		return h, errTooLarge
	}
	return h, nil
}

func (h *header) model(trns bool, pal color.Palette) color.Model {
	switch h.ct {
	case ctGray:
		switch {
		case trns && h.depth == 16:
			return color.NRGBA64Model
		case trns:
			return color.NRGBAModel
		case h.depth == 16:
			return color.Gray16Model
		}
		return color.GrayModel
	case ctPalette:
		return pal
	case ctRGB:
		switch {
		case trns && h.depth == 16:
			return color.NRGBA64Model
		case trns:
			return color.NRGBAModel
		case h.depth == 16:
			return color.RGBA64Model
		}
		return color.RGBAModel
	}
	if h.depth == 16 {
		return color.NRGBA64Model
	}
	return color.NRGBAModel
}

// DecodeConfig returns the colour model and dimensions of a PNG image without
// decoding the pixels.
func DecodeConfig(r io.Reader) (image.Config, error) {
	var buf [33]byte
	if _, err := io.ReadFull(r, buf[:8]); err != nil {
		return image.Config{}, noEOF(err)
	}
	if string(buf[:8]) != signature {
		return image.Config{}, FormatError("not a PNG file")
	}
	var h header
	seen := false
	var pal color.Palette
	trns := false
	for {
		if _, err := io.ReadFull(r, buf[:8]); err != nil {
			return image.Config{}, noEOF(err)
		}
		n := binary.BigEndian.Uint32(buf[:4])
		typ := string(buf[4:8])
		if n > 1<<31-1 {
			return image.Config{}, FormatError("bad chunk length")
		}
		if (typ == "IHDR") == seen {
			return image.Config{}, FormatError("chunk out of order")
		}
		if typ == "IDAT" || typ == "IEND" {
			if h.ct == ctPalette && pal == nil {
				return image.Config{}, FormatError("missing PLTE")
			}
			return image.Config{ColorModel: h.model(trns, pal), Width: h.w, Height: h.h}, nil
		}
		if (typ == "IHDR" && n != 13) || (typ == "PLTE" && n > 768) || (typ == "tRNS" && n > 256) {
			return image.Config{}, FormatError("bad chunk length")
		}
		if typ != "IHDR" && typ != "PLTE" && typ != "tRNS" {
			if _, err := io.CopyN(io.Discard, r, int64(n)+4); err != nil {
				return image.Config{}, noEOF(err)
			}
			continue
		}
		data := make([]byte, n+4)
		if _, err := io.ReadFull(r, data); err != nil {
			return image.Config{}, noEOF(err)
		}
		data = data[:n]
		var err error
		switch typ {
		case "IHDR":
			seen = true
			if h, err = parseHeader(data); err != nil {
				return image.Config{}, err
			}
		case "PLTE":
			if h.ct == ctPalette {
				if pal, err = parsePalette(data, h.depth); err != nil {
					return image.Config{}, err
				}
			}
		case "tRNS":
			trns = true
			if h.ct == ctPalette {
				if err := applyTRNS(pal, data); err != nil {
					return image.Config{}, err
				}
			}
		}
	}
}

func noEOF(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

func parsePalette(b []byte, depth int) (color.Palette, error) {
	n := len(b) / 3
	if len(b)%3 != 0 || n == 0 || n > 256 || n > 1<<depth {
		return nil, FormatError("bad PLTE length")
	}
	p := make(color.Palette, n)
	for i := range p {
		p[i] = color.RGBA{b[3*i], b[3*i+1], b[3*i+2], 0xff}
	}
	return p, nil
}

func applyTRNS(p color.Palette, b []byte) error {
	if len(b) > len(p) {
		return FormatError("bad tRNS length")
	}
	for i, a := range b {
		if a != 0xff {
			c := p[i].(color.RGBA)
			p[i] = color.NRGBA{c.R, c.G, c.B, a}
		}
	}
	return nil
}
