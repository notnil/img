package jxl

import (
	"math"

	"github.com/notnil/img/internal/par"
)

// pad is the room on both sides of the rows of a plane, which filters read.
const pad = 16

// A plane is an image of one component. pix starts at the first pixel; the
// padding in front of it lies in all.
type plane struct {
	w, h, stride int
	pix, all     []float32
}

func newPlane(w, h int) plane {
	stride := (w + 2*pad + 7) &^ 7
	p := plane{w: w, h: h, stride: stride, all: make([]float32, stride*h+pad)}
	if h > 0 {
		p.pix = p.all[pad:]
	}
	return p
}

func (p *plane) row(y int) []float32 { return p.pix[y*p.stride:][:p.w] }

// padded is a row with its padding.
func (p *plane) padded(y int) []float32 { return p.all[y*p.stride:][:p.w+2*pad] }

// mirror reflects a coordinate into [0, n).
func mirror(v, n int) int {
	for {
		switch {
		case v < 0:
			v = -v - 1
		case v >= n:
			v = 2*n - 1 - v
		default:
			return v
		}
	}
}

// extend fills the padding of a row of w pixels as far as filters look.
func extend(row []float32, w int) {
	for i := 1; i <= 3; i++ {
		row[pad-i] = row[pad+mirror(-i, w)]
		row[pad+w-1+i] = row[pad+mirror(w-1+i, w)]
	}
}

func (f *frame) rows(n int, fn func(lo, hi int)) {
	par.Rows(n, 1+(1<<15)/(f.header.cw+1), f.workers, fn)
}

const ringSize = 16 // rows that a stage keeps, more than any filter spans

// A stage computes the rows of some planes in order, from those of the stage
// before it.
type stage struct {
	w, h  int
	n     int // planes
	reach int // rows above and below that producing one takes
	from  *stage
	next  int
	ring  []float32
	size  int
	// direct is set when the rows exist already.
	direct []plane
	make   func(y int, out [][]float32)
	out    [][]float32
	// scale is how many rows this stage makes from one of the last.
	scale int
}

func newStage(from *stage, w, h, n, reach int) *stage {
	s := &stage{w: w, h: h, n: n, reach: reach, from: from, size: w + 2*pad, scale: 1}
	s.ring = make([]float32, s.size*n*ringSize)
	s.out = make([][]float32, n)
	return s
}

// start prepares for reading rows from y on.
func (s *stage) start(y int) {
	s.next = max(y, 0)
	if s.from != nil {
		s.from.start(s.next/s.scale - s.reach)
	}
}

// row gives a padded row of plane c. Rows outside of the image are mirrored.
func (s *stage) row(c, y int) []float32 {
	y = mirror(y, s.h)
	if s.direct != nil {
		return s.direct[c].padded(y)
	}
	for s.next <= y {
		for i := range s.out {
			s.out[i] = s.slot(i, s.next)
		}
		s.make(s.next, s.out)
		for _, r := range s.out {
			extend(r, s.w)
		}
		s.next++
	}
	return s.slot(c, y)
}

func (s *stage) slot(c, y int) []float32 {
	return s.ring[((y&(ringSize-1))*s.n+c)*s.size:][:s.size]
}

func smoothStage(from *stage, weights *[3][2]float32) *stage {
	s := newStage(from, from.w, from.h, from.n, 1)
	s.make = func(y int, out [][]float32) {
		for c, o := range out {
			a, b := weights[c][0], weights[c][1]
			k := 1 / (1 + 4*(a+b))
			smoothRow(o, from.row(c, y-1), from.row(c, y), from.row(c, y+1), s.w, k, a*k, b*k)
		}
	}
	return s
}

func smoothRowScalar(o, t, m, b []float32, w int, k0, k1, k2 float32) {
	o, t, m, b = o[pad:][:w], t[pad-1:][:w+2], m[pad-1:][:w+2], b[pad-1:][:w+2]
	for x := range o {
		o[x] = m[x+1]*k0 + (t[x+1]+m[x]+m[x+2]+b[x+1])*k1 + (t[x]+t[x+2]+b[x]+b[x+2])*k2
	}
}

// An edgeFilter averages each pixel with neighbours whose surroundings look
// the same.
type edgeFilter struct {
	sigma   []float32 // negative inverse for each block
	stride  int
	scales  []float32
	border  float32 // factor for the edges of blocks
	offsets [][2]int
	// around are the pixels whose differences count.
	around [][2]int
}

var (
	cross    = [][2]int{{0, 0}, {-1, 0}, {0, -1}, {1, 0}, {0, 1}}
	center   = [][2]int{{0, 0}}
	nearby   = [][2]int{{0, -1}, {-1, 0}, {1, 0}, {0, 1}}
	farther  = [][2]int{{0, -2}, {-1, -1}, {0, -1}, {1, -1}, {-2, 0}, {-1, 0}, {1, 0}, {2, 0}, {-1, 1}, {0, 1}, {1, 1}, {0, 2}}
	minSigma = float32(-3.90524291751269967465540850526868)
)

const sigmaUnit = -1.1715728752538099024

func (e edgeFilter) stage(from *stage, strength float32) *stage {
	reach := 0
	for _, o := range e.offsets {
		for _, a := range e.around {
			reach = max(reach, o[1]+a[1])
		}
	}
	s := newStage(from, from.w, from.h, from.n, reach)
	s.make = func(y int, out [][]float32) {
		var rows [3][7][]float32
		for c := range out {
			for i := range 7 {
				if d := i - 3; d >= -reach && d <= reach {
					rows[c][i] = from.row(c, y+d)
				}
			}
		}
		var mul lanes
		for x := range mul {
			mul[x] = strength * 1.65
			if x == 0 || x == 7 || y&7 == 0 || y&7 == 7 {
				mul[x] *= e.border
			}
		}
		sigma := e.sigma[y>>3*e.stride:][:e.stride]
		for x := 0; x < s.w; x += 8 {
			at := pad + x
			if k := sigma[x>>3]; k < minSigma {
				for c, o := range out {
					*rows8(o, at) = *rows8(rows[c][3], at)
				}
			} else {
				e.eight(out, &rows, at, k, &mul)
			}
		}
	}
	return s
}

func (e *edgeFilter) eightScalar(out [][]float32, rows *[3][7][]float32, at int, sigma float32, mul *lanes) {
	for x := range 8 {
		at := at + x
		k := sigma * mul[x]
		total := float32(1)
		var sum [3]float32
		for c := range out {
			sum[c] = rows[c][3][at]
		}
		for _, o := range e.offsets {
			d := float32(0)
			for c := range out {
				p := float32(0)
				for _, a := range e.around {
					p += abs(rows[c][3+a[1]][at+a[0]] - rows[c][3+a[1]+o[1]][at+a[0]+o[0]])
				}
				d += p * e.scales[c]
			}
			if w := d*k + 1; w > 0 {
				total += w
				for c := range out {
					sum[c] += w * rows[c][3+o[1]][at+o[0]]
				}
			}
		}
		for c := range out {
			out[c][at] = sum[c] / total
		}
	}
}

// sigmas computes the strength of the edge filter for each block.
func (f *frame) sigmas() (p []float32, stride int) {
	h := f.header
	if v := f.lossy; v != nil {
		p = make([]float32, v.bw*v.bh)
		for i, q := range v.quant {
			s := h.epfQuant * v.scale / (float32(int(q)+1) * sigmaUnit) * h.epfSharp[v.sharp[i]]
			p[i] = 1 / min(s, -1e-4)
		}
		return p, v.bw
	}
	stride = shiftUp(h.cw, 3)
	p = make([]float32, stride*shiftUp(h.ch, 3))
	for i := range p {
		p[i] = sigmaUnit / h.epfModular
	}
	return p, stride
}

// kernels expands the weights for upsampling by 1<<lg into a kernel of 5x5
// for each new pixel.
func kernels(weights []float32, lg uint) [][25]float32 {
	n := 1 << lg
	out := make([][25]float32, n*n)
	half := n / 2
	for y := range 5 * half {
		for x := range 5 * half {
			a, b := min(x, y), max(x, y)
			v := weights[5*half*a-a*(a-1)/2+b-a]
			oy, iy, ox, ix := y/5, y%5, x/5, x%5
			out[oy*n+ox][iy*5+ix] = v
			out[(n-1-oy)*n+ox][(4-iy)*5+ix] = v
			out[oy*n+n-1-ox][iy*5+4-ix] = v
			out[(n-1-oy)*n+n-1-ox][(4-iy)*5+4-ix] = v
		}
	}
	return out
}

func (m *Info) upsampleStage(from *stage, lg uint, w, h int) *stage {
	n := 1 << lg
	ks := kernels(m.upWeights[lg-1], lg)
	s := newStage(from, w, h, from.n, 2)
	s.scale = n
	s.make = func(y int, out [][]float32) {
		for c, o := range out {
			var rows [5][]float32
			for i := range rows {
				rows[i] = from.row(c, y>>lg+i-2)
			}
			o = o[pad:][:w]
			row := ks[(y&(n-1))*n:][:n]
			for x := 0; x < w; x += n {
				var v [25]float32
				for i, r := range rows {
					copy(v[i*5:][:5], r[pad+x>>lg-2:])
				}
				lo, hi := v[0], v[0]
				for _, k := range v[1:] {
					lo, hi = min(lo, k), max(hi, k)
				}
				for i := range min(n, w-x) {
					k := &row[i]
					sum := float32(0)
					for j, a := range v {
						sum += a * k[j]
					}
					o[x+i] = min(max(sum, lo), hi)
				}
			}
		}
	}
	return s
}

// widen and heighten double the resolution of chroma.
func widen(from *stage) *stage {
	s := newStage(from, from.w*2, from.h, 1, 0)
	s.make = func(y int, out [][]float32) {
		in, o := from.row(0, y)[pad-1:], out[0][pad:]
		for x := range from.w {
			m := in[x+1] * 0.75
			o[2*x], o[2*x+1] = m+in[x]*0.25, m+in[x+2]*0.25
		}
	}
	return s
}

func heighten(from *stage) *stage {
	s := newStage(from, from.w, from.h*2, 1, 1)
	s.scale = 2
	s.make = func(y int, out [][]float32) {
		a, b, o := from.row(0, y>>1), from.row(0, y>>1+y&1*2-1), out[0]
		for x := pad; x < pad+s.w; x++ {
			o[x] = a[x]*0.75 + b[x]*0.25
		}
	}
	return s
}

// noise adds film grain.
type noise struct {
	strength [8]float32
	planes   [3]plane
}

func (n *noise) read(r *bitReader) {
	for i := range n.strength {
		n.strength[i] = float32(r.bits(10)) / 1024
	}
}

func (n *noise) at(v float32) float32 {
	v = max(v*6, 0)
	i := min(int(min(v, 6)), 6)
	t := min(v-float32(i), 1)
	return min(max(n.strength[i]+(n.strength[i+1]-n.strength[i])*t, 0), 1)
}

func splitMix(z uint64) uint64 {
	z = (z ^ z>>30) * 0xBF58476D1CE4E5B9
	z = (z ^ z>>27) * 0x94D049BB133111EB
	return z ^ z>>31
}

// generate makes the random planes, which depend on the count of frames.
func (n *noise) generate(f *frame, w, h int) {
	var raw [3]plane
	for c := range raw {
		raw[c], n.planes[c] = newPlane(w, h), newPlane(w, h)
	}
	dim := f.header.groupDim
	gw := ceilDiv(w, dim)
	par.Each(gw*ceilDiv(h, dim), f.workers, func(g int) {
		x0, y0 := g%gw*dim, g/gw*dim
		var s0, s1 [8]uint64
		s0[0] = splitMix(uint64(uint32(f.visible))<<32 + uint64(uint32(f.hidden)) + 0x9E3779B97F4A7C15)
		s1[0] = splitMix(uint64(x0)<<32 + uint64(y0) + 0x9E3779B97F4A7C15)
		for i := 1; i < 8; i++ {
			s0[i], s1[i] = splitMix(s0[i-1]), splitMix(s1[i-1])
		}
		for c := range raw {
			for y := y0; y < min(y0+dim, h); y++ {
				row := raw[c].row(y)[x0:min(x0+dim, w)]
				for x := 0; x < len(row); x += 16 {
					for i := range 8 {
						a, b := s0[i], s1[i]
						v := a + b
						a ^= a << 23
						s0[i], s1[i] = b, a^b^a>>18^b>>5
						if x+2*i < len(row) {
							row[x+2*i] = math.Float32frombits(uint32(v)>>9 | 0x3F800000)
						}
						if x+2*i+1 < len(row) {
							row[x+2*i+1] = math.Float32frombits(uint32(v>>32)>>9 | 0x3F800000)
						}
					}
				}
			}
		}
	})
	for c := range raw {
		in, out := &raw[c], &n.planes[c]
		par.Rows(h, 16, f.workers, func(lo, hi int) {
			sums := make([]float32, w+2*pad)
			for y := lo; y < hi; y++ {
				clear(sums)
				for i := -2; i <= 2; i++ {
					for x, v := range in.row(mirror(y+i, h)) {
						sums[pad+x] += v
					}
				}
				extend(sums, w)
				mid, o := in.row(y), out.row(y)
				for x := range o {
					s := sums[pad+x-2:][:5]
					o[x] = (s[0]+s[1]+s[2]+s[3]+s[4]-mid[x])*0.16 - mid[x]*3.84
				}
			}
		})
	}
}

func (n *noise) add(rows [3][]float32, y int, kx, kb float32) {
	a, b, c := n.planes[0].row(y), n.planes[1].row(y), n.planes[2].row(y)
	for x := range a {
		vx, vy := rows[0][x], rows[1][x]
		const norm, shared, own = 0.22, 0.9921875, 0.0078125
		s := c[x] * norm * shared
		red := n.at((vy+vx)*0.5) * (a[x]*norm*own + s)
		green := n.at((vy-vx)*0.5) * (b[x]*norm*own + s)
		sum := red + green
		rows[0][x] = vx + kx*sum + red - green
		rows[1][x] = vy + sum
		rows[2][x] += kb * sum
	}
}
