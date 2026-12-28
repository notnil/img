package heic

import (
	"errors"
	"image"
	"io"

	"github.com/notnil/img/internal/bmff"
	"github.com/notnil/img/internal/hevc"
	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/yuv"
)

// DefaultQuality is the quality used when Options does not set one.
const DefaultQuality = 50

// Options configures Encode. A nil pointer selects lossy compression with the
// default quality.
type Options struct {
	// Lossless keeps every pixel of images with up to eight bits per channel,
	// including the colour of transparent ones. Deeper images are first
	// reduced to ten bits.
	Lossless bool
	// Quality of lossy compression ranges from 1 to 100, on the scale that
	// libheif uses; 0 means DefaultQuality.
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

// quantizer maps a quality to the quantization parameter with which files get
// about as large as those that libheif makes with x265.
func quantizer(quality int) int { return max((100-quality)/2-3, 0) }

// Encode writes m to w in HEIC format. Images with 16 bits per channel are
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
	if b.Dx() < 1 || b.Dy() < 1 || b.Dx() > 65520 || b.Dy() > 65520 {
		return errors.New("heic: image size out of range")
	}
	colour, alpha := yuv.FromImage(m, yuv.Layout{Exact: opt.Lossless, Full: opt.FullChroma, Workers: opt.Workers})
	var pad [2]int
	if colour.Subsampled() {
		pad = [2]int{colour.W & 1, colour.H & 1} // the format cannot say odd sizes
	}
	code := func(f *yuv.Frame, quality int) (*bmff.Picture, error) {
		f = padded(f, pad)
		config, data, err := hevc.Encode(f, hevc.EncodeOptions{
			QP: quantizer(quality), Lossless: opt.Lossless, Effort: opt.Effort, Workers: opt.Workers,
		})
		if err != nil {
			return nil, err
		}
		return &bmff.Picture{
			Codec: "hvc1", ConfigBox: "hvcC", Config: config, Data: data,
			W: f.W, H: f.H, Pad: pad, Depth: f.BitDepth, Channels: f.Count(),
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
	brand := "heix"
	if colour.Subsampled() && colour.BitDepth == 8 {
		brand = "heic"
	}
	err = bmff.Write(w, brand, []string{"mif1", "miaf", brand}, *pic, mask)
	mem.Bytes.Put(pic.Data)
	if mask != nil {
		mem.Bytes.Put(mask.Data)
	}
	return err
}

// padded repeats the last column and line of a frame.
func padded(f *yuv.Frame, pad [2]int) *yuv.Frame {
	if pad == [2]int{} {
		return f
	}
	g := f.New(f.W+pad[0], f.H+pad[1])
	for c := range f.Count() {
		in, out := &f.Planes[c], &g.Planes[c]
		for y := range out.H {
			row, from := out.Row(y), in.Row(min(y, in.H-1))
			copy(row, from)
			for x := in.W; x < out.W; x++ {
				row[x] = from[in.W-1]
			}
		}
	}
	f.Release()
	return g
}
