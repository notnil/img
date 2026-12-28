package jxl

import (
	"image"
	"image/color"

	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
	"github.com/notnil/img/internal/pix"
)

// EncodeOptions configures Encode.
type EncodeOptions struct {
	Lossless bool
	Distance float32 // from the original, where 1 is hard to see
	Effort   int     // 1 to 3
	Workers  int
}

func (w *bitWriter) size(width, height int) {
	small := width <= 256 && height <= 256 && width&7 == 0 && height&7 == 0
	dim := func(v int) {
		if small {
			w.bits(uint64(v/8-1), 5)
		} else {
			w.u32(uint32(v-1), wide(9), wide(13), wide(18), wide(30))
		}
	}
	w.flag(small)
	dim(height)
	w.bits(0, 3) // no fixed ratio
	dim(width)
}

func (w *bitWriter) depth(d Depth) {
	w.flag(false) // integers
	w.u32(uint32(d.Bits), val(8), val(10), val(12), from(6, 1))
}

// info writes everything before the first frame.
func (w *bitWriter) info(m *Info) {
	w.bits(0x0aff, 16)
	w.size(m.Width, m.Height)
	w.flag(false)
	w.flag(false) // no animation and so on
	w.depth(m.Depth)
	w.flag(m.Depth.Bits <= 12)
	w.u32(uint32(len(m.Extra)), val(0), val(1), from(4, 2), from(12, 1))
	for _, e := range m.Extra {
		w.flag(e.Depth.Bits == 8)
		if e.Depth.Bits != 8 {
			w.enum(uint32(e.Kind))
			w.depth(e.Depth)
			w.bits(0, 2) // full size
			w.bits(0, 2) // no name
			w.flag(false)
		}
	}
	w.flag(m.XYB)
	w.flag(!m.gray())
	if m.gray() {
		w.flag(false) // no ICC profile
		w.enum(SpaceGray)
		w.enum(WhiteD65)
		w.flag(false)
		w.enum(TransferSRGB)
		w.enum(1)
	}
	w.bits(0, 2) // no extensions
	w.flag(true) // default matrices
}

func (w *bitWriter) u64(v uint64) {
	switch {
	case v == 0:
		w.bits(0, 2)
	case v <= 16:
		w.bits(1, 2)
		w.bits(v-1, 4)
	default:
		w.bits(2, 2)
		w.bits(v-17, 8)
	}
}

// header writes the header of the only frame.
func (w *bitWriter) header(h *frameHeader, m *Info) {
	w.align()
	w.flag(false)
	w.bits(frameRegular, 2)
	w.flag(h.modular)
	w.u64(h.flags)
	if !m.XYB {
		w.flag(false)
	}
	w.bits(0, 2) // no upsampling
	for range m.Extra {
		w.bits(0, 2)
	}
	if h.modular {
		w.bits(uint64(h.groupShift), 2)
	} else if m.XYB {
		w.bits(uint64(h.xScale), 3)
		w.bits(uint64(h.bScale), 3)
	}
	w.bits(0, 2)  // one pass
	w.flag(false) // full size
	w.bits(blendReplace, 2)
	for range m.Extra {
		w.bits(blendReplace, 2)
	}
	w.flag(true) // the last one
	w.bits(0, 2) // no name
	w.flag(false)
	w.flag(h.gab)
	if h.gab {
		w.flag(false)
	}
	w.bits(uint64(h.epf), 2)
	if h.epf > 0 {
		w.bits(0, 3)
	}
	w.bits(0, 2)
	w.bits(0, 2)
}

// sections joins the parts of a frame.
func (w *bitWriter) sections(parts []bitWriter) {
	w.flag(false) // in order
	w.align()
	if len(parts) == 1 {
		parts[0].align()
	}
	for i := range parts {
		parts[i].align()
		w.u32(uint32(len(parts[i].buf)), wide(10), from(14, 1024), from(22, 17408), from(30, 4211712))
	}
	w.align()
	size := 0
	for i := range parts {
		size += len(parts[i].buf)
	}
	w.reserve(size)
	for i := range parts {
		w.buf = append(w.buf, parts[i].buf...)
		mem.Bytes.Put(parts[i].buf)
	}
}

// load splits an image into channels of integers.
func load(m image.Image, workers int) (*Info, []*channel) {
	b := m.Bounds()
	w, h := b.Dx(), b.Dy()
	info := &Info{Width: w, Height: h, Depth: Depth{Bits: 8}}
	var out []*channel
	add := func(n int) {
		for range n {
			out = append(out, newChannel(w, h, 0, 0))
		}
	}
	rows := func(fn func(y int)) {
		par.Rows(h, 1+(1<<16)/(w+1), workers, func(lo, hi int) {
			for y := lo; y < hi; y++ {
				fn(y)
			}
		})
	}
	switch m := m.(type) {
	case *image.Gray:
		info.Color.Space = SpaceGray
		add(1)
		rows(func(y int) {
			in := m.Pix[y*m.Stride:][:w]
			for x, v := range in {
				out[0].pix[y*w+x] = int32(v)
			}
		})
		return info, out
	case *image.Gray16:
		info.Color.Space, info.Depth.Bits = SpaceGray, 16
		add(1)
		rows(func(y int) {
			in, o := m.Pix[y*m.Stride:][:2*w], out[0].row(y)
			for x := range o {
				o[x] = int32(in[2*x])<<8 | int32(in[2*x+1])
			}
		})
		return info, out
	case *image.RGBA64, *image.NRGBA64:
		info.Depth.Bits = 16
		add(4)
		opaque := m.(interface{ Opaque() bool }).Opaque()
		var p []uint8
		var stride int
		plain := opaque
		if i, ok := m.(*image.NRGBA64); ok {
			p, stride, plain = i.Pix, i.Stride, true
		} else if i, ok := m.(*image.RGBA64); ok {
			p, stride = i.Pix, i.Stride
		}
		rows(func(y int) {
			in := p[y*stride:][:8*w]
			for x := range w {
				q := (*[8]uint8)(in[8*x:])
				var v [4]int32
				if plain {
					for c := range v {
						v[c] = int32(q[2*c])<<8 | int32(q[2*c+1])
					}
				} else {
					n := color.NRGBA64Model.Convert(m.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA64)
					v = [4]int32{int32(n.R), int32(n.G), int32(n.B), int32(n.A)}
				}
				for c := range v {
					out[c].pix[y*w+x] = v[c]
				}
			}
		})
		if opaque {
			return info, out[:3]
		}
	default:
		p, stride, opaque := pix.NRGBA(m)
		add(3)
		if !opaque {
			add(1)
		}
		rows(func(y int) {
			in := p[y*stride:][:4*w]
			r, g, b := out[0].row(y), out[1].row(y), out[2].row(y)
			for x := range r {
				q := (*[4]uint8)(in[4*x:])
				r[x], g[x], b[x] = int32(q[0]), int32(q[1]), int32(q[2])
			}
			if !opaque {
				a := out[3].row(y)
				for x := range a {
					a[x] = int32(in[4*x+3])
				}
			}
		})
		if opaque {
			return info, out
		}
	}
	info.Extra = []Extra{{Kind: ExtraAlpha, Depth: info.Depth}}
	return info, out
}

// Encode makes a codestream from an image of at least one pixel. The caller may
// recycle it.
func Encode(m image.Image, o EncodeOptions) []byte {
	info, channels := load(m, o.Workers)
	if o.Lossless {
		return encodeLossless(info, channels, &o)
	}
	return encodeLossy(info, channels, &o)
}
