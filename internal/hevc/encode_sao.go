package hevc

import "math"

// tally counts samples and adds up how far they are below the source.
type tally struct{ n, sum int32 }

// saoStats is what the choice of offsets for one component needs.
type saoStats struct {
	edges [4][5]tally // by direction and shape: valley, concave, none, convex, peak
	bands [32]tally
}

// saoDecision is a choice for a coding tree block.
type saoDecision struct {
	saoParams
	cost float32
}

// gain is the change of the cost when v is added to all samples of a tally.
func (t tally) gain(v int32, inv float32) float32 {
	return float32(float32(v*(t.n*v-2*t.sum)) * inv)
}

// pick returns the best offset between lo and hi with its cost.
func (t tally) pick(lo, hi int32, signed bool, inv float32) (int32, float32) {
	if t.n == 0 {
		return 0, 1
	}
	v := t.sum / t.n
	if r := t.sum - v*t.n; 2*max(r, -r) >= t.n {
		if t.sum > 0 {
			v++
		} else {
			v--
		}
	}
	v = min(max(v, lo), hi)
	best, cost := int32(0), float32(1)
	step := int32(1)
	if v > 0 {
		step = -1
	}
	for ; v != 0; v += step {
		bits := max(v, -v)
		if bits < max(-lo, hi) {
			bits++
		}
		if signed {
			bits++
		}
		if j := t.gain(v, inv) + float32(bits); j < cost {
			best, cost = v, j
		}
	}
	return best, cost
}

// price returns the change in distortion from an offset, in bits.
func (s *saoComponent) price(t *saoStats, inv float32) float32 {
	j := float32(0)
	switch s.kind {
	case saoBand:
		for i, v := range s.offset {
			j += t.bands[(int(s.class)+i)&31].gain(int32(v), inv)
		}
	case saoEdge:
		e := &t.edges[s.class]
		for i, v := range s.offset {
			j += e[i+i>>1].gain(int32(v), inv)
		}
	}
	return j
}

// bestEdge returns the best edge offsets in one direction for one component.
func (t *saoStats) bestEdge(class int, most int32, inv float32) (saoComponent, float32) {
	s := saoComponent{kind: saoEdge, class: uint8(class)}
	cost := float32(0)
	for i := range 4 {
		lo, hi := int32(0), most
		if i > 1 {
			lo, hi = -most, 0
		}
		v, j := t.edges[class][i+i>>1].pick(lo, hi, false, inv)
		s.offset[i] = int16(v)
		cost += j
	}
	return s, cost
}

// bestBand returns the best band offsets for one component.
func (t *saoStats) bestBand(most int32, inv float32) (saoComponent, float32) {
	var offset [32]int16
	var cost [32]float32
	for i := range offset {
		v, j := t.bands[i].pick(-most, most, true, inv)
		offset[i], cost[i] = int16(v), j
	}
	s := saoComponent{kind: saoBand}
	best := float32(math.Inf(1))
	for i := range 29 {
		if j := cost[i] + cost[i+1] + cost[i+2] + cost[i+3]; j < best {
			best = j
			s.class = uint8(i)
			s.offset = [4]int16(offset[i:])
		}
	}
	return s, best + 5
}

// chooseOffsets picks the sample adaptive offsets that bring the picture
// closest to the source for their price.
func (e *encoder) chooseOffsets() {
	var ctx contexts
	ctx.init(e.seg.qp)
	flag := func(i int) (off, on float32) {
		k := &binCost[ctx[i]&127]
		s := ctx[i] & 1
		return k[s], k[s^1]
	}
	alone, merge := flag(ctxSaoMerge)
	off, on := flag(ctxSaoType)
	most := int32(1)<<(min(e.depthY, 10)-5) - 1
	count := e.frame.Count()
	e.wave(func(*search, int) {}, func(w *search, x, y int) {
		st := &w.sao
		k := &e.scales[e.targets[y*e.ctbW+x]]
		for c := range count {
			e.measure(&st[c], c, x, y)
		}
		// Offsets of its own.
		var own saoParams
		total := float32(0)
		{
			best := off
			for class := range 4 {
				if s, j := st[0].bestEdge(class, most, k.inv[0]); j+on+3 < best {
					own[0], best = s, j+on+3
				}
			}
			if s, j := st[0].bestBand(most, k.inv[0]); j+on+1 < best {
				own[0], best = s, j+on+1
			}
			total += best
		}
		if count > 1 {
			best := off
			for class := range 4 {
				a, j := st[1].bestEdge(class, most, k.inv[1])
				b, l := st[2].bestEdge(class, most, k.inv[2])
				if j += l + on + 3; j < best {
					own[1], own[2], best = a, b, j
				}
			}
			a, j := st[1].bestBand(most, k.inv[1])
			b, l := st[2].bestBand(most, k.inv[2])
			if j += l + on + 1; j < best {
				own[1], own[2], best = a, b, j
			}
			total += best
		}
		rs := y*e.ctbW + x
		bits := float32(0)
		if x > 0 {
			total += alone
		}
		if y > 0 {
			total += alone
		}
		// Or those of a neighbour.
		for i, ok := range [2]bool{x > 0, y > 0} {
			if !ok {
				continue
			}
			p := &e.params[rs-[2]int{1, e.ctbW}[i]]
			j := bits + merge
			for c := range count {
				j += p[c].price(&st[c], k.inv[c])
			}
			if j < total {
				total, own = j, *p
			}
			bits += alone
		}
		e.params[rs] = own
	})
}

// measure gathers the statistics of a coding tree block.
func (e *encoder) measure(t *saoStats, c, x, y int) {
	*t = saoStats{}
	pl, src := &e.frame.Planes[c], &e.src[c]
	sx, sy := 0, 0
	if c > 0 {
		sx, sy = e.subX, e.subY
	}
	x0, y0 := x<<e.ctb>>sx, y<<e.ctb>>sy
	x1, y1 := min(x0+1<<e.ctb>>sx, pl.W), min(y0+1<<e.ctb>>sy, pl.H)
	shift := uint(e.depthY - 5)
	for j := y0; j < y1; j++ {
		a, b := src.Pix[j*src.Stride+x0:][:x1-x0], pl.Pix[j*pl.Stride+x0:][:x1-x0]
		for i, v := range b {
			k := &t.bands[v>>shift&31]
			k.n++
			k.sum += int32(a[i]) - int32(v)
		}
	}
	// Samples on the border of the picture have no edge.
	ex0, ex1 := max(x0, 1), min(x1, pl.W-1)
	ey0, ey1 := max(y0, 1), min(y1, pl.H-1)
	for class, d := range [4]int{1, pl.Stride, pl.Stride + 1, pl.Stride - 1} {
		fx0, fx1, fy0, fy1 := ex0, ex1, ey0, ey1
		if class == 0 {
			fy0, fy1 = y0, y1
		} else if class == 1 {
			fx0, fx1 = x0, x1
		}
		if fx1 <= fx0 {
			continue
		}
		for j := fy0; j < fy1; j++ {
			o, n := j*pl.Stride+fx0, fx1-fx0
			saoTally(&t.edges[class], src.Pix[j*src.Stride+fx0:][:n], pl.Pix[o:], pl.Pix[o-d:], pl.Pix[o+d:])
		}
	}
}

// saoTallyScalar sorts samples by how they compare with neighbours on both
// sides.
func saoTallyScalar(t *[5]tally, src, pix, a, b []uint16) {
	pix, a, b = pix[:len(src)], a[:len(src)], b[:len(src)]
	for i, v := range pix {
		k := &t[2+sign(v, a[i])+sign(v, b[i])]
		k.n++
		k.sum += int32(src[i]) - int32(v)
	}
}
