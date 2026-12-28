package avif

import (
	"errors"
	"image"
	"io"

	"github.com/notnil/img/internal/av1"
	"github.com/notnil/img/internal/bmff"
	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/yuv"
)

// DefaultQuality is the quality used when Options does not set one.
const DefaultQuality = 60

// Options configures Encode. A nil pointer selects lossy compression with the
// default quality.
type Options struct {
	// Lossless keeps every pixel of images with up to eight bits per channel,
	// including the colour of transparent ones. Deeper images are first
	// reduced to ten bits.
	Lossless bool
	// Quality of lossy compression ranges from 1 to 100, on the scale that
	// libavif uses; 0 means DefaultQuality.
	Quality int
	// AlphaQuality is the quality of the opacity; 0 means that of the colour.
	AlphaQuality int
	// FullChroma keeps colour at full resolution instead of halving it.
	FullChroma bool
	// Effort trades speed for size, from 1 (fast) to 3 (best); 0 means 2.
	Effort int
	// Workers bounds the number of goroutines; 0 means GOMAXPROCS. The
	// output does not depend on it.
	Workers int
}

// quantizer maps a quality to an AV1 quantizer index the way libavif does.
func quantizer(quality int) int {
	q := ((100-quality)*63 + 50) / 100
	switch {
	case q < 62:
		return q * 4
	case q == 62:
		return 249
	}
	return 255
}

// Encode writes m to w in AVIF format. Images with 16 bits per channel are
// coded with ten.
func Encode(w io.Writer, m image.Image, o *Options) error {
	var opt Options
	if o != nil {
		opt = *o
	}
	if opt.Quality <= 0 || opt.Quality > 100 {
		opt.Quality = DefaultQuality
	}
	if opt.AlphaQuality <= 0 || opt.AlphaQuality > 100 {
		opt.AlphaQuality = opt.Quality
	}
	if opt.Effort <= 0 || opt.Effort > 3 {
		opt.Effort = 2
	}
	b := m.Bounds()
	if b.Dx() < 1 || b.Dy() < 1 || b.Dx() > 65536 || b.Dy() > 65536 {
		return errors.New("avif: image size out of range")
	}
	colour, alpha := yuv.FromImage(m, yuv.Layout{Exact: opt.Lossless, Full: opt.FullChroma, Workers: opt.Workers})
	code := func(f *yuv.Frame, quality int) (*bmff.Picture, error) {
		q := 0
		if !opt.Lossless {
			q = max(quantizer(quality), 1)
		}
		// Encode copies the frame and releases it.
		data, seq, err := av1.Encode(f, av1.EncodeOptions{Q: q, Effort: opt.Effort, Workers: opt.Workers})
		if err != nil {
			return nil, err
		}
		return &bmff.Picture{
			Codec: "av01", ConfigBox: "av1C", Config: append(av1.Config(f), seq...), Data: data,
			W: f.W, H: f.H, Depth: f.BitDepth, Channels: f.Count(),
			Primaries: f.Primaries, Transfer: f.Transfer, Matrix: f.Matrix, FullRange: f.FullRange,
		}, nil
	}
	pic, err := code(colour, opt.Quality)
	if err != nil {
		return err
	}
	var mask *bmff.Picture
	if alpha != nil {
		if mask, err = code(alpha, opt.AlphaQuality); err != nil {
			return err
		}
	}
	profile := "MA1B"
	if !colour.Mono && colour.SubX == 0 {
		profile = "MA1A"
	}
	err = bmff.Write(w, "avif", []string{"avif", "mif1", "miaf", profile}, *pic, mask)
	mem.Bytes.Put(pic.Data)
	if mask != nil {
		mem.Bytes.Put(mask.Data)
	}
	return err
}
