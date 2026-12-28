package jxl

import "github.com/notnil/img/internal/mem"

// An edgeFilter averages each pixel with neighbours whose surroundings look
// the same.
type edgeFilter struct {
	sigma   []float32 // negative inverse for each block
	stride  int
	scales  []float32
	border  float32 // factor for the edges of blocks
	offsets [][2]int
	cross   bool // compare a cross of five pixels instead of one
}

var (
	nearby   = [][2]int{{0, -1}, {-1, 0}, {1, 0}, {0, 1}}
	farther  = [][2]int{{0, -2}, {-1, -1}, {0, -1}, {1, -1}, {-2, 0}, {-1, 0}, {1, 0}, {2, 0}, {-1, 1}, {0, 1}, {1, 1}, {0, 2}}
	minSigma = float32(-3.90524291751269967465540850526868)
)

const sigmaUnit = -1.1715728752538099024

const (
	maxNeighbours = 12
	diffRing      = 8 // rows of differences to keep, more than any filter spans
)

// edgeRow is what filtering a row takes. All rows start at the first pixel.
type edgeRow struct {
	// near are the neighbours by direction and component, and self the pixels.
	near [maxNeighbours][3][]float32
	self [3][]float32
	// diff is how much the pixels differ from each neighbour. For a cross it
	// starts one pixel early, and above and below are the rows next to it.
	diff, above, below [maxNeighbours][]float32
	n                  int
	cross              bool
	mul                [8]float32 // of sigma, by column of the block
}

func (e edgeFilter) stage(from *stage, strength float32) *stage {
	reach := 0
	for _, o := range e.offsets {
		reach = max(reach, o[1])
	}
	arm := 0
	if e.cross {
		arm = 1
	}
	s := newStage(from, from.w, from.h, from.n, reach+arm)
	// The difference to a neighbour is also that of the neighbour to the pixel,
	// so half of the directions will do. The others are at slot and shifted.
	type half struct{ slot, dx, dy int }
	var halves [maxNeighbours]half
	slots := 0
	for i, o := range e.offsets {
		if o[1] > 0 || o[1] == 0 && o[0] > 0 {
			halves[i] = half{slot: slots}
			slots++
		}
	}
	for i, o := range e.offsets {
		if o[1] > 0 || o[1] == 0 && o[0] > 0 {
			continue
		}
		for j, q := range e.offsets {
			if q[0] == -o[0] && q[1] == -o[1] {
				halves[i] = half{halves[j].slot, o[0], o[1]}
			}
		}
	}
	s.extra = mem.Float32.Get(s.size * slots * diffRing)
	diffs := s.extra
	var have [maxNeighbours][diffRing]int // row held, plus one
	base := func(slot int) (o [2]int) {
		for i, h := range halves[:len(e.offsets)] {
			if h.slot == slot && h.dx == 0 && h.dy == 0 {
				o = e.offsets[i]
			}
		}
		return
	}
	var bases [maxNeighbours][2]int
	for i := range slots {
		bases[i] = base(i)
	}
	// diff returns a padded row of differences. Rows count from 3 above the
	// image.
	diff := func(slot, y int) []float32 {
		k := (y + 3) & (diffRing - 1)
		row := diffs[(slot*diffRing+k)*s.size:][:s.size]
		if have[slot][k] == y+4 {
			return row
		}
		have[slot][k] = y + 4
		o := bases[slot]
		var a, b [3][]float32
		for c := range s.n {
			a[c] = from.row(c, y)[pad-3:]
			b[c] = from.row(c, y+o[1])[pad-3+o[0]:]
		}
		// From 3 before the row to 3 after it, though the last ones may lack a
		// neighbour and are not used.
		diffRow(row[pad-3:], &a, &b, e.scales, s.w+6)
		return row
	}
	var t edgeRow
	t.n, t.cross = len(e.offsets), e.cross
	s.make = func(y int, out [][]float32) {
		sigma := e.sigma[y>>3*e.stride:][:(s.w+7)>>3]
		any := false
		for _, k := range sigma {
			any = any || k >= minSigma
		}
		for c := range out {
			t.self[c] = from.row(c, y)[pad:]
			if !any {
				copy(out[c][pad:], t.self[c][:s.w])
			}
		}
		if !any {
			return
		}
		for i, o := range e.offsets {
			h := halves[i]
			at := pad + h.dx - arm
			t.diff[i] = diff(h.slot, y+h.dy)[at:]
			if e.cross {
				t.above[i] = diff(h.slot, y+h.dy-1)[at+1:]
				t.below[i] = diff(h.slot, y+h.dy+1)[at+1:]
			}
			for c := range out {
				t.near[i][c] = from.row(c, y+o[1])[pad+o[0]:]
			}
		}
		for x := range t.mul {
			t.mul[x] = strength * 1.65
			if x == 0 || x == 7 || y&7 == 0 || y&7 == 7 {
				t.mul[x] *= e.border
			}
		}
		t.filter(out, sigma)
	}
	return s
}

// diffRow sums the weighted differences of all components.
func diffRowScalar(d []float32, a, b *[3][]float32, scales []float32, n int) {
	for x := range d[:n] {
		v := float32(0)
		for c, k := range scales {
			v += abs(a[c][x]-b[c][x]) * k
		}
		d[x] = v
	}
}

// filterScalar computes the blocks of a row from the given one on.
func (t *edgeRow) filterScalar(out [][]float32, sigma []float32, from int) {
	for i := from; i < len(sigma); i++ {
		if sigma[i] < minSigma {
			for c, o := range out {
				copy(o[pad+i*8:][:8], t.self[c][i*8:])
			}
			continue
		}
		for x := i * 8; x < i*8+8; x++ {
			k := sigma[i] * t.mul[x&7]
			total := float32(1)
			var sum [3]float32
			for c := range out {
				sum[c] = t.self[c][x]
			}
			for j := range t.n {
				d := t.diff[j][x]
				if t.cross {
					d = t.diff[j][x+1] + d + t.above[j][x] + t.diff[j][x+2] + t.below[j][x]
				}
				if w := d*k + 1; w > 0 {
					total += w
					for c := range out {
						sum[c] += w * t.near[j][c][x]
					}
				}
			}
			for c := range out {
				out[c][pad+x] = sum[c] / total
			}
		}
	}
}
