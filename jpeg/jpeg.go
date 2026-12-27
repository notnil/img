// Package jpeg implements a fast JPEG encoder and decoder.
//
// The decoder handles baseline, extended sequential and progressive Huffman
// coded images with 8 bits per sample and returns the same image types as the
// standard library. The inverse transform is libjpeg's accurate integer DCT.
package jpeg

import (
	"image"
	"image/color"
	"io"
)

// FormatError reports that the input is not a valid JPEG.
type FormatError string

func (e FormatError) Error() string { return "jpeg: invalid format: " + string(e) }

// UnsupportedError reports that the input uses a valid but unimplemented
// JPEG feature.
type UnsupportedError string

func (e UnsupportedError) Error() string { return "jpeg: unsupported feature: " + string(e) }

const (
	mSOF0 = 0xc0
	mSOF1 = 0xc1
	mSOF2 = 0xc2
	mDHT  = 0xc4
	mRST0 = 0xd0
	mRST7 = 0xd7
	mSOI  = 0xd8
	mEOI  = 0xd9
	mSOS  = 0xda
	mDQT  = 0xdb
	mDRI  = 0xdd
	mAPP0 = 0xe0
	mCOM  = 0xfe
)

// unzig maps zig-zag positions to natural order. The tail protects against
// run lengths that overshoot the block.
var unzig = [64 + 16]uint8{
	0, 1, 8, 16, 9, 2, 3, 10,
	17, 24, 32, 25, 18, 11, 4, 5,
	12, 19, 26, 33, 40, 48, 41, 34,
	27, 20, 13, 6, 7, 14, 21, 28,
	35, 42, 49, 56, 57, 50, 43, 36,
	29, 22, 15, 23, 30, 37, 44, 51,
	58, 59, 52, 45, 38, 31, 39, 46,
	53, 60, 61, 54, 47, 55, 62, 63,
	63, 63, 63, 63, 63, 63, 63, 63,
	63, 63, 63, 63, 63, 63, 63, 63,
}

var zig [64]uint8 // natural order to zig-zag

func init() {
	for i, n := range unzig[:64] {
		zig[n] = uint8(i)
	}
	image.RegisterFormat("jpeg", "\xff\xd8", Decode, DecodeConfig)
}

// DecodeConfig returns the colour model and dimensions of a JPEG image
// without decoding it.
func DecodeConfig(r io.Reader) (image.Config, error) {
	d := &decoder{}
	var b [2]byte
	read := func(p []byte) error {
		_, err := io.ReadFull(r, p)
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return err
	}
	if err := read(b[:]); err != nil {
		return image.Config{}, err
	}
	if b != [2]byte{0xff, mSOI} {
		return image.Config{}, FormatError("missing SOI marker")
	}
	buf := make([]byte, 0, 1024)
	for {
		if err := read(b[:]); err != nil {
			return image.Config{}, err
		}
		for b[0] != 0xff || b[1] == 0xff || b[1] == 0 {
			b[0] = b[1]
			if err := read(b[1:]); err != nil {
				return image.Config{}, err
			}
		}
		m := b[1]
		if m >= mRST0 && m <= mRST7 {
			continue
		}
		if m == mEOI || m == mSOS {
			break
		}
		if err := read(b[:]); err != nil {
			return image.Config{}, err
		}
		n := int(b[0])<<8 + int(b[1]) - 2
		if n < 0 {
			return image.Config{}, FormatError("short segment length")
		}
		if cap(buf) < n {
			buf = make([]byte, n)
		}
		if err := read(buf[:n]); err != nil {
			return image.Config{}, err
		}
		if m == mDHT || m == mDQT || m == mDRI {
			continue
		}
		if err := d.segment(m, buf[:n]); err != nil {
			return image.Config{}, err
		}
	}
	if d.nComp == 0 {
		return image.Config{}, FormatError("missing SOF marker")
	}
	c := image.Config{Width: d.width, Height: d.height}
	switch {
	case d.nComp == 1:
		c.ColorModel = color.GrayModel
	case d.nComp == 4:
		c.ColorModel = color.CMYKModel
	case d.isRGB():
		c.ColorModel = color.RGBAModel
	default:
		c.ColorModel = color.YCbCrModel
	}
	return c, nil
}
