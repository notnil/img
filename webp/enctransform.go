package webp

import (
	"math"
	"slices"

	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
)

// lossless writes the transforms and pixels of an image. It takes p, which goes
// back to mem.Uint32.
func (e *llEncoder) lossless(p []uint32, w, h int) {
	if pal := findPalette(p); pal != nil {
		e.paletted(p, w, h, pal)
		return
	}
	spatial := e.preferSpatial(p, w, h)
	if spatial {
		e.w.Put(1, 1)
		e.w.Put(transGreen, 2)
		par.Rows(h, 1+(1<<16)/w, e.workers, func(lo, hi int) {
			for i, v := range p[lo*w : hi*w] {
				p[lo*w+i] = subGreen(v)
			}
		})
		q := e.predict(p, w, h)
		mem.Uint32.Put(p)
		p = q
		if e.effort > 1 {
			e.crossColor(p, w, h)
		}
	}
	e.w.Put(0, 1)
	e.image(p, w, true)
	mem.Uint32.Put(p)
}

func subGreen(v uint32) uint32 {
	g := v >> 8 & 0xFF
	return subPixels(v, g<<16|g)
}

// findPalette returns the colours of an image that has at most 256, sorted.
func findPalette(p []uint32) []uint32 {
	const size = 1024
	var key [size]uint32
	var used [size]bool
	var pal []uint32
	last := ^p[0]
	for _, v := range p {
		if v == last {
			continue
		}
		last = v
		i := v * cacheMul >> 22
		for used[i] && key[i] != v {
			i = (i + 1) % size
		}
		if !used[i] {
			if len(pal) == 256 {
				return nil
			}
			used[i], key[i] = true, v
			pal = append(pal, v)
		}
	}
	slices.Sort(pal)
	return pal
}

func (e *llEncoder) paletted(p []uint32, w, h int, pal []uint32) {
	e.w.Put(1, 1)
	e.w.Put(transPalette, 2)
	e.w.Put(uint32(len(pal)-1), 8)
	delta := make([]uint32, len(pal))
	for i, v := range pal {
		delta[i] = v
		if i > 0 {
			delta[i] = subPixels(v, pal[i-1])
		}
	}
	e.image(delta, len(pal), false)
	index := make(map[uint32]uint32, len(pal))
	for i, v := range pal {
		index[v] = uint32(i)
	}
	bits := 0
	switch {
	case len(pal) <= 2:
		bits = 3
	case len(pal) <= 4:
		bits = 2
	case len(pal) <= 16:
		bits = 1
	}
	cw := subSize(w, bits)
	out := mem.Uint32.Zeroed(cw * h)
	par.Rows(h, 1+(1<<16)/w, e.workers, func(lo, hi int) {
		last, lastIdx := pal[0], uint32(0)
		for y := lo; y < hi; y++ {
			row := out[y*cw : (y+1)*cw]
			for x, v := range p[y*w : (y+1)*w] {
				if v != last {
					last, lastIdx = v, index[v]
				}
				k := x & (1<<bits - 1)
				row[x>>bits] |= 0xFF000000 | lastIdx<<(8+k*(8>>bits))
			}
		}
	})
	mem.Uint32.Put(p)
	e.w.Put(0, 1)
	e.image(out, cw, true)
	mem.Uint32.Put(out)
}

// preferSpatial guesses whether prediction helps. Drawings and screenshots
// often compress better without it.
func (e *llEncoder) preferSpatial(p []uint32, w, h int) bool {
	step := 1 + w*h>>20
	var direct, spatial [4][256]uint32
	n := 0
	for y := step; y < h; y += step {
		row, up := p[y*w:(y+1)*w], p[(y-1)*w:y*w]
		for x := 1; x < w; x++ {
			v := row[x]
			if v == row[x-1] || v == up[x] {
				continue
			}
			n++
			d := subPixels(subGreen(v), average(subGreen(row[x-1]), subGreen(up[x])))
			for c := range 4 {
				direct[c][v>>(8*c)&0xFF]++
				spatial[c][d>>(8*c)&0xFF]++
			}
		}
	}
	if n == 0 {
		return false
	}
	var a, b float32
	for c := range 4 {
		a += entropy(direct[c][:])
		b += entropy(spatial[c][:])
	}
	// Repeated colours make copies and the colour cache work, but only
	// without prediction.
	seen := n * step * 8 / (w * h)
	if seen < 1 {
		b *= 1.6
	}
	return b < a
}

// residuals stores the differences between n pixels and their prediction in
// dst. cur starts at the left neighbour of the first pixel and up at its top
// left one.
func residuals(dst []uint32, mode int, cur, up []uint32) {
	n := len(dst)
	l, c := cur[:n], cur[1:n+1]
	tl, t, tr := up[:n], up[1:n+1], up[2:n+2]
	switch mode {
	case 0:
		for i, v := range c {
			dst[i] = subPixels(v, 0xFF000000)
		}
	case 1:
		for i, v := range c {
			dst[i] = subPixels(v, l[i])
		}
	case 2:
		for i, v := range c {
			dst[i] = subPixels(v, t[i])
		}
	case 3:
		for i, v := range c {
			dst[i] = subPixels(v, tr[i])
		}
	case 4:
		for i, v := range c {
			dst[i] = subPixels(v, tl[i])
		}
	case 5:
		for i, v := range c {
			dst[i] = subPixels(v, average(average(l[i], tr[i]), t[i]))
		}
	case 6:
		for i, v := range c {
			dst[i] = subPixels(v, average(l[i], tl[i]))
		}
	case 7:
		for i, v := range c {
			dst[i] = subPixels(v, average(l[i], t[i]))
		}
	case 8:
		for i, v := range c {
			dst[i] = subPixels(v, average(tl[i], t[i]))
		}
	case 9:
		for i, v := range c {
			dst[i] = subPixels(v, average(t[i], tr[i]))
		}
	case 10:
		for i, v := range c {
			dst[i] = subPixels(v, average(average(l[i], tl[i]), average(t[i], tr[i])))
		}
	case 11:
		for i, v := range c {
			ls, ts, tls := spreadPixel(l[i]), spreadPixel(t[i]), spreadPixel(tl[i])
			if absSum(ts, tls) >= absSum(ls, tls) {
				dst[i] = subPixels(v, t[i])
			} else {
				dst[i] = subPixels(v, l[i])
			}
		}
	case 12:
		for i, v := range c {
			dst[i] = subPixels(v, joinPixel(clampFull(spreadPixel(l[i]), spreadPixel(t[i]), spreadPixel(tl[i]))))
		}
	case 13:
		for i, v := range c {
			dst[i] = subPixels(v, joinPixel(clampHalf(spreadPixel(l[i]), spreadPixel(t[i]), spreadPixel(tl[i]))))
		}
	}
}

// priceTable gives the cost of each residual byte in sixteenths of a bit, for
// blue, green, red and alpha.
type priceTable [4][256]uint16

func (t *priceTable) of(p []uint32) int {
	s := 0
	for _, v := range p {
		s += int(t[0][v&0xFF]) + int(t[1][v>>8&0xFF]) + int(t[2][v>>16&0xFF]) + int(t[3][v>>24])
	}
	return s
}

func guessPrices() *priceTable {
	t := new(priceTable)
	for c := range t {
		for v := range t[c] {
			t[c][v] = uint16(16 * (1.5*math.Log2(1+math.Abs(float64(int8(v)))) + 0.5))
		}
		t[c][0] = 4
	}
	return t
}

func (e *llEncoder) measure(p []uint32) *priceTable {
	parts := 16
	hists := make([][4][256]uint32, parts)
	par.Each(parts, e.workers, func(k int) {
		h := &hists[k]
		for _, v := range p[len(p)*k/parts : len(p)*(k+1)/parts] {
			h[0][v&0xFF]++
			h[1][v>>8&0xFF]++
			h[2][v>>16&0xFF]++
			h[3][v>>24]++
		}
	})
	t := new(priceTable)
	for c := range t {
		l := log2(uint32(len(p)) + 1)
		for v := range t[c] {
			n := uint32(0)
			for k := range hists {
				n += hists[k][c][v]
			}
			b := l + 2
			if n != 0 {
				b = l - log2(n)
			}
			t[c][v] = uint16(16 * b)
		}
	}
	return t
}

// predict replaces pixels by their differences from a prediction whose kind is
// chosen for every tile.
func (e *llEncoder) predict(p []uint32, w, h int) []uint32 {
	bits := 4
	for subSize(w, bits)*subSize(h, bits) > 1<<16 {
		bits++
	}
	tw, th := subSize(w, bits), subSize(h, bits)
	modes := make([]uint8, tw*th)
	list := []int{1, 2, 7, 11, 12}
	passes := 1
	if e.effort > 1 {
		list = []int{11, 12, 13, 7, 1, 2, 3, 4, 5, 6, 8, 9, 10}
		passes = 2
	}
	out := mem.Uint32.Get(len(p))
	prices := guessPrices()
	for pass := range passes {
		par.Each(th, e.workers, func(ty int) {
			buf := mem.Uint32.Get(1 << bits)
			defer mem.Uint32.Put(buf)
			for tx := range tw {
				k := ty*tw + tx
				x0, x1 := max(1, tx<<bits), min((tx+1)<<bits, w)
				if x0 >= x1 {
					continue
				}
				best := math.MaxInt
				for _, m := range list {
					cost := 0
					// A tile that agrees with its neighbours costs less.
					if tx > 0 && int(modes[k-1]) != m {
						cost += 32
					}
					for y := max(1, ty<<bits); y < min((ty+1)<<bits, h) && cost < best; y++ {
						d := buf[:x1-x0]
						i := y*w + x0
						residuals(d, m, p[i-1:i+x1-x0], p[i-w-1:i-w+x1-x0+1])
						cost += prices.of(d)
					}
					if cost < best {
						best = cost
						modes[k] = uint8(m)
					}
				}
			}
			for y := ty << bits; y < min((ty+1)<<bits, h); y++ {
				row := p[y*w : (y+1)*w]
				if y == 0 {
					out[0] = subPixels(row[0], 0xFF000000)
					for x := 1; x < w; x++ {
						out[x] = subPixels(row[x], row[x-1])
					}
					continue
				}
				out[y*w] = subPixels(row[0], p[(y-1)*w])
				for tx := range tw {
					x0, x1 := max(1, tx<<bits), min((tx+1)<<bits, w)
					if x0 < x1 {
						i := y*w + x0
						residuals(out[i:i+x1-x0], int(modes[ty*tw+tx]), p[i-1:i+x1-x0], p[i-w-1:i-w+x1-x0+1])
					}
				}
			}
		})
		if pass+1 < passes {
			prices = e.measure(out)
		}
	}
	e.w.Put(1, 1)
	e.w.Put(transPredictor, 2)
	e.w.Put(uint32(bits-2), 3)
	img := make([]uint32, len(modes))
	for i, m := range modes {
		img[i] = 0xFF000000 | uint32(m)<<8
	}
	e.image(img, tw, false)
	return out
}

// crossColor removes what is left of the correlation between channels.
func (e *llEncoder) crossColor(p []uint32, w, h int) {
	bits := 5
	for subSize(w, bits)*subSize(h, bits) > 1<<14 {
		bits++
	}
	tw, th := subSize(w, bits), subSize(h, bits)
	codes := make([]uint32, tw*th)
	prices := e.measure(p)
	par.Each(th, e.workers, func(ty int) {
		for tx := range tw {
			x0, x1 := tx<<bits, min((tx+1)<<bits, w)
			y0, y1 := ty<<bits, min((ty+1)<<bits, h)
			code := func(m [3]int) uint32 {
				return 0xFF000000 | uint32(uint8(m[2]))<<16 | uint32(uint8(m[1]))<<8 | uint32(uint8(m[0]))
			}
			cost := func(m [3]int) int {
				g2r, g2b, r2b := int8(m[0]), int8(m[1]), int8(m[2])
				s := 0
				for y := y0; y < y1; y++ {
					for _, v := range p[y*w+x0 : y*w+x1] {
						g, r := int8(v>>8), int8(v>>16)
						s += int(prices[2][uint8(v>>16-colorDelta(g2r, g))])
						s += int(prices[0][uint8(v-colorDelta(g2b, g)-colorDelta(r2b, r))])
					}
				}
				for _, v := range m {
					if v != 0 {
						s += 48
					}
				}
				return s
			}
			// Start from a least squares fit.
			var gg, gr, gb, rr, rb float64
			for y := y0; y < y1; y++ {
				for _, v := range p[y*w+x0 : y*w+x1] {
					g, r, b := float64(int8(v>>8)), float64(int8(v>>16)), float64(int8(v))
					gg += g * g
					gr += g * r
					gb += g * b
					rr += r * r
					rb += r * b
				}
			}
			clampCode := func(v float64) int { return int(math.Round(min(max(v*32, -127), 127))) }
			best := [3]int{}
			low := cost(best)
			var fit [3]int
			if gg > 0 {
				fit[0] = clampCode(gr / gg)
			}
			if det := gg*rr - gr*gr; det > 1e-6*gg*rr && det > 0 {
				fit[1], fit[2] = clampCode((gb*rr-rb*gr)/det), clampCode((rb*gg-gb*gr)/det)
			} else if gg > 0 {
				fit[1] = clampCode(gb / gg)
			}
			for _, m := range [][3]int{fit, {fit[0], 0, 0}, {0, fit[1], fit[2]}, {fit[0] / 2, fit[1] / 2, fit[2] / 2}} {
				if c := cost(m); c < low {
					best, low = m, c
				}
			}
			codes[ty*tw+tx] = code(best)
			if best == [3]int{} {
				continue
			}
			g2r, g2b, r2b := int8(best[0]), int8(best[1]), int8(best[2])
			for y := y0; y < y1; y++ {
				row := p[y*w+x0 : y*w+x1]
				for i, v := range row {
					g, r := int8(v>>8), int8(v>>16)
					red := v>>16 - colorDelta(g2r, g)
					blue := v - colorDelta(g2b, g) - colorDelta(r2b, r)
					row[i] = v&0xFF00FF00 | red&0xFF<<16 | blue&0xFF
				}
			}
		}
	})
	e.w.Put(1, 1)
	e.w.Put(transColor, 2)
	e.w.Put(uint32(bits-2), 3)
	e.image(codes, tw, false)
}
