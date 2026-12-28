package jpeg

import (
	"io"
	"math/bits"

	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
)

// progPass is one scan of a progressive file.
type progPass struct {
	comp   int
	ss, se int
	ah, al uint
}

// encodeProgressive writes the scans of a progressive image and the end marker.
// Like mozjpeg and jpegli, it sends DC values and the lowest frequencies at
// once, where refining them later costs more than it saves.
func (e *encoder) encodeProgressive(w io.Writer) error {
	bands := [][4]int{{0, 0, 0, 0}, {1, 2, 0, 0}, {3, 63, 0, 2}, {3, 63, 2, 1}, {3, 63, 1, 0}}
	var script []progPass
	for _, b := range bands {
		for c := range e.nComp {
			script = append(script, progPass{c, b[0], b[1], uint(b[2]), uint(b[3])})
		}
	}
	coefs := e.transformAll()
	defer coefPool.Put(coefs)

	results := make([][]byte, len(script))
	return par.Ordered(len(script), e.opt.Workers, func(i int) {
		results[i] = e.progScan(*coefs, script[i])
		if i == len(script)-1 {
			results[i] = append(results[i], 0xff, mEOI)
		}
	}, func(i int) error {
		_, err := w.Write(results[i])
		mem.Bytes.Put(results[i])
		results[i] = nil
		return err
	})
}

// progCoder collects the codes of a scan until their frequencies are known.
// Each entry is a symbol, up to 16 bits that follow it and their number:
// symbol | bits<<8 | number<<24. With rawOnly set there is no symbol.
type progCoder struct {
	syms   []uint32
	eobRun int
	corr   []uint8 // correction bits owed after the pending EOB run
	hist   histogram
}

const rawOnly = 1 << 31

func (p *progCoder) add(v uint32) {
	if len(p.syms) == cap(p.syms) {
		g := mem.Uint32.Get(2*len(p.syms) + 1024)[:len(p.syms)]
		copy(g, p.syms)
		mem.Uint32.Put(p.syms)
		p.syms = g
	}
	p.syms = append(p.syms, v)
}

func (p *progCoder) sym(s uint8, extra uint32, n uint) {
	p.hist[s]++
	p.add(uint32(s) | extra<<8 | uint32(n)<<24)
}

func (p *progCoder) bitsOnly(b []uint8) {
	for len(b) > 0 {
		k := min(16, len(b))
		v := uint32(0)
		for _, x := range b[:k] {
			v = v<<1 | uint32(x)
		}
		p.add(rawOnly | v<<8 | uint32(k)<<24)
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

// progScan returns the tables and data of one scan.
func (e *encoder) progScan(coefs [][64]int16, s progPass) []byte {
	// Blocks in raster order, without the padding.
	h, v, base := 1, 1, e.hs*e.vs+s.comp-1
	id := byte(1) // chroma tables
	if s.comp == 0 {
		h, v, base, id = e.hs, e.vs, 0, 0
	}
	bw := (e.w*h + 8*e.hs - 1) / (8 * e.hs)
	bh := (e.h*v + 8*e.vs - 1) / (8 * e.vs)
	p := &progCoder{syms: mem.Uint32.Get(2*bw*bh + 256)[:0], corr: make([]uint8, 0, 1024)}
	pred := int32(0)
	for by := range bh {
		for bx := range bw {
			b := &coefs[(by/v*e.mx+bx/h)*e.blocks+base+by%v*h+bx%h]
			switch {
			case s.se == 0:
				v := int32(b[0])
				d := v - pred
				pred = v
				n := uint(bits.Len32(uint32(max(d, -d))))
				p.sym(uint8(n), uint32(d+d>>31)&(1<<n-1), n)
			case s.ah == 0:
				p.first(b, s)
			default:
				p.refine(b, s)
			}
		}
	}
	p.flushEOB()

	spec := p.hist.spec()
	codes := spec.codes()
	size := 0 // in bits
	for i, n := range p.hist {
		size += int(n) * int(codes[i]&31)
	}
	for _, x := range p.syms {
		size += int(x >> 24 & 31)
	}
	out := mem.Bytes.Get(size/8 + size/1024 + 1024)[:0]
	out = e.appendDHT(out, id|byte(min(s.se, 1)<<4), &spec)
	out = append(out, 0xff, mSOS, 0, 8, 1, byte(s.comp+1), id<<4|id, byte(s.ss), byte(s.se), byte(s.ah<<4|s.al))
	var bb uint64
	var bn uint
	for _, x := range p.syms {
		if x&rawOnly == 0 {
			c := codes[uint8(x)]
			bb = bb<<(c&31) | uint64(c>>8)
			bn += uint(c & 31)
		}
		n := uint(x >> 24 & 31)
		bb = bb<<n | uint64(x>>8&0xffff)
		bn += n
		for bn >= 8 {
			bn -= 8
			c := byte(bb >> bn)
			out = append(out, c)
			if c == 0xff {
				out = append(out, 0)
			}
		}
	}
	mem.Uint32.Put(p.syms)
	if bn > 0 {
		c := byte(bb<<(8-bn)) | 0xff>>bn
		out = append(out, c)
		if c == 0xff {
			out = append(out, 0)
		}
	}
	return out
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
