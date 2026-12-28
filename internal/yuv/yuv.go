// Package yuv holds decoded planar pictures and turns them into images.
package yuv

import (
	"errors"

	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
)

// Plane is one component of a picture, one sample to a uint16 whatever the
// bit depth.
type Plane struct {
	Pix    []uint16
	Stride int
	W, H   int
}

// Row returns line y.
func (p *Plane) Row(y int) []uint16 { return p.Pix[y*p.Stride:][:p.W] }

// Frame is a picture of up to three components.
type Frame struct {
	W, H       int
	BitDepth   int
	SubX, SubY int
	Mono       bool
	FullRange  bool

	// Color description code points from ISO/IEC 23091-2, 2 if unspecified.
	Primaries, Transfer, Matrix int

	Planes [3]Plane
}

// Count returns the number of components.
func (f *Frame) Count() int {
	if f.Mono {
		return 1
	}
	return 3
}

func (f *Frame) sub(p int) (int, int) {
	if p == 0 {
		return 0, 0
	}
	return f.SubX, f.SubY
}

// Release recycles the planes of a frame that is no longer used, nor any frame
// cut from it.
func (f *Frame) Release() {
	for p := range f.Planes {
		mem.Uint16.Put(f.Planes[p].Pix)
		f.Planes[p] = Plane{}
	}
}

// New allocates the planes of a frame shaped like f but of another size.
func (f *Frame) New(w, h int) *Frame {
	g := *f
	g.W, g.H = w, h
	for p := range f.Count() {
		sx, sy := f.sub(p)
		pw, ph := (w+sx)>>sx, (h+sy)>>sy
		g.Planes[p] = Plane{Pix: mem.Uint16.Zeroed(pw * ph), Stride: pw, W: pw, H: ph}
	}
	return &g
}

// Extend returns a copy of f with its last column and row repeated to fill a
// larger size, and releases f.
func (f *Frame) Extend(w, h, workers int) *Frame {
	g := f.New(w, h)
	for p := range f.Count() {
		in, out := &f.Planes[p], &g.Planes[p]
		par.Rows(out.H, 256, workers, func(lo, hi int) {
			for y := lo; y < hi; y++ {
				row, from := out.Row(y), in.Row(min(y, in.H-1))
				copy(row, from)
				for x := in.W; x < out.W; x++ {
					row[x] = from[in.W-1]
				}
			}
		})
	}
	f.Release()
	return g
}

var errTile = errors.New("yuv: tiles of different kinds")

// Paste copies src into f with its top left corner at (x, y), cut to fit.
func (f *Frame) Paste(src *Frame, x, y int) error {
	if src.Mono && !f.Mono || src.BitDepth != f.BitDepth || !f.Mono && (src.SubX != f.SubX || src.SubY != f.SubY) {
		return errTile
	}
	for p := range f.Count() {
		sx, sy := f.sub(p)
		d, s := &f.Planes[p], &src.Planes[p]
		x0, y0 := x>>sx, y>>sy
		if x0 >= d.W {
			continue
		}
		for j := range min(s.H, d.H-y0) {
			copy(d.Row(y0 + j)[x0:], s.Row(j))
		}
	}
	return nil
}

// Subsampled reports whether the chroma planes are smaller than luma.
func (f *Frame) Subsampled() bool { return !f.Mono && f.SubX|f.SubY != 0 }

// Full returns a frame with chroma at full resolution, interpolated between
// sample centers.
func (f *Frame) Full(workers int) *Frame {
	if !f.Subsampled() {
		return f
	}
	g := *f
	g.SubX, g.SubY = 0, 0
	for p := 1; p < 3; p++ {
		src := &f.Planes[p]
		dst := Plane{Pix: mem.Uint16.Get(f.W * f.H), Stride: f.W, W: f.W, H: f.H}
		par.Rows(f.H, 16, workers, func(lo, hi int) {
			for y := lo; y < hi; y++ {
				f.chromaRow(dst.Row(y), src, y)
			}
		})
		g.Planes[p] = dst
	}
	return &g
}

func (f *Frame) chromaRow(dst []uint16, src *Plane, y int) {
	near := y >> f.SubY
	far := near
	if f.SubY != 0 {
		far = min(max(near+y&1*2-1, 0), src.H-1)
	}
	a, b := src.Row(near), src.Row(far)
	switch {
	case f.BitDepth > 12:
		deepRow(dst, a, b, f.SubX)
	case f.SubX == 0:
		sumRows(dst, a, b)
		quarter(dst)
	default:
		sum := mem.Uint16.Get(src.W)
		sumRows(sum, a, b)
		spread(dst, sum)
		mem.Uint16.Put(sum)
	}
}

// Orient is a counterclockwise rotation or a mirroring.
type Orient int

const (
	Rotate90 Orient = iota + 1
	Rotate180
	Rotate270
	FlipX // left to right
	FlipY // top to bottom
)

// Crop returns the part of f that starts at (x, y). Chroma positions must be
// whole.
func (f *Frame) Crop(x, y, w, h int) *Frame {
	if !f.Mono && (x&f.SubX != 0 || y&f.SubY != 0) {
		f = f.Full(0)
	}
	g := *f
	g.W, g.H = w, h
	for p := range f.Count() {
		sx, sy := f.sub(p)
		s := f.Planes[p]
		g.Planes[p] = Plane{
			Pix: s.Pix[y>>sy*s.Stride+x>>sx:], Stride: s.Stride,
			W: (w + sx) >> sx, H: (h + sy) >> sy,
		}
	}
	return &g
}

// Turn rotates or mirrors f.
func (f *Frame) Turn(o Orient, workers int) *Frame {
	quarter := o == Rotate90 || o == Rotate270
	// Moving an odd edge to the other side shifts chroma by half a sample, and
	// a quarter turn of 4:2:2 has no counterpart.
	if f.Subsampled() && (quarter && f.SubX != f.SubY ||
		(o == FlipX || o == Rotate180 || o == Rotate90) && f.SubX != 0 && f.W&1 != 0 ||
		(o == FlipY || o == Rotate180 || o == Rotate270) && f.SubY != 0 && f.H&1 != 0) {
		f = f.Full(workers)
	}
	w, h := f.W, f.H
	if quarter {
		w, h = h, w
	}
	g := f.New(w, h)
	for p := range f.Count() {
		d, s := &g.Planes[p], &f.Planes[p]
		par.Rows(d.H, 32, workers, func(lo, hi int) {
			for y := lo; y < hi; y++ {
				row := d.Row(y)
				switch o {
				case FlipY:
					copy(row, s.Row(s.H-1-y))
				case FlipX, Rotate180:
					k := y
					if o == Rotate180 {
						k = s.H - 1 - y
					}
					in := s.Row(k)
					for x := range row {
						row[x] = in[len(in)-1-x]
					}
				}
			}
			if !quarter {
				return
			}
			// Blocks keep the column walk in the cache.
			for x0 := 0; x0 < d.W; x0 += 16 {
				for y := lo; y < hi; y++ {
					row := d.Row(y)[x0:min(x0+16, d.W)]
					for x := range row {
						if o == Rotate90 {
							row[x] = s.Pix[(x0+x)*s.Stride+s.W-1-y]
						} else {
							row[x] = s.Pix[(s.H-1-x0-x)*s.Stride+y]
						}
					}
				}
			}
		})
	}
	return g
}
