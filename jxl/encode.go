package jxl

import (
	"errors"
	"image"
	"io"

	"github.com/notnil/img/internal/jxl"
	"github.com/notnil/img/internal/mem"
)

// DefaultQuality is used when Options.Quality is zero.
const DefaultQuality = 90

// Options configures Encode. A nil pointer selects lossy compression with the
// default quality.
type Options struct {
	// Lossless keeps every sample, including the color of transparent pixels.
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

// distance maps a quality to the distance that libjxl uses for it.
func distance(q int) float32 {
	d := float32(100 - q)
	if q >= 30 {
		return max(0.1+d*0.09, 0.1)
	}
	v := float32(q)
	return 53.0/3000*v*v - 23.0/20*v + 25
}

// Encode writes m to w in JPEG XL format. Gray images and those with 16 bits
// per sample stay what they are.
func Encode(w io.Writer, m image.Image, o *Options) error {
	if o == nil {
		o = &Options{}
	}
	q := o.Quality
	if q == 0 {
		q = DefaultQuality
	}
	if q < 1 || q > 100 {
		return errors.New("jxl: quality out of range")
	}
	effort := o.Effort
	if effort == 0 {
		effort = 2
	}
	if effort < 1 || effort > 3 {
		return errors.New("jxl: effort out of range")
	}
	if b := m.Bounds(); b.Empty() || b.Dx() > 1<<30 || b.Dy() > 1<<30 {
		return errors.New("jxl: bad image size")
	}
	data := jxl.Encode(m, jxl.EncodeOptions{
		Lossless: o.Lossless, Distance: distance(q), Effort: effort, Workers: o.Workers,
	})
	_, err := w.Write(data)
	mem.Bytes.Put(data)
	return err
}
