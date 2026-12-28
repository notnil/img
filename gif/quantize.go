package gif

import (
	"image"
	"image/color"
	"math"

	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
	"github.com/notnil/img/internal/pix"
)

const minWork = 1 << 17 // pixels per goroutine

// Pixels, histograms and their occupied bins are recycled.
var (
	binPool   mem.Pool[bin]
	pointPool mem.Pool[point]
)

// exact returns m unchanged as a paletted image, stored in out, if it has at
// most n colours.
func exact(out, p []byte, stride, w, h, n int) *image.Paletted {
	const size = 1024
	var key [size]uint32
	var val [size]int16 // index + 1
	var pal []uint32
	last, lastIdx := uint32(0), byte(0)
	have := false
	for y := range h {
		row := p[y*stride:][:4*w]
		o := out[y*w:][:w]
		for x := range o {
			c := uint32(row[4*x]) | uint32(row[4*x+1])<<8 | uint32(row[4*x+2])<<16 | uint32(row[4*x+3])<<24
			if have && c == last {
				o[x] = lastIdx
				continue
			}
			have, last = true, c
			if c>>24 < 128 {
				c = 0
			} else {
				c |= 0xFF << 24
			}
			i := c * 0x9E3779B1 >> 22
			for val[i] != 0 && key[i] != c {
				i = (i + 1) % size
			}
			if val[i] == 0 {
				if len(pal) == n {
					return nil
				}
				pal = append(pal, c)
				key[i], val[i] = c, int16(len(pal))
			}
			lastIdx = byte(val[i] - 1)
			o[x] = lastIdx
		}
	}
	cp := make(color.Palette, len(pal))
	for i, c := range pal {
		cp[i] = color.RGBA{R: uint8(c), G: uint8(c >> 8), B: uint8(c >> 16), A: uint8(c >> 24)}
	}
	return &image.Paletted{Pix: out, Stride: w, Rect: image.Rect(0, 0, w, h), Palette: cp}
}

// Colours are counted in 5:6:5 bins that also keep the sums of their members.
type bin struct{ n, r, g, b uint32 }

func binOf(r, g, b byte) uint32 {
	return uint32(r>>3)<<11 | uint32(g>>2)<<5 | uint32(b>>3)
}

// point is an occupied bin: its mean colour and weight.
type point struct {
	c   [3]float32
	n   float32
	bin uint32
}

func histogram(p []byte, stride, w, h, workers int) (pts []point, transparent bool) {
	n := min(par.Workers(workers), max(1, w*h/minWork))
	hists := make([][]bin, n)
	clear := make([]bool, n)
	par.Each(n, workers, func(i int) {
		t := binPool.Zeroed(1 << 16)
		for y := h * i / n; y < h*(i+1)/n; y++ {
			row := p[y*stride:][:4*w]
			for ; len(row) >= 4; row = row[4:] {
				if row[3] < 128 {
					clear[i] = true
					continue
				}
				e := &t[binOf(row[0], row[1], row[2])]
				e.n++
				e.r += uint32(row[0])
				e.g += uint32(row[1])
				e.b += uint32(row[2])
			}
		}
		hists[i] = t
	})
	used := 0
	for i := range 1 << 16 {
		for _, t := range hists {
			if t[i].n > 0 {
				used++
				break
			}
		}
	}
	pts = pointPool.Get(used)[:0]
	for i := range 1 << 16 {
		var s [4]uint64
		for _, t := range hists {
			e := &t[i]
			s[0] += uint64(e.n)
			s[1] += uint64(e.r)
			s[2] += uint64(e.g)
			s[3] += uint64(e.b)
		}
		if s[0] > 0 {
			f := 1 / float64(s[0])
			pts = append(pts, point{[3]float32{float32(float64(s[1]) * f), float32(float64(s[2]) * f), float32(float64(s[3]) * f)}, float32(s[0]), uint32(i)})
		}
	}
	for _, t := range hists {
		binPool.Put(t)
	}
	for _, c := range clear {
		transparent = transparent || c
	}
	return pts, transparent
}

type box struct {
	pts  []point
	err  float64 // squared error if the box became one colour
	axis int
}

func newBox(pts []point) box {
	var n float64
	var s, q [3]float64
	for i := range pts {
		p := &pts[i]
		w := float64(p.n)
		n += w
		for a, v := range p.c {
			s[a] += w * float64(v)
			q[a] += w * float64(v) * float64(v)
		}
	}
	b := box{pts: pts}
	worst := -1.0
	for a := range 3 {
		v := q[a] - s[a]*s[a]/n
		b.err += v
		if v > worst {
			worst, b.axis = v, a
		}
	}
	return b
}

// split divides the box where the two halves have the least total error along
// its widest axis.
func (b box) split() (box, box, bool) {
	var cnt, sum [256]float64
	a := b.axis
	for i := range b.pts {
		p := &b.pts[i]
		v := int(p.c[a])
		cnt[v] += float64(p.n)
		sum[v] += float64(p.n) * float64(p.c[a])
	}
	var n, s float64
	for v := range cnt {
		n += cnt[v]
		s += sum[v]
	}
	var ln, ls float64
	best, cut := -1.0, -1
	for v := range 255 {
		ln += cnt[v]
		ls += sum[v]
		if ln == 0 || ln == n {
			continue
		}
		if g := ls*ls/ln + (s-ls)*(s-ls)/(n-ln); g > best {
			best, cut = g, v
		}
	}
	if cut < 0 {
		return b, b, false
	}
	i, j := 0, len(b.pts)
	for i < j {
		if int(b.pts[i].c[a]) <= cut {
			i++
		} else {
			j--
			b.pts[i], b.pts[j] = b.pts[j], b.pts[i]
		}
	}
	return newBox(b.pts[:i]), newBox(b.pts[i:]), true
}

// centers is a palette laid out for searching.
type centers struct {
	r, g, b [256]float32
	n       int
}

func (c *centers) nearest(p [3]float32) int {
	best, at := float32(math.MaxFloat32), 0
	r, g, b := c.r[:c.n], c.g[:c.n], c.b[:c.n]
	for i := range r {
		dr := r[i] - p[0]
		d := dr * dr
		if d >= best {
			continue
		}
		dg, db := g[i]-p[1], b[i]-p[2]
		if d += dg*dg + db*db; d < best {
			best, at = d, i
		}
	}
	return at
}

func palette(pts []point, n, workers int) *centers {
	boxes := []box{newBox(pts)}
	for len(boxes) < n {
		k := 0
		for i := range boxes {
			if boxes[i].err > boxes[k].err {
				k = i
			}
		}
		if boxes[k].err <= 0 {
			break
		}
		a, b, ok := boxes[k].split()
		if !ok {
			boxes[k].err = 0
			continue
		}
		boxes[k] = a
		boxes = append(boxes, b)
	}
	c := &centers{n: len(boxes)}
	type acc struct{ n, r, g, b float64 }
	set := func(i int, s acc) {
		if s.n > 0 {
			c.r[i], c.g[i], c.b[i] = float32(s.r/s.n), float32(s.g/s.n), float32(s.b/s.n)
		}
	}
	add := func(s *acc, p *point) {
		w := float64(p.n)
		s.n += w
		s.r += w * float64(p.c[0])
		s.g += w * float64(p.c[1])
		s.b += w * float64(p.c[2])
	}
	for i, b := range boxes {
		var s acc
		for j := range b.pts {
			add(&s, &b.pts[j])
		}
		set(i, s)
	}
	// Refine with a few rounds of k-means. The points are cut into a fixed
	// number of parts so that the sums do not depend on the worker count.
	const parts = 16
	for range 4 {
		var sums [parts][256]acc
		w := workers
		if len(pts) < 2048 {
			w = 1
		}
		par.Each(parts, w, func(k int) {
			for j := len(pts) * k / parts; j < len(pts)*(k+1)/parts; j++ {
				add(&sums[k][c.nearest(pts[j].c)], &pts[j])
			}
		})
		for i := range c.n {
			var s acc
			for k := range sums {
				v := sums[k][i]
				s.n += v.n
				s.r += v.r
				s.g += v.g
				s.b += v.b
			}
			set(i, s)
		}
	}
	return c
}

// quantize reduces m to at most n colours. The pixels of the result go back to
// mem.Bytes when it is no longer needed.
func quantize(m image.Image, n int, dither bool, workers int) *image.Paletted {
	w, h := m.Bounds().Dx(), m.Bounds().Dy()
	p, stride, opaque := pix.NRGBA(m)
	idx := mem.Bytes.Get(w * h)
	if e := exact(idx, p, stride, w, h, n); e != nil {
		return e
	}
	pts, transparent := histogram(p, stride, w, h, workers)
	transparent = transparent && !opaque
	colors := n
	if transparent {
		colors = max(1, n-1)
	}
	out := &image.Paletted{Pix: idx, Stride: w, Rect: image.Rect(0, 0, w, h)}
	defer pointPool.Put(pts)
	if len(pts) == 0 {
		clear(idx)
		out.Palette = color.Palette{color.RGBA{}}
		return out
	}
	c := palette(pts, colors, workers)
	round := func(v float32) uint8 { return uint8(min(max(v+0.5, 0), 255)) }
	for i := range c.n {
		out.Palette = append(out.Palette, color.RGBA{R: round(c.r[i]), G: round(c.g[i]), B: round(c.b[i]), A: 0xFF})
	}
	clearIdx := byte(0)
	if transparent && n > 1 {
		clearIdx = byte(c.n)
		out.Palette = append(out.Palette, color.RGBA{})
	}

	lut := mem.Bytes.Get(1 << 16)
	defer mem.Bytes.Put(lut)
	par.Rows(len(pts), 1024, workers, func(lo, hi int) {
		for i := lo; i < hi; i++ {
			lut[pts[i].bin] = uint8(c.nearest(pts[i].c))
		}
	})
	if !dither {
		par.Rows(h, 1+minWork/w, workers, func(lo, hi int) {
			for y := lo; y < hi; y++ {
				in, o := p[y*stride:][:4*w], out.Pix[y*w:][:w]
				for x := range o {
					v := in[4*x : 4*x+4 : 4*x+4]
					o[x] = lut[binOf(v[0], v[1], v[2])]
					if v[3] < 128 {
						o[x] = clearIdx
					}
				}
			}
		})
		return out
	}

	// Floyd-Steinberg reaches colours that are not in the image, so bins are
	// resolved when they are first needed.
	known := make([]bool, 1<<16)
	for _, q := range pts {
		known[q.bin] = true
	}
	var pal [256][3]int32
	for i := range c.n {
		pal[i] = [3]int32{int32(round(c.r[i])), int32(round(c.g[i])), int32(round(c.b[i]))}
	}
	cur, next := make([][3]int32, w+2), make([][3]int32, w+2)
	for y := range h {
		in, o := p[y*stride:][:4*w], out.Pix[y*w:][:w]
		for x := range o {
			if in[4*x+3] < 128 {
				o[x] = clearIdx
				continue
			}
			var v [3]int32
			for a := range 3 {
				v[a] = min(max(int32(in[4*x+a])+(cur[x+1][a]+8)>>4, 0), 255)
			}
			b := binOf(byte(v[0]), byte(v[1]), byte(v[2]))
			if !known[b] {
				known[b] = true
				lut[b] = uint8(c.nearest([3]float32{float32(b>>11<<3 + 4), float32(b>>5&63<<2 + 2), float32(b&31<<3 + 4)}))
			}
			o[x] = lut[b]
			q := &pal[lut[b]]
			for a := range 3 {
				e := v[a] - q[a]
				cur[x+2][a] += e * 7
				next[x][a] += e * 3
				next[x+1][a] += e * 5
				next[x+2][a] += e
			}
		}
		cur, next = next, cur
		clear(next)
	}
	return out
}
