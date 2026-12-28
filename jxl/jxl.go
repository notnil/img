// Package jxl implements a JPEG XL decoder and encoder.
//
// The decoder handles lossy and lossless images, bare or in a container,
// with everything that the format has on offer: progressive passes, patches,
// splines, noise, upsampling, layers, extra channels and animation.
//
// Opaque images come back as *image.RGBA or *image.Gray, others as
// *image.NRGBA, or *image.RGBA when the file has premultiplied colors. The
// types with 16 bits take over for more than eight bits per sample. Samples
// are in the color space of the file, which is not always sRGB. Lossy files with an ICC profile are the exception, as
// those are converted to sRGB instead.
package jxl

import (
	"fmt"
	"image"
	"io"

	"github.com/notnil/img/internal/input"
	"github.com/notnil/img/internal/jxl"
)

// ErrUnsupported reports a feature that the decoder lacks.
var ErrUnsupported = jxl.ErrUnsupported

func init() {
	image.RegisterFormat("jxl", "\xff\x0a", Decode, DecodeConfig)
	image.RegisterFormat("jxl", "\x00\x00\x00\x0cJXL \r\n\x87\n", Decode, DecodeConfig)
}

// maxPixels bounds the images that the decoder accepts.
const maxPixels = 1 << 29

func wrap(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("jxl: %w", err)
}

// Decode reads a JPEG XL image from r. Of an animation it returns the first
// frame.
func Decode(r io.Reader) (image.Image, error) {
	data, release, err := input.ReadAll(r)
	if err != nil {
		return nil, err
	}
	defer release()
	return DecodeBytes(data)
}

// DecodeBytes decodes a JPEG XL image held in memory. The result does not
// alias data.
func DecodeBytes(data []byte) (image.Image, error) {
	res, err := decode(data, false)
	if err != nil {
		return nil, err
	}
	return res.Images[0], nil
}

func decode(data []byte, all bool) (*jxl.Result, error) {
	data, err := jxl.Codestream(data, false)
	if err != nil {
		return nil, wrap(err)
	}
	res, err := jxl.Decode(data, jxl.Options{All: all, MaxPixels: maxPixels})
	return res, wrap(err)
}

// Animation is a sequence of images of the same size.
type Animation struct {
	Image []image.Image
	Delay []float64 // how long to show each image, in seconds
	// LoopCount is how often to play the sequence, with zero for no end.
	LoopCount int
}

// DecodeAll reads every frame of a JPEG XL file.
func DecodeAll(r io.Reader) (*Animation, error) {
	data, release, err := input.ReadAll(r)
	if err != nil {
		return nil, err
	}
	defer release()
	res, err := decode(data, true)
	if err != nil {
		return nil, err
	}
	return &Animation{res.Images, res.Delays, res.Loops}, nil
}

// DecodeConfig returns the color model and dimensions of a JPEG XL image
// without decoding it.
func DecodeConfig(r io.Reader) (image.Config, error) {
	data, release, err := input.ReadAll(r)
	if err != nil {
		return image.Config{}, err
	}
	defer release()
	data, err = jxl.Codestream(data, true)
	if err != nil {
		return image.Config{}, wrap(err)
	}
	m, err := jxl.ReadInfo(data)
	if err != nil {
		return image.Config{}, wrap(err)
	}
	w, h := m.Size()
	return image.Config{ColorModel: m.ColorModel(), Width: w, Height: h}, nil
}
