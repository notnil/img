package jxl

import (
	"image"

	"github.com/notnil/img/internal/par"
)

// Options tune decoding.
type Options struct {
	Workers int
	// All asks for every frame of an animation.
	All bool
	// MaxPixels bounds the size of images and frames, if positive.
	MaxPixels int
}

// Result is a decoded file.
type Result struct {
	Info   *Info
	Images []image.Image
	Delays []float64 // seconds
	Loops  int
}

type decoder struct {
	info    *Info
	opt     Options
	refs    [4]*canvas
	before  [4]*canvas
	dc      [5]*canvas
	visible int
	hidden  int
	res     *Result
}

// ReadInfo reads the headers of a codestream.
func ReadInfo(data []byte) (m *Info, err error) {
	defer catch(&err)
	return readInfo(&bitReader{data: data}), nil
}

// Decode decodes a codestream.
func Decode(data []byte, opt Options) (res *Result, err error) {
	defer catch(&err)
	r := &bitReader{data: data}
	m := readInfo(r)
	if m.Color.HasICC {
		m.Color.ICC = readICC(r)
	}
	d := &decoder{info: m, opt: opt, res: &Result{Info: m, Loops: int(m.loops)}}
	d.limit(m.Width, m.Height)
	if m.preview[0] > 0 {
		h := readFrameHeader(r, m, m.preview[0], m.preview[1])
		readSections(r, h.sections())
	}
	for {
		h := readFrameHeader(r, m, m.Width, m.Height)
		d.limit(h.w, h.h)
		done := d.frame(h, readSections(r, h.sections()))
		if done || h.last {
			break
		}
	}
	if len(d.res.Images) == 0 {
		fail("no frame to show")
	}
	return d.res, nil
}

func (d *decoder) limit(w, h int) {
	if d.opt.MaxPixels > 0 && int64(w)*int64(h) > int64(d.opt.MaxPixels) {
		fail("image of %d by %d pixels is too large", w, h)
	}
}

// frame decodes one frame and reports whether to stop.
func (d *decoder) frame(h *frameHeader, sections []*bitReader) bool {
	m := d.info
	if h.visible() {
		d.visible++
		d.hidden = 0
	} else {
		d.hidden++
	}
	f := &frame{
		info: m, header: h, workers: d.opt.Workers, before: &d.before, visible: d.visible, hidden: d.hidden,
	}
	f.decode(sections, d.dc[min(int(h.dcLevel), 4)])
	w, ht := h.canvasSize()
	full := w == m.Width && ht == m.Height && h.x0 == 0 && h.y0 == 0 && h.blend.mode == blendReplace
	for _, b := range h.extraBlend {
		full = full && b.mode == blendReplace
	}
	show := h.visible()
	colors := m.colors()

	var saved, out *canvas
	keep := h.referenceable && !h.saveBefore
	switch {
	case h.kind == frameDC, h.referenceable && h.saveBefore:
		n := colors
		if m.XYB || h.ycbcr || f.lossy != nil {
			n = 3
		}
		saved = newCanvas(w, ht, n+len(m.Extra))
	}
	if h.kind == frameDC {
		f.render(saved.store)
		f.release()
		d.dc[h.dcLevel-1] = saved
		return false
	}
	if saved != nil {
		d.before[h.saveAs] = saved
	}
	if !show && !keep {
		if saved != nil {
			f.render(saved.store)
		}
		f.release()
		return false
	}
	var o *writer
	var img image.Image
	if show {
		o, img = newWriter(m)
	}
	if direct := full && show && !keep; direct && saved == nil && f.integers() && o.integers() {
		f.writeIntegers(o)
		f.release()
	} else {
		if !direct {
			out = newCanvas(w, ht, colors+len(m.Extra))
		}
		var conv *converter
		if m.XYB {
			conv = m.converter()
		}
		f.render(func(y int, rows [][]float32) {
			if saved != nil {
				saved.store(y, rows)
			}
			switch {
			case h.ycbcr:
				rowYCbCr(rows[0], rows[1], rows[2])
			case conv != nil:
				conv.row(rows[0], rows[1], rows[2])
			}
			if extra := len(rows) - len(m.Extra); extra != colors {
				rows = append(rows[:colors:colors], rows[extra:]...)
			}
			if direct {
				o.row(y, rows)
			} else {
				out.store(y, rows)
			}
		})
		f.release()
		if !direct {
			if !full {
				out = d.compose(h, out)
			}
			if show {
				par.Rows(m.Height, 16, d.opt.Workers, func(lo, hi int) {
					rows := make([][]float32, len(out.planes))
					for i := range rows {
						rows[i] = make([]float32, m.Width)
					}
					for y := lo; y < hi; y++ {
						for i := range rows {
							copy(rows[i], out.planes[i].row(y))
						}
						o.row(y, rows)
					}
				})
			}
			if h.referenceable {
				d.refs[h.saveAs] = out
			}
		}
	}
	if show {
		d.res.Images = append(d.res.Images, img)
		delay := 0.0
		if m.animated && m.ticks[0] > 0 {
			delay = float64(h.duration) * float64(m.ticks[1]) / float64(m.ticks[0])
		}
		d.res.Delays = append(d.res.Delays, delay)
	}
	return show && !d.opt.All
}

func (c *canvas) store(y int, rows [][]float32) {
	for i, r := range rows {
		copy(c.planes[i].row(y), r)
	}
}

// compose blends a frame with the ones that it refers to.
func (d *decoder) compose(h *frameHeader, in *canvas) *canvas {
	m := d.info
	colors := m.colors()
	out := newCanvas(m.Width, m.Height, colors+len(m.Extra))
	modes := make([]patchBlend, 1+len(m.Extra))
	source := func(i int) *blending {
		if i == 0 {
			return &h.blend
		}
		return &h.extraBlend[i-1]
	}
	for i := range modes {
		b := source(i)
		modes[i] = patchBlend{alpha: b.alpha, clamp: b.clamp}
		modes[i].mode = [5]int{patchReplace, patchAdd, patchOver, patchWeightedAdd, patchMultiply}[b.mode]
	}
	x0, x1 := max(h.x0, 0), min(h.x0+in.w, m.Width)
	par.Rows(m.Height, 16, d.opt.Workers, func(lo, hi int) {
		b := blender{colors: colors, extra: m.Extra}
		bg, fg := make([][]float32, len(out.planes)), make([][]float32, len(out.planes))
		for y := lo; y < hi; y++ {
			for i := range out.planes {
				if ref := d.refs[source(max(i-colors+1, 0)).source]; ref != nil {
					copy(out.planes[i].row(y), ref.planes[i].row(y))
				}
			}
			if fy := y - h.y0; fy >= 0 && fy < in.h && x0 < x1 {
				for i := range bg {
					bg[i] = out.planes[i].row(y)[x0:x1]
					fg[i] = in.planes[i].row(fy)[x0-h.x0:]
				}
				b.blend(bg, fg, x1-x0, modes)
			}
		}
	})
	return out
}

func (f *frame) writeIntegers(o *writer) {
	m := f.info
	color := o.levels(m.Depth.Bits)
	var alpha []uint16
	ch := f.mod.channels
	n := m.colors()
	var a *channel
	if o.alpha >= 0 {
		alpha = o.levels(m.Extra[o.alpha].Depth.Bits)
		a = ch[n+o.alpha]
	}
	f.rows(m.Height, func(lo, hi int) {
		for y := lo; y < hi; y++ {
			var rows [4][]int32
			for c := range 3 {
				rows[c] = ch[min(c, n-1)].row(y)
			}
			if a != nil {
				rows[3] = a.row(y)
			}
			o.integerRow(y, rows, color, alpha)
		}
	})
}
