package jxl

import (
	"math"
	"sync"
)

// The transforms of a block.
const (
	dct8x8 = iota
	dctIdentity
	dct2x2
	dct4x4
	dct16x16
	dct32x32
	dct16x8 // 16 rows by 8 columns
	dct8x16
	dct32x8
	dct8x32
	dct32x16
	dct16x32
	dct4x8
	dct8x4
	dctAFV0
	dctAFV1
	dctAFV2
	dctAFV3
	dct64x64
	dct64x32
	dct32x64
	dct128x128
	dct128x64
	dct64x128
	dct256x256
	dct256x128
	dct128x256
	numTransforms
)

// shape describes a transform: the log2 of its size in blocks, which order of
// coefficients it uses and which quantizer table.
type shape struct {
	lw, lh uint8
	order  uint8
	quant  uint8
}

var shapes = [numTransforms]shape{
	{0, 0, 0, 0}, {0, 0, 1, 1}, {0, 0, 1, 2}, {0, 0, 1, 3},
	{1, 1, 2, 4}, {2, 2, 3, 5}, {0, 1, 4, 6}, {1, 0, 4, 6},
	{0, 2, 5, 7}, {2, 0, 5, 7}, {1, 2, 6, 8}, {2, 1, 6, 8},
	{0, 0, 1, 9}, {0, 0, 1, 9}, {0, 0, 1, 10}, {0, 0, 1, 10},
	{0, 0, 1, 10}, {0, 0, 1, 10}, {3, 3, 7, 11}, {2, 3, 8, 12},
	{3, 2, 8, 12}, {4, 4, 9, 13}, {3, 4, 10, 14}, {4, 3, 10, 14},
	{5, 5, 11, 15}, {4, 5, 12, 16}, {5, 4, 12, 16},
}

func (s shape) blocks() int { return 1 << (s.lw + s.lh) }

const numOrders = 13

// orderSizes are the log2 sizes of the blocks of each order, wide ones.
var orderSizes = [numOrders][2]uint8{
	{0, 0}, {0, 0}, {1, 1}, {2, 2}, {1, 0}, {2, 0}, {2, 1}, {3, 3}, {3, 2}, {4, 4}, {4, 3}, {5, 5}, {5, 4},
}

// naturalOrder lists the coefficients of an order from low to high.
var naturalOrder = func() (f [numOrders]func() []uint32) {
	for i, s := range orderSizes {
		f[i] = sync.OnceValue(func() []uint32 { return zigzag(1<<s[0], 1<<s[1]) })
	}
	return
}()

func zigzag(cx, cy int) []uint32 {
	w, ratio := cx*8, cx/cy
	out := make([]uint32, w*cy*8)
	cur := cx * cy
	for i := range w {
		for j := range i + 1 {
			x, y := j, i-j
			if i&1 != 0 {
				x, y = y, x
			}
			if y%ratio != 0 {
				continue
			}
			if y /= ratio; x < cx && y < cy {
				out[y*cx+x] = uint32(y*w + x)
			} else {
				out[cur] = uint32(y*w + x)
				cur++
			}
		}
	}
	for i := w - 2; i >= 0; i-- {
		for j := range i + 1 {
			x, y := w-1-(i-j), w-1-j
			if i&1 != 0 {
				x, y = y, x
			}
			if y%ratio == 0 {
				out[cur] = uint32(y/ratio*w + x)
				cur++
			}
		}
	}
	return out
}

const (
	numQuant = 17
	maxBands = 17
)

// quantSizes are the rows and columns of the quantizer tables in blocks.
var quantSizes = [numQuant][2]int{
	{1, 1}, {1, 1}, {1, 1}, {1, 1}, {2, 2}, {4, 4}, {1, 2}, {1, 4}, {2, 4},
	{1, 1}, {1, 1}, {8, 8}, {4, 8}, {16, 16}, {8, 16}, {32, 32}, {16, 32},
}

type quantKind uint8

const (
	quantLibraryKind quantKind = iota
	quantIdentity
	quantDCT2
	quantDCT4
	quantDCT4x8
	quantAFV
	quantDCT
	quantRaw
)

type bandSpec struct {
	bands [3][maxBands]float32
	n     int
}

func (p *bandSpec) read(r *bitReader) {
	p.n = int(r.bits(4)) + 1
	for c := range p.bands {
		r.halves(p.bands[c][:p.n])
		p.bands[c][0] *= 64
	}
}

// quantSpec is the compact form of a quantizer table.
type quantSpec struct {
	kind          quantKind
	identity      [3][3]float32
	dct2          [3][6]float32
	mul           [3][2]float32
	afv           [3][9]float32
	first, second bandSpec
}

func (e *quantSpec) read(r *bitReader, mode quantKind, blocks int) {
	*e = quantSpec{kind: mode}
	if mode < quantDCT && blocks != 1 {
		fail("bad quantizer table")
	}
	scaled := func(p []float32, s float32) {
		r.halves(p)
		for i := range p {
			if math.Abs(float64(p[i])) < 1e-8 {
				fail("bad quantizer table")
			}
			p[i] *= s
		}
	}
	for c := range 3 {
		switch mode {
		case quantIdentity:
			scaled(e.identity[c][:], 64)
		case quantDCT2:
			scaled(e.dct2[c][:], 64)
		case quantDCT4:
			scaled(e.mul[c][:], 1)
		case quantDCT4x8:
			scaled(e.mul[c][:1], 1)
		case quantAFV:
			r.halves(e.afv[c][:])
			for i := range 6 {
				e.afv[c][i] *= 64
			}
		}
	}
	if mode >= quantDCT4 {
		e.first.read(r)
	}
	if mode == quantAFV {
		e.second.read(r)
	}
}

func bandStep(v float32) float32 {
	if v > 0 {
		return 1 + v
	}
	return 1 / (1 - v)
}

func checkBand(v float32) float32 {
	if !(v >= 1e-8) {
		fail("bad quantizer table")
	}
	return v
}

func between(p float32, bands []float32) float32 {
	i := int(p)
	a, b := bands[i], bands[i+1]
	return a * float32(math.Pow(float64(b/a), float64(p-float32(i))))
}

// weights evaluates the bands of component c by distance from the corner.
func (p *bandSpec) weights(c, rows, cols int) []float32 {
	var bands [maxBands]float32
	bands[0] = checkBand(p.bands[c][0])
	for i := 1; i < p.n; i++ {
		bands[i] = checkBand(bands[i-1] * bandStep(p.bands[c][i]))
	}
	out := make([]float32, rows*cols)
	scale := float32(p.n-1) / (math.Sqrt2 + 1e-6)
	sx, sy := scale/float32(cols-1), scale/float32(rows-1)
	for y := range rows {
		dy := float32(y) * sy
		for x := range cols {
			dx := float32(x) * sx
			v := bands[0]
			if p.n > 1 {
				v = between(float32(math.Sqrt(float64(dx*dx+dy*dy))), bands[:p.n])
			}
			out[y*cols+x] = v
		}
	}
	return out
}

var afvFreq = [16]float32{
	0, 0, 0.8517778890324296, 5.37778436506804,
	0, 0, 4.734747904497923, 5.449245381693219,
	1.6598270267479331, 4, 7.275749096817861, 10.423227632456525,
	2.662932286148962, 7.630657783650829, 8.962388608184032, 12.97166202570235,
}

// table computes the weights that coefficients of component c are multiplied
// with.
func (e *quantSpec) table(id, c int) []float32 {
	rows, cols := 8*quantSizes[id][0], 8*quantSizes[id][1]
	var w []float32
	switch e.kind {
	case quantDCT:
		w = e.first.weights(c, rows, cols)
	case quantIdentity:
		w = make([]float32, 64)
		for i := range w {
			w[i] = e.identity[c][0]
		}
		w[1], w[8], w[9] = e.identity[c][1], e.identity[c][1], e.identity[c][2]
	case quantDCT2:
		w = make([]float32, 64)
		d := &e.dct2[c]
		for i := range w {
			x, y := i&7, i>>3
			switch m := x | y; {
			case m >= 4:
				w[i] = d[4]
				if x >= 4 && y >= 4 {
					w[i] = d[5]
				}
			case m >= 2:
				w[i] = d[2]
				if x >= 2 && y >= 2 {
					w[i] = d[3]
				}
			default:
				w[i] = d[0]
				if x&y != 0 {
					w[i] = d[1]
				}
			}
		}
	case quantDCT4:
		s := e.first.weights(c, 4, 4)
		w = make([]float32, 64)
		for i := range w {
			w[i] = s[i>>4*4+i&7/2]
		}
		w[1] /= e.mul[c][0]
		w[8] /= e.mul[c][0]
		w[9] /= e.mul[c][1]
	case quantDCT4x8:
		s := e.first.weights(c, 4, 8)
		w = make([]float32, 64)
		for i := range w {
			w[i] = s[i>>4*8+i&7]
		}
		w[8] /= e.mul[c][0]
	case quantAFV:
		wide, square := e.first.weights(c, 4, 8), e.second.weights(c, 4, 4)
		a := &e.afv[c]
		var bands [4]float32
		bands[0] = checkBand(a[5])
		for i := 1; i < 4; i++ {
			bands[i] = checkBand(bands[i-1] * bandStep(a[i+5]))
		}
		lo, hi := afvFreq[2], afvFreq[15]
		w = make([]float32, 64)
		for i := range w {
			x, y := i&7, i>>3
			switch {
			case y&1 != 0:
				w[i] = wide[y/2*8+x]
			case x&1 != 0:
				w[i] = square[y/2*4+x/2]
			case x|y >= 4:
				w[i] = between((afvFreq[y/2*4+x/2]-lo)*3/(hi-lo+1e-6), bands[:])
			}
		}
		w[0], w[8], w[1], w[16], w[2], w[18] = 1, a[0], a[1], a[2], a[3], a[4]
	}
	for i, v := range w {
		if !(v >= 1e-8 && v <= 1e8) {
			fail("bad quantizer table")
		}
		w[i] = 1 / v
	}
	return w
}

// A quantTable has the weights of the three components.
type quantTable [3][]float32

var libraryTables = func() (f [numQuant]func() *quantTable) {
	for i := range f {
		f[i] = sync.OnceValue(func() *quantTable {
			var t quantTable
			for c := range t {
				t[c] = quantLibrary[i].table(i, c)
			}
			t.scale(i)
			return &t
		})
	}
	return
}()

// scale adjusts the weights for transforms that are orthonormal.
func (t *quantTable) scale(id int) {
	s := float32(1)
	switch id {
	case 1, 2, 10:
		return
	case 3:
		s = 4
	case 9:
		s = 4 * math.Sqrt2
	default:
		s = float32(8 * math.Sqrt(float64(quantSizes[id][0]*quantSizes[id][1])))
	}
	for c := range t {
		for i := range t[c] {
			t[c][i] *= s
		}
	}
}

func (f *frame) readQuantTables(r *bitReader) {
	if r.flag() {
		return
	}
	for id := range f.tables {
		var t quantTable
		size := quantSizes[id]
		switch mode := quantKind(r.bits(3)); mode {
		case quantLibraryKind:
			continue
		case quantRaw:
			den := r.half()
			if den < 1e-8 {
				fail("bad quantizer table")
			}
			m := modular{depth: 8, workers: 1}
			for range 3 {
				m.channels = append(m.channels, newChannel(8*size[0], 8*size[1], 0, 0))
			}
			m.decode(r, f.tree, 1+3*f.header.dcGroups()+id, new(modularScratch))
			for c := range t {
				t[c] = make([]float32, len(m.channels[c].pix))
				for i, v := range m.channels[c].pix {
					if v <= 0 {
						fail("bad quantizer table")
					}
					t[c][i] = den * float32(v)
				}
			}
		default:
			var e quantSpec
			e.read(r, mode, size[0]*size[1])
			for c := range t {
				t[c] = e.table(id, c)
			}
		}
		t.scale(id)
		f.tables[id] = &t
	}
}

func (f *frame) table(id uint8) *quantTable {
	if t := f.tables[id]; t != nil {
		return t
	}
	return libraryTables[id]()
}
