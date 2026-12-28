package jxl

import (
	"image"
	"image/color"
)

// A writer stores finished rows in an image.
type writer struct {
	info    *Info
	alpha   int
	black   int
	spots   []int
	deep    bool
	single  bool // gray without alpha
	pix     []uint8
	stride  int
	w, h    int // of the canvas
	bpp     int
	premult bool
}

func (m *Info) deep() bool {
	a := m.Alpha()
	return m.Depth.Bits > 8 || a >= 0 && m.Extra[a].Depth.Bits > 8
}

// Size is the size after orientation.
func (m *Info) Size() (w, h int) {
	if m.Orientation > 4 {
		return m.Height, m.Width
	}
	return m.Width, m.Height
}

// ColorModel is that of the decoded image.
func (m *Info) ColorModel() color.Model {
	small := *m
	small.Width, small.Height = 1, 1
	_, i := newWriter(&small)
	return i.ColorModel()
}

func newWriter(m *Info) (*writer, image.Image) {
	o := &writer{info: m, alpha: m.Alpha(), black: -1, deep: m.deep(), w: m.Width, h: m.Height}
	for i, e := range m.Extra {
		switch e.Kind {
		case ExtraSpot:
			o.spots = append(o.spots, i)
		case ExtraBlack:
			o.black = i
		}
	}
	o.single = m.gray() && o.alpha < 0 && len(o.spots) == 0
	o.premult = o.alpha >= 0 && m.Extra[o.alpha].Premultiplied
	w, h := m.Size()
	r := image.Rect(0, 0, w, h)
	switch direct := o.alpha < 0 || o.premult; {
	case o.single && o.deep:
		i := image.NewGray16(r)
		o.pix, o.stride, o.bpp = i.Pix, i.Stride, 2
		return o, i
	case o.single:
		i := image.NewGray(r)
		o.pix, o.stride, o.bpp = i.Pix, i.Stride, 1
		return o, i
	case o.deep && direct:
		i := image.NewRGBA64(r)
		o.pix, o.stride, o.bpp = i.Pix, i.Stride, 8
		return o, i
	case o.deep:
		i := image.NewNRGBA64(r)
		o.pix, o.stride, o.bpp = i.Pix, i.Stride, 8
		return o, i
	case direct:
		i := image.NewRGBA(r)
		o.pix, o.stride, o.bpp = i.Pix, i.Stride, 4
		return o, i
	}
	i := image.NewNRGBA(r)
	o.pix, o.stride, o.bpp = i.Pix, i.Stride, 4
	return o, i
}

// place finds the first byte of row y and the distance between its pixels.
func (o *writer) place(y int) (at, step int) {
	x := 0
	w, h := o.w, o.h
	dx, dy := 0, 0
	switch o.info.Orientation {
	default:
		dx = 1
	case 2:
		x, dx = w-1, -1
	case 3:
		x, y, dx = w-1, h-1-y, -1
	case 4:
		y, dx = h-1-y, 1
	case 5:
		x, y, dy = y, 0, 1
	case 6:
		x, y, dy = h-1-y, 0, 1
	case 7:
		x, y, dy = h-1-y, w-1, -1
	case 8:
		x, y, dy = y, w-1, -1
	}
	return y*o.stride + x*o.bpp, dy*o.stride + dx*o.bpp
}

func to8(v float32) uint8 {
	if !(v > 0) {
		return 0
	}
	return uint8(min(v, 1)*255 + 0.5)
}

func to16(v float32) uint16 {
	if !(v > 0) {
		return 0
	}
	return uint16(min(v, 1)*65535 + 0.5)
}

// row stores the colors and extra channels of row y, which it may change.
func (o *writer) row(y int, rows [][]float32) {
	colors := o.info.colors()
	extra := rows[colors:]
	at, step := o.place(y)
	if o.single {
		for _, v := range rows[0] {
			if o.deep {
				u := to16(v)
				o.pix[at], o.pix[at+1] = uint8(u>>8), uint8(u)
			} else {
				o.pix[at] = to8(v)
			}
			at += step
		}
		return
	}
	var c [3][]float32
	copy(c[:], rows[:colors])
	if colors == 1 {
		c[1], c[2] = c[0], c[0]
		if len(o.spots) > 0 {
			c[1], c[2] = append([]float32{}, c[0]...), append([]float32{}, c[0]...)
		}
	}
	for _, i := range o.spots {
		s := &o.info.Extra[i].Spot
		for k, row := range c {
			for x, v := range extra[i] {
				row[x] += (s[k] - row[x]) * v * s[3]
			}
		}
	}
	if o.black >= 0 && colors == 3 {
		for _, row := range c {
			for x, v := range extra[o.black] {
				row[x] *= v
			}
		}
	}
	if o.alpha < 0 && !o.deep && step == 4 {
		packRow(o.pix[at:][:4*len(c[0])], c[0], c[1], c[2])
		return
	}
	var a []float32
	if o.alpha >= 0 {
		a = extra[o.alpha]
	}
	c[1], c[2] = c[1][:len(c[0])], c[2][:len(c[0])]
	for x := range c[0] {
		r, g, b, t := c[0][x], c[1][x], c[2][x], float32(1)
		if a != nil {
			t = a[x]
		}
		if o.premult {
			r, g, b = min(r, t), min(g, t), min(b, t)
		}
		if o.deep {
			p := (*[8]uint8)(o.pix[at:])
			for i, v := range [4]uint16{to16(r), to16(g), to16(b), to16(t)} {
				p[2*i], p[2*i+1] = uint8(v>>8), uint8(v)
			}
		} else {
			p := (*[4]uint8)(o.pix[at:])
			p[0], p[1], p[2], p[3] = to8(r), to8(g), to8(b), to8(t)
		}
		at += step
	}
}

func packRowScalar(p []uint8, r, g, b []float32) {
	g, b = g[:len(r)], b[:len(r)]
	for x := range r {
		q := (*[4]uint8)(p[4*x:])
		q[0], q[1], q[2], q[3] = to8(r[x]), to8(g[x]), to8(b[x]), 255
	}
}

// integers tells whether integerRow can be used.
func (o *writer) integers() bool {
	d := o.info.Depth
	if d.ExpBits != 0 || len(o.spots) > 0 || o.black >= 0 || o.premult {
		return false
	}
	a := o.alpha
	return d.Bits <= 16 && (a < 0 || o.info.Extra[a].Depth.ExpBits == 0 && o.info.Extra[a].Depth.Bits <= 16)
}

// levels maps samples of the given depth to bytes or words.
func (o *writer) levels(bits int) []uint16 {
	top := 1<<bits - 1
	out := 255
	if o.deep {
		out = 65535
	}
	if top == out {
		return nil
	}
	t := make([]uint16, top+1)
	for i := range t {
		t[i] = uint16((i*out*2 + top) / (2 * top))
	}
	return t
}

func (o *writer) integerRow(y int, rows [4][]int32, color, alpha []uint16) {
	at, step := o.place(y)
	limit := int32(255)
	if o.deep {
		limit = 65535
	}
	fit := func(v int32, t []uint16) uint16 {
		if t == nil {
			return uint16(min(max(v, 0), limit))
		}
		return t[min(max(v, 0), int32(len(t)-1))]
	}
	if o.single {
		for _, v := range rows[0] {
			u := fit(v, color)
			if o.deep {
				o.pix[at], o.pix[at+1] = uint8(u>>8), uint8(u)
			} else {
				o.pix[at] = uint8(u)
			}
			at += step
		}
		return
	}
	r := rows[0]
	g, b := rows[1][:len(r)], rows[2][:len(r)]
	a := rows[3]
	if !o.deep && step == 4 && color == nil && alpha == nil {
		p := o.pix[at:][:4*len(r)]
		if a == nil {
			packInts(p, r, g, b)
			return
		}
		a = a[:len(r)]
		for x := range r {
			q := (*[4]uint8)(p[4*x:])
			q[0], q[1] = uint8(min(max(r[x], 0), 255)), uint8(min(max(g[x], 0), 255))
			q[2], q[3] = uint8(min(max(b[x], 0), 255)), uint8(min(max(a[x], 0), 255))
		}
		return
	}
	for x := range r {
		c := [4]uint16{fit(r[x], color), fit(g[x], color), fit(b[x], color), uint16(limit)}
		if a != nil {
			c[3] = fit(a[x], alpha)
		}
		if o.deep {
			p := (*[8]uint8)(o.pix[at:])
			for i, v := range c {
				p[2*i], p[2*i+1] = uint8(v>>8), uint8(v)
			}
		} else {
			p := (*[4]uint8)(o.pix[at:])
			p[0], p[1], p[2], p[3] = uint8(c[0]), uint8(c[1]), uint8(c[2]), uint8(c[3])
		}
		at += step
	}
}

func packIntsScalar(p []uint8, r, g, b []int32) {
	g, b = g[:len(r)], b[:len(r)]
	for x := range r {
		q := (*[4]uint8)(p[4*x:])
		q[0], q[1] = uint8(min(max(r[x], 0), 255)), uint8(min(max(g[x], 0), 255))
		q[2], q[3] = uint8(min(max(b[x], 0), 255)), 255
	}
}
