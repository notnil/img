package webp

// target returns where pixels of a width of w go before a palette, if there is
// one, widens the rows.
func (d *llDecoder) target(out []uint32, w int) []uint32 {
	if w == d.w {
		return out
	}
	return d.argb
}

// alone counts the transforms, from the last one, that treat every pixel alone.
func (d *llDecoder) alone() (n int) {
	for n < len(d.trans) {
		if k := d.trans[len(d.trans)-1-n].kind; k != transGreen && k != transColor {
			break
		}
		n++
	}
	return n
}

// inverseAlone copies rows lo to hi-1 of raw, which is w pixels wide, to where
// the transforms work on them, and undoes the first ones. raw itself is still
// needed for back references.
func (d *llDecoder) inverseAlone(out, raw []uint32, w, lo, hi int) {
	last := len(d.trans) - 1
	if d.trans[last].kind == transPalette {
		return
	}
	if w != d.w && d.argb == nil {
		d.argb = make([]uint32, w*d.h)
	}
	cur := d.target(out, w)
	n := d.alone()
	if n == 0 {
		copy(cur[lo*w:hi*w], raw[lo*w:hi*w])
	}
	for y := lo; y < hi && n > 0; y++ {
		row := cur[y*w : (y+1)*w]
		copy(row, raw[y*w:])
		for i := last; i > last-n; i-- {
			d.inversePixels(&d.trans[i], row, y)
		}
	}
}

func (d *llDecoder) inversePixels(t *transform, row []uint32, y int) {
	if t.kind == transGreen {
		addGreen(row)
		return
	}
	tw := subSize(len(row), t.bits)
	for _, c := range t.data[y>>t.bits*tw:][:tw] {
		n := min(len(row), 1<<t.bits)
		addColor(row[:n], c)
		row = row[n:]
	}
}

// inverseRest undoes the other transforms and writes the result to out.
func (d *llDecoder) inverseRest(out, raw []uint32, w, lo, hi int) {
	cur, cw := raw, w
	last := len(d.trans) - 1
	if d.trans[last].kind != transPalette {
		cur = d.target(out, w)
	}
	for i := last - d.alone(); i >= 0; i-- {
		t := &d.trans[i]
		switch t.kind {
		case transPredictor:
			d.predictRows(t, cur, cw, lo, hi, i > 0)
		case transPalette:
			ow := t.w
			for y := lo; y < hi; y++ {
				dst, src := out[y*ow:(y+1)*ow], cur[y*cw:(y+1)*cw]
				expandPalette(dst, src, t)
			}
			cur, cw = out, ow
		default:
			for y := lo; y < hi; y++ {
				d.inversePixels(t, cur[y*cw:(y+1)*cw], y)
			}
		}
	}
}

// predictRows undoes the predictor transform. If another transform changes the
// pixels afterwards, the last row is saved for the next call.
func (d *llDecoder) predictRows(t *transform, cur []uint32, w, lo, hi int, save bool) {
	tw := subSize(w, t.bits)
	for y := lo; y < hi; y++ {
		if y == 0 {
			cur[0] = addPixels(cur[0], 0xFF000000)
			for x := 1; x < w; x++ {
				cur[x] = addPixels(cur[x], cur[x-1])
			}
			continue
		}
		modes := t.data[y>>t.bits*tw:][:tw]
		// The pixel after the end of the row above is the first one of this
		// row, as the format wants.
		p := cur[(y-1)*w : (y+1)*w]
		saved := save && y == lo
		if saved {
			p = d.above
			copy(p[w:], cur[y*w:(y+1)*w])
		}
		p[w] = addPixels(p[w], p[0])
		x := 1
		for i, m := range modes {
			end := min((i+1)<<t.bits, w)
			if x < end {
				unpredict(int(m>>8&15), p[x-1:w+end], w, end-x)
				x = end
			}
		}
		if saved {
			copy(cur[y*w:(y+1)*w], p[w:])
		}
	}
	if save {
		if d.above == nil {
			d.above = make([]uint32, 2*w)
		}
		copy(d.above, cur[(hi-1)*w:hi*w])
	}
}

func expandPalette(dst, src []uint32, t *transform) {
	pal := (*[256]uint32)(t.data)
	if t.bits == 0 {
		for x, v := range src {
			dst[x] = pal[v>>8&0xFF]
		}
		return
	}
	per := 1 << t.bits
	width := 8 >> t.bits
	mask := uint32(1)<<width - 1
	for _, v := range src {
		v = v >> 8 & 0xFF
		n := min(per, len(dst))
		for x := range dst[:n] {
			dst[x] = pal[v&mask]
			v >>= width
		}
		dst = dst[n:]
	}
}

// addPixels adds the four channels modulo 256.
func addPixels(a, b uint32) uint32 {
	return (a&0xFF00FF00+b&0xFF00FF00)&0xFF00FF00 | (a&0x00FF00FF+b&0x00FF00FF)&0x00FF00FF
}

func subPixels(a, b uint32) uint32 {
	return (a|0x00FF00FF-b&0xFF00FF00)&0xFF00FF00 | (a|0xFF00FF00-b&0x00FF00FF)&0x00FF00FF
}

func average(a, b uint32) uint32 { return a&b + (a^b)&0xFEFEFEFE>>1 }

func addGreenScalar(p []uint32) {
	for i, v := range p {
		g := v >> 8 & 0xFF
		p[i] = v&0xFF00FF00 | (v&0x00FF00FF+g*0x00010001)&0x00FF00FF
	}
}

func colorDelta(m, c int8) uint32 { return uint32(int32(m) * int32(c) >> 5) }

func addColorScalar(p []uint32, code uint32) {
	g2r, g2b, r2b := int8(code), int8(code>>8), int8(code>>16)
	for i, v := range p {
		g := int8(v >> 8)
		r := v>>16 + colorDelta(g2r, g)
		b := v + colorDelta(g2b, g) + colorDelta(r2b, int8(r))
		p[i] = v&0xFF00FF00 | r&0xFF<<16 | b&0xFF
	}
}

// The predictors that need more than a byte per channel spread a pixel over
// four 16-bit lanes of a word.
const (
	lanes1   = 0x0001000100010001
	lanes255 = 0x00FF00FF00FF00FF
)

func spreadPixel(v uint32) uint64 { return (uint64(v) | uint64(v)<<24) & lanes255 }
func joinPixel(v uint64) uint32   { return uint32(v | v>>24) }

// clampLanes returns min(max(v-256, 0), 255) for lanes below 1024.
func clampLanes(v uint64) uint64 {
	over, in := v>>9&lanes1, v>>8&lanes1
	return (v | over*255) & ((over | in) * 255)
}

// absSum returns the sum over the channels of |a-b|.
func absSum(a, b uint64) uint64 {
	t := a + lanes1<<8 - b
	neg := (t>>8 ^ lanes1) & lanes1
	return (t&lanes255 ^ neg*255 + neg) * lanes1 >> 48
}

func clampFull(l, t, tl uint64) uint64 { return clampLanes(l + t + lanes1<<8 - tl) }

func clampHalf(l, t, tl uint64) uint64 {
	a := (l + t) >> 1 & lanes255
	d := a + lanes1<<8 - tl
	d += (d>>8 ^ lanes1) & lanes1
	return clampLanes(a + lanes1<<7 + d>>1&(lanes1*0x1FF))
}

// unpredict adds the prediction to n pixels. p starts at the top left
// neighbour of the first of them, which is at p[w+1].
func unpredictScalar(mode int, p []uint32, w, n int) {
	cur := p[w : w+n+1]
	up := p[:n+2]
	l := cur[0]
	cur = cur[1:]
	up = up[:len(cur)+2]
	switch mode {
	default:
		for i, v := range cur {
			cur[i] = addPixels(v, 0xFF000000)
		}
	case 1:
		for i, v := range cur {
			l = addPixels(v, l)
			cur[i] = l
		}
	case 2:
		for i, v := range cur {
			cur[i] = addPixels(v, up[i+1])
		}
	case 3:
		for i, v := range cur {
			cur[i] = addPixels(v, up[i+2])
		}
	case 4:
		for i, v := range cur {
			cur[i] = addPixels(v, up[i])
		}
	case 5:
		for i, v := range cur {
			l = addPixels(v, average(average(l, up[i+2]), up[i+1]))
			cur[i] = l
		}
	case 6:
		for i, v := range cur {
			l = addPixels(v, average(l, up[i]))
			cur[i] = l
		}
	case 7:
		for i, v := range cur {
			l = addPixels(v, average(l, up[i+1]))
			cur[i] = l
		}
	case 8:
		for i, v := range cur {
			cur[i] = addPixels(v, average(up[i], up[i+1]))
		}
	case 9:
		for i, v := range cur {
			cur[i] = addPixels(v, average(up[i+1], up[i+2]))
		}
	case 10:
		for i, v := range cur {
			l = addPixels(v, average(average(l, up[i]), average(up[i+1], up[i+2])))
			cur[i] = l
		}
	case 11:
		tl, ls := spreadPixel(up[0]), spreadPixel(l)
		for i, v := range cur {
			t := spreadPixel(up[i+1])
			if absSum(t, tl) >= absSum(ls, tl) {
				ls = t
			}
			ls = (ls + spreadPixel(v)) & lanes255
			cur[i] = joinPixel(ls)
			tl = t
		}
	case 12:
		tl, ls := spreadPixel(up[0]), spreadPixel(l)
		for i, v := range cur {
			t := spreadPixel(up[i+1])
			ls = (clampFull(ls, t, tl) + spreadPixel(v)) & lanes255
			cur[i] = joinPixel(ls)
			tl = t
		}
	case 13:
		tl, ls := spreadPixel(up[0]), spreadPixel(l)
		for i, v := range cur {
			t := spreadPixel(up[i+1])
			ls = (clampHalf(ls, t, tl) + spreadPixel(v)) & lanes255
			cur[i] = joinPixel(ls)
			tl = t
		}
	}
}
