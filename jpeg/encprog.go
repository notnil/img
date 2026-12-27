package jpeg

import (
	"math/bits"
	"slices"
	"sync"

	"github.com/notnil/img/internal/par"
)

// progPass is one scan of a progressive file.
type progPass struct {
	comp   int // -1 for all components interleaved
	ss, se int
	ah, al uint
}

// encodeProgressive writes the scans of a progressive image, using the scan
// script that libjpeg generates by default.
func (e *encoder) encodeProgressive(out []byte) []byte {
	script := []progPass{
		{-1, 0, 0, 0, 1},
		{0, 1, 5, 0, 2},
		{2, 1, 63, 0, 1},
		{1, 1, 63, 0, 1},
		{0, 6, 63, 0, 2},
		{0, 1, 63, 2, 1},
		{-1, 0, 0, 1, 0},
		{2, 1, 63, 1, 0},
		{1, 1, 63, 1, 0},
		{0, 1, 63, 1, 0},
	}
	if e.nComp == 1 {
		script = []progPass{{-1, 0, 0, 0, 1}, {0, 1, 5, 0, 2}, {0, 6, 63, 0, 2}, {0, 1, 63, 2, 1}, {-1, 0, 0, 1, 0}, {0, 1, 63, 1, 0}}
	}
	coefs := e.transformAll()
	defer coefPool.Put(coefs)

	results := make([][]byte, len(script))
	par.Each(len(script), e.opt.Workers, func(i int) {
		results[i] = e.progScan(*coefs, script[i])
	})
	for _, r := range results {
		out = append(out, r...)
	}
	return out
}

// symbol stream entries: code symbol | extra bits<<8 | count<<24. A symbol of
// noSymbol writes only raw bits.
type progCoder struct {
	syms   []uint32
	raw    []uint32 // bits following the entry with the same index
	eobRun int
	corr   []uint8 // correction bits owed after the pending EOB run
	hist   histogram
}

type progState struct {
	pc    [2]progCoder
	order []uint8
	bits  []byte
}

var progPool = sync.Pool{New: func() any { return new(progState) }}

const rawOnly = 1 << 31

func (p *progCoder) sym(s uint8, extra uint32, n uint) {
	p.hist[s]++
	p.syms = append(p.syms, uint32(s)|uint32(n)<<24)
	p.raw = append(p.raw, extra)
}

func (p *progCoder) bitsOnly(b []uint8) {
	for len(b) > 0 {
		k := min(16, len(b))
		v := uint32(0)
		for _, x := range b[:k] {
			v = v<<1 | uint32(x)
		}
		p.syms = append(p.syms, rawOnly|uint32(k)<<24)
		p.raw = append(p.raw, v)
		b = b[k:]
	}
}

func (p *progCoder) flushEOB() {
	if p.eobRun > 0 {
		n := bits.Len(uint(p.eobRun)) - 1
		p.sym(uint8(n<<4), uint32(p.eobRun)&(1<<n-1), uint(n))
		p.eobRun = 0
		p.bitsOnly(p.corr)
		p.corr = p.corr[:0]
	}
}

func (e *encoder) progScan(coefs [][64]int16, s progPass) []byte {
	luma := e.hs * e.vs
	var out []byte
	header := func(comps ...byte) {
		out = append(out, 0xff, mSOS, 0, byte(6+len(comps)), byte(len(comps)/2))
		out = append(out, comps...)
		out = append(out, byte(s.ss), byte(s.se), byte(s.ah<<4|s.al))
	}
	if s.comp < 0 && s.ah > 0 {
		// DC refinement: one raw bit per block.
		var w bitWriter
		for i := range coefs {
			w.bb = w.bb<<1 | uint64(uint16(coefs[i][0])>>s.al&1)
			if w.n++; w.n == 8 {
				w.b = append(w.b, byte(w.bb))
				w.n = 0
			}
		}
		w.finish()
		if e.nComp == 3 {
			header(1, 0, 2, 0, 3, 0)
		} else {
			header(1, 0)
		}
		t := stuffer{out: out}
		t.add(w.b, w.bits)
		t.flush()
		return t.out
	}

	ps := progPool.Get().(*progState)
	defer progPool.Put(ps)
	pc := &ps.pc // chroma DC has its own table
	for t := range pc {
		pc[t] = progCoder{syms: pc[t].syms[:0], raw: pc[t].raw[:0], corr: pc[t].corr[:0]}
	}
	var order []uint8
	if s.comp < 0 {
		var pred [3]int32
		order = slices.Grow(ps.order[:0], len(coefs))
		for i := range coefs {
			k := i % e.blocks
			c, t := 0, 0
			if k >= luma {
				c, t = 1+k-luma, 1
			}
			v := int32(coefs[i][0]) >> s.al
			d := v - pred[c]
			pred[c] = v
			n := uint(bits.Len32(uint32(max(d, -d))))
			pc[t].sym(uint8(n), uint32(d+d>>31)&(1<<n-1), n)
			order = append(order, uint8(t))
		}
	} else {
		// Blocks in raster order, without the padding.
		h, v, base := 1, 1, luma+s.comp-1
		if s.comp == 0 {
			h, v, base = e.hs, e.vs, 0
		}
		bw := (e.w*h + 8*e.hs - 1) / (8 * e.hs)
		bh := (e.h*v + 8*e.vs - 1) / (8 * e.vs)
		p := &pc[0]
		for by := range bh {
			for bx := range bw {
				b := &coefs[(by/v*e.mx+bx/h)*e.blocks+base+by%v*h+bx%h]
				if s.ah == 0 {
					p.first(b, s)
				} else {
					p.refine(b, s)
				}
			}
		}
		p.flushEOB()
	}

	if order != nil {
		ps.order = order
	}
	var codes [2]codeTable
	id := byte(0)
	if s.comp >= 0 {
		id = 0x10
		if s.comp > 0 {
			id = 0x11
		}
	}
	for t := range pc {
		if len(pc[t].syms) == 0 {
			continue
		}
		spec := pc[t].hist.spec()
		codes[t] = spec.codes()
		out = e.appendDHT(out, id+byte(t), &spec)
	}
	if s.comp < 0 {
		if e.nComp == 3 {
			header(1, 0, 2, 0x10, 3, 0x10)
		} else {
			header(1, 0)
		}
	} else {
		header(byte(s.comp+1), id&15)
	}
	w := bitWriter{b: ps.bits[:0]}
	put := func(p *progCoder, i int, c *codeTable) {
		x := p.syms[i]
		n := uint(x >> 24 & 31)
		if x&rawOnly == 0 {
			e := c[uint8(x)]
			w.bb = w.bb<<(e&31) | uint64(e>>8)
			w.n += uint(e & 31)
		}
		w.bb = w.bb<<n | uint64(p.raw[i])
		w.n += n
		for w.n >= 8 {
			w.n -= 8
			w.b = append(w.b, byte(w.bb>>w.n))
		}
	}
	if order != nil {
		var at [2]int
		for _, t := range order {
			put(&pc[t], at[t], &codes[t])
			at[t]++
		}
	} else {
		for i := range pc[0].syms {
			put(&pc[0], i, &codes[0])
		}
	}
	w.finish()
	ps.bits = w.b
	t := stuffer{out: slices.Grow(out, len(w.b)+len(w.b)/64+64)}
	t.add(w.b, w.bits)
	t.flush()
	return t.out
}

func (p *progCoder) first(b *[64]int16, s progPass) {
	run := 0
	for z := s.ss; z <= s.se; z++ {
		v := int32(b[unzig[z]])
		a := max(v, -v) >> s.al
		if a == 0 {
			run++
			continue
		}
		p.flushEOB()
		for ; run > 15; run -= 16 {
			p.sym(0xf0, 0, 0)
		}
		n := uint(bits.Len32(uint32(a)))
		x := uint32(a)
		if v < 0 {
			x = ^x & (1<<n - 1)
		}
		p.sym(uint8(run<<4)|uint8(n), x, n)
		run = 0
	}
	if run > 0 {
		if p.eobRun++; p.eobRun == 0x7fff {
			p.flushEOB()
		}
	}
}

func (p *progCoder) refine(b *[64]int16, s progPass) {
	var abs [64]int32
	eob := 0 // position of the last newly significant coefficient
	for z := s.ss; z <= s.se; z++ {
		v := int32(b[unzig[z]])
		abs[z] = max(v, -v) >> s.al
		if abs[z] == 1 {
			eob = z
		}
	}
	run := 0
	var br [64]uint8
	nbr := 0
	for z := s.ss; z <= s.se; z++ {
		a := abs[z]
		if a == 0 {
			run++
			continue
		}
		for run > 15 && z <= eob {
			p.flushEOB()
			p.sym(0xf0, 0, 0)
			run -= 16
			p.bitsOnly(br[:nbr])
			nbr = 0
		}
		if a > 1 {
			br[nbr] = uint8(a & 1)
			nbr++
			continue
		}
		p.flushEOB()
		sign := uint32(1)
		if b[unzig[z]] < 0 {
			sign = 0
		}
		p.sym(uint8(run<<4)|1, sign, 1)
		p.bitsOnly(br[:nbr])
		nbr = 0
		run = 0
	}
	if run > 0 || nbr > 0 {
		p.eobRun++
		p.corr = append(p.corr, br[:nbr]...)
		if p.eobRun == 0x7fff || len(p.corr) > 937 {
			p.flushEOB()
		}
	}
}
