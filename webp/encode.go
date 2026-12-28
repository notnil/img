package webp

import (
	"encoding/binary"
	"errors"
	"image"
	"io"

	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
	"github.com/notnil/img/internal/pix"
)

// DefaultQuality is used when Options.Quality is zero.
const DefaultQuality = 75

// Options configures Encode. A nil pointer selects lossy compression with the
// default quality.
type Options struct {
	// Lossless keeps every pixel, including the colour of transparent ones.
	Lossless bool
	// Quality of lossy compression ranges from 1 to 100; 0 means
	// DefaultQuality.
	Quality int
	// Effort trades speed for size, from 1 (fast) to 3 (best); 0 means 2.
	Effort int
	// Workers bounds the number of goroutines; 0 means GOMAXPROCS. The
	// output does not depend on it.
	Workers int
}

const maxDimension = 1 << 14

// Encode writes m to w in WebP format.
func Encode(w io.Writer, m image.Image, o *Options) error {
	var opt Options
	if o != nil {
		opt = *o
	}
	if opt.Quality <= 0 || opt.Quality > 100 {
		opt.Quality = DefaultQuality
	}
	if opt.Effort <= 0 || opt.Effort > 3 {
		opt.Effort = 2
	}
	b := m.Bounds()
	width, height := b.Dx(), b.Dy()
	if width < 1 || height < 1 || width > maxDimension || height > maxDimension {
		return errors.New("webp: image size out of range")
	}
	if !opt.Lossless {
		return encodeLossy(w, m, &opt)
	}
	p, stride, opaque := pix.NRGBA(m)
	argb := mem.Uint32.Get(width * height)
	par.Rows(height, 1+(1<<18)/width, opt.Workers, func(lo, hi int) {
		for y := lo; y < hi; y++ {
			pix.ToARGB(argb[y*width:(y+1)*width], p[y*stride:][:4*width])
		}
	})
	e := llEncoder{effort: opt.Effort, workers: opt.Workers}
	if width*height < 1<<15 {
		e.workers = 1
	}
	e.w.Put(0x2F, 8)
	e.w.Put(uint32(width-1), 14)
	e.w.Put(uint32(height-1), 14)
	if opaque {
		e.w.Put(0, 1)
	} else {
		e.w.Put(1, 1)
	}
	e.w.Put(0, 3)
	e.lossless(argb, width, height)
	data := e.w.Bits().B
	defer mem.Bytes.Put(data)
	return writeRIFF(w, chunk{"VP8L", data})
}

type chunk struct {
	id   string
	data []byte
}

func writeRIFF(w io.Writer, chunks ...chunk) error {
	size := 4
	for _, c := range chunks {
		size += 8 + len(c.data) + len(c.data)&1
	}
	if uint64(size) > 1<<32-10 {
		return errors.New("webp: image too large")
	}
	b := binary.LittleEndian.AppendUint32([]byte("RIFF"), uint32(size))
	b = append(b, "WEBP"...)
	for _, c := range chunks {
		b = append(b, c.id...)
		b = binary.LittleEndian.AppendUint32(b, uint32(len(c.data)))
		if _, err := w.Write(b); err != nil {
			return err
		}
		if _, err := w.Write(c.data); err != nil {
			return err
		}
		b = b[:0]
		if len(c.data)&1 == 1 {
			b = append(b, 0)
		}
	}
	if len(b) > 0 {
		_, err := w.Write(b)
		return err
	}
	return nil
}
