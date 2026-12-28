// Package heic implements a decoder and encoder for HEIC, the HEIF image format
// with HEVC compression.
//
// The decoder handles the main and range extension profiles of HEVC at any bit
// depth and chroma layout, tiled (grid) images, transparency and the cropping,
// rotation and mirroring that a file asks for. Of an image sequence it returns
// the first picture. Pictures that need inter prediction are not supported.
//
// Eight bit images with BT.601 coefficients come back as *image.YCbCr or
// *image.NYCbCrA, monochrome ones as *image.Gray or *image.Gray16. Everything
// else is converted to RGB. Embedded ICC profiles are ignored.
package heic

import (
	"errors"
	"image"
	"image/color"
	"io"

	"github.com/notnil/img/internal/bmff"
	"github.com/notnil/img/internal/hevc"
	"github.com/notnil/img/internal/input"
	"github.com/notnil/img/internal/yuv"
)

// ErrUnsupported reports an image that needs inter prediction.
var ErrUnsupported = hevc.ErrUnsupported

var errFormat = errors.New("heic: not an HEIC file")

func init() {
	for _, brand := range [...]string{"heic", "heix", "hevc", "hevx", "heim", "heis", "mif1", "msf1"} {
		image.RegisterFormat("heic", "????ftyp"+brand, Decode, DecodeConfig)
	}
}

// Decode reads an HEIC image from r.
func Decode(r io.Reader) (image.Image, error) {
	data, release, err := input.ReadAll(r)
	if err != nil {
		return nil, err
	}
	defer release()
	return DecodeBytes(data)
}

func parse(data []byte) (*bmff.File, *bmff.Item, error) {
	if !bmff.HasBrand(data, "heic", "heix", "hevc", "hevx", "heim", "heis", "mif1", "msf1", "miaf") {
		return nil, nil, errFormat
	}
	f, err := bmff.Parse(data)
	if err != nil {
		return nil, nil, err
	}
	it := f.Items[f.Primary]
	if it.Type != "hvc1" && it.Type != "grid" && it.Type != "iden" {
		return nil, nil, errFormat
	}
	return f, it, nil
}

func decodeItem(it *bmff.Item, data []byte, workers int) (*yuv.Frame, error) {
	if it.Type != "hvc1" {
		return nil, errFormat
	}
	return hevc.Decode(it.Prop("hvcC"), data, hevc.Options{Workers: workers})
}

// DecodeBytes decodes an HEIC image held in memory. The result does not alias
// data.
func DecodeBytes(data []byte) (image.Image, error) {
	f, it, err := parse(data)
	if err != nil {
		return nil, err
	}
	a, premultiplied := f.Alpha(it)
	if a == nil {
		m, err := f.Decode(it, decodeItem, 0)
		if err != nil {
			return nil, err
		}
		defer m.Release()
		return m.Image(nil, false, 0), nil
	}
	var alpha *yuv.Frame
	var alphaErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		if alpha, alphaErr = f.Decode(a, decodeItem, 0); alphaErr == nil {
			alpha.FullRange = true // whatever the stream says
		}
	}()
	m, err := f.Decode(it, decodeItem, 0)
	<-done
	if err = errors.Join(err, alphaErr); err != nil {
		return nil, err
	}
	defer m.Release()
	defer alpha.Release()
	return m.Image(alpha, premultiplied, 0), nil
}

// DecodeConfig returns the colour model and dimensions of an HEIC image
// without decoding it.
func DecodeConfig(r io.Reader) (image.Config, error) {
	data, release, err := input.ReadAll(r)
	if err != nil {
		return image.Config{}, err
	}
	defer release()
	f, it, err := parse(data)
	if err != nil {
		return image.Config{}, err
	}
	w, h, ok := it.OrientedSize()
	first := it
	for range 10 {
		if first.Type != "grid" && first.Type != "iden" {
			break
		}
		if first = f.Source(first); first == nil {
			return image.Config{}, bmff.ErrInvalid
		}
	}
	m, err := hevc.ReadConfig(first.Prop("hvcC"))
	if err != nil {
		return image.Config{}, err
	}
	if !ok {
		w, h = m.W, m.H
	}
	if c := it.Colour(); c.Set {
		m.Matrix, m.Primaries, m.FullRange = c.Matrix, c.Primaries, c.FullRange
	}
	a, pre := f.Alpha(it)
	return image.Config{Width: w, Height: h, ColorModel: model(m, a != nil, pre)}, nil
}

func model(m *yuv.Frame, alpha, premultiplied bool) color.Model {
	// An empty picture of the same kind tells the type.
	t := m.New(1, 1)
	var a *yuv.Frame
	if alpha {
		a = &yuv.Frame{BitDepth: 8, FullRange: true, Mono: true}
		a = a.New(1, 1)
	}
	return t.Image(a, premultiplied, 1).ColorModel()
}
