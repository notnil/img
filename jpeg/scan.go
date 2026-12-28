package jpeg

import (
	"bytes"
	"io"
	"runtime"
	"slices"
	"sync"

	"github.com/notnil/img/internal/par"
)

// scanComp is one component's share of a scan.
type scanComp struct {
	c      *component
	ci     int
	dc, ac *huffTable
}

type scanInfo struct {
	comps  []scanComp
	ss, se int
	ah, al uint
	mcus   int
	ri     int
	// blocks lists the scan component of each block of an interleaved MCU.
	blocks []uint8
}

// scan parses an SOS header and decodes the entropy coded data that follows.
// It returns the number of bytes of data consumed.
func (d *decoder) scan(b, data []byte) (int, error) {
	if d.nComp == 0 {
		return 0, FormatError("missing SOF marker")
	}
	if len(b) < 6 || len(b) > 4+2*d.nComp || len(b)%2 != 0 {
		return 0, FormatError("SOS has wrong length")
	}
	n := int(b[0])
	if len(b) != 4+2*n {
		return 0, FormatError("SOS length inconsistent with number of components")
	}
	s := &scanInfo{se: 63, ri: d.ri}
	hv := 0
	for i := range n {
		sc := scanComp{ci: -1}
		for j := range d.nComp {
			if d.comp[j].id == b[1+2*i] {
				sc.ci, sc.c = j, &d.comp[j]
			}
		}
		if sc.ci < 0 {
			return 0, FormatError("unknown component selector")
		}
		for _, o := range s.comps {
			if o.ci == sc.ci {
				return 0, FormatError("repeated component selector")
			}
		}
		hv += sc.c.h * sc.c.v
		td, ta := b[2+2*i]>>4, b[2+2*i]&15
		if td > 3 || ta > 3 || d.baseline && (td > 1 || ta > 1) {
			return 0, FormatError("bad Huffman table selector")
		}
		sc.dc, sc.ac = d.huff[0][td], d.huff[1][ta]
		// Motion JPEG frames rely on the standard's example tables.
		if sc.dc == nil && td < 2 {
			sc.dc = defaultTables()[2*td]
		}
		if sc.ac == nil && ta < 2 {
			sc.ac = defaultTables()[2*ta+1]
		}
		s.comps = append(s.comps, sc)
	}
	if d.nComp > 1 && hv > 10 {
		return 0, FormatError("total sampling factors too large")
	}
	if d.progressive {
		s.ss, s.se = int(b[1+2*n]), int(b[2+2*n])
		s.ah, s.al = uint(b[3+2*n]>>4), uint(b[3+2*n]&15)
		if s.ss == 0 && s.se != 0 || s.ss > s.se || s.se > 63 {
			return 0, FormatError("bad spectral selection bounds")
		}
		if s.ss != 0 && n != 1 {
			return 0, FormatError("progressive AC coefficients for more than one component")
		}
		if s.ah != 0 && s.ah != s.al+1 {
			return 0, FormatError("bad successive approximation values")
		}
	}
	for _, sc := range s.comps {
		if s.ss == 0 && s.ah == 0 && sc.dc == nil || s.se > 0 && sc.ac == nil {
			return 0, FormatError("uninitialized Huffman table")
		}
	}
	if n == 1 {
		s.blocks = []uint8{0}
		w, h := s.extent(d)
		s.mcus = w * h
	} else {
		s.mcus = d.mx * d.my
		for i, sc := range s.comps {
			for range sc.c.h * sc.c.v {
				s.blocks = append(s.blocks, uint8(i))
			}
		}
	}
	if s.mcus == 0 {
		d.allocate()
		return 0, nil
	}
	// Every block takes at least one bit per scan, so refuse to allocate an
	// image that the data cannot possibly fill.
	if !d.allocated && s.mcus*len(s.blocks)/8 > len(data) {
		return 0, io.ErrUnexpectedEOF
	}
	d.allocate()

	buf := cleanBufs.Get().(*[]byte)
	segs, used := unstuff(buf, data)
	intervals := 1
	if s.ri > 0 {
		intervals = (s.mcus + s.ri - 1) / s.ri
	}
	if len(segs) < intervals {
		cleanBufs.Put(buf)
		if used == len(data) {
			return 0, io.ErrUnexpectedEOF
		}
		return 0, FormatError("missing restart marker")
	}
	segs = segs[:intervals]

	if d.progressive {
		d.scans.add(s, func() error {
			defer cleanBufs.Put(buf)
			return d.progScan(s, segs)
		})
		return used, nil
	}
	defer cleanBufs.Put(buf)
	return used, d.seqScan(s, segs)
}

var defaultTables = sync.OnceValue(func() (t [4]*huffTable) {
	for i := range t {
		t[i] = new(huffTable)
		t[i].init(&stdHuff[i].counts, stdHuff[i].symbols)
	}
	return
})

// extent returns the size in blocks of a non-interleaved scan.
func (s *scanInfo) extent(d *decoder) (w, h int) {
	c := s.comps[0].c
	w = (d.width*c.h + 8*d.maxH - 1) / (8 * d.maxH)
	h = (d.height*c.v + 8*d.maxV - 1) / (8 * d.maxV)
	return
}

// unstuff copies entropy coded data into buf without the zero bytes that
// follow each 0xff, split at restart markers. It returns the segments and the
// offset of the marker that ends the scan.
func unstuff(buf *[]byte, data []byte) (segs [][]byte, used int) {
	if cap(*buf) < len(data) {
		*buf = make([]byte, len(data))
	}
	out := (*buf)[:cap(*buf)]
	w, start, p := 0, 0, 0
	for {
		i := bytes.IndexByte(data[p:], 0xff)
		if i < 0 {
			w += copy(out[w:], data[p:])
			p = len(data)
			break
		}
		w += copy(out[w:], data[p:p+i])
		p += i
		q := p + 1
		for q < len(data) && data[q] == 0xff {
			q++
		}
		if q >= len(data) {
			p = len(data)
			break
		}
		if data[q] == 0 {
			out[w] = 0xff
			w++
			p = q + 1
			continue
		}
		if data[q] >= mRST0 && data[q] <= mRST7 {
			segs = append(segs, out[start:w:w])
			start = w
			p = q + 1
			continue
		}
		break
	}
	return append(segs, out[start:w:w]), p
}

// Coefficients travel from the entropy decoder to the inverse transform as
// tokens: value | position<<16, the last one of a block flagged with tokEnd.
// The first token of a block is its DC coefficient, not yet dequantized and
// relative to the predictor at the start of the run.
const tokEnd = 1 << 24

type tokens struct{ t []uint32 }

var tokenBufs = sync.Pool{New: func() any { return new(tokens) }}

// run is a stretch of consecutively decoded blocks.
type run struct {
	r      bitReader
	pred   [4]int32
	phase  int // index into scanInfo.blocks
	tok    *tokens
	blocks int
	bad    bool
	// The run is expected to cover the bits [from, to), if to is not zero.
	from, to int
}

// grow makes room for more tokens, for all of the run once enough of it has
// been seen to predict how many that takes.
func (u *run) grow() {
	n := len(u.tok.t)
	more := max(1<<14, n/2)
	if used, left := u.r.bitPos()-u.from, u.to-u.r.bitPos(); n >= 1<<14 && used > 0 && left > 0 {
		more = max(1<<14, int(int64(n)*int64(left)/int64(used)*9/8))
	}
	u.tok.t = slices.Grow(u.tok.t, more)
}

// decodeBlock appends the tokens of one block. It reports false when it finds
// an invalid code.
func (u *run) decodeBlock(s *scanInfo, q *[4][64]int32) bool {
	k := int(s.blocks[u.phase])
	sc := &s.comps[k]
	r := &u.r
	if cap(u.tok.t)-len(u.tok.t) < 64 {
		u.grow()
	}
	n0 := len(u.tok.t)
	out := (*[64]uint32)(u.tok.t[n0 : n0+64])

	r.refill()
	var diff int32
	e := sc.dc.lut[r.bb>>(64-lutBits)]
	switch {
	case e&hFull != 0 && e&0xf00 == 0:
		r.drop(int(e & 0xff))
		diff = int32(e) >> 16
	case e&hEOB != 0:
		r.drop(int(e & 0xff))
	default:
		sym, ok := r.symbol(sc.dc)
		if !ok || sym > 16 {
			return false
		}
		if sym > 0 {
			diff = r.extend(int(sym))
		}
	}
	u.pred[k] += diff
	out[0] = uint32(uint16(u.pred[k]))
	n := 1

	ac, qt := sc.ac, &q[k]
	bb, bn, pos, p := r.bb, r.n, r.pos, r.p
	ok := true
	for z := 1; z < 64; z++ {
		if bn < 32 {
			if pos+8 <= len(p) {
				bb |= be64(p, pos) >> (bn & 63)
				pos += (63 - bn) >> 3
				bn |= 56
			} else {
				r.bb, r.n, r.pos = bb, bn, pos
				r.refill()
				bb, bn, pos = r.bb, r.n, r.pos
			}
		}
		e := ac.lut[bb>>(64-lutBits)]
		if e&hFull != 0 {
			bb <<= e & 63
			bn -= int(e & 63)
			z += int(e >> 8 & 15)
			if z > 63 {
				break
			}
			out[n&63] = uint32(uint16(int32(e)>>16*qt[z])) | uint32(unzig[z])<<16
			n++
			continue
		}
		if e&hEOB != 0 {
			bb <<= e & 63
			bn -= int(e & 63)
			break
		}
		sym := e >> 16
		if e&hSlow != 0 {
			r.bb, r.n = bb, bn
			v, good := r.symbol(ac)
			bb, bn = r.bb, r.n
			if !good {
				ok = false
				break
			}
			sym = uint32(v)
		} else {
			bb <<= e & 63
			bn -= int(e & 63)
		}
		size := int(sym & 15)
		if size == 0 {
			if sym != 0xf0 {
				break // EOB, or an EOBn run that sequential mode ignores
			}
			z += 15
			continue
		}
		z += int(sym >> 4)
		if z > 63 {
			break
		}
		v := int32(bb >> (64 - size&63))
		bb <<= size & 63
		bn -= size
		if v < 1<<(size-1) {
			v += -1<<size + 1
		}
		out[n&63] = uint32(uint16(v*qt[z])) | uint32(unzig[z])<<16
		n++
	}
	r.bb, r.n, r.pos = bb, bn, pos
	if !ok {
		u.tok.t = u.tok.t[:n0]
		return false
	}
	out[n-1] |= tokEnd
	u.tok.t = u.tok.t[:n0+n]
	u.blocks++
	if u.phase++; u.phase == len(s.blocks) {
		u.phase = 0
	}
	return true
}

// renderer turns tokens into samples, starting at a given block of the scan.
type renderer struct {
	d      *decoder
	s      *scanInfo
	qdc    [4]int32
	mcu    int // index of the current MCU
	phase  int
	width  int // MCUs in a row
	offs   [][2]int
	coef   [64]int16
	adjust [4]int32 // added to the DC values
}

func (d *decoder) newRenderer(s *scanInfo, block int) *renderer {
	v := &renderer{d: d, s: s, mcu: block / len(s.blocks), phase: block % len(s.blocks)}
	for i, sc := range s.comps {
		v.qdc[i] = int32(d.quant[sc.c.tq][0])
	}
	if len(s.comps) == 1 {
		v.width, _ = s.extent(d)
		v.offs = [][2]int{{0, 0}}
		return v
	}
	v.width = d.mx
	for _, sc := range s.comps {
		for j := range sc.c.h * sc.c.v {
			v.offs = append(v.offs, [2]int{j % sc.c.h, j / sc.c.h})
		}
	}
	return v
}

// render consumes the tokens of n blocks and returns the rest.
func (v *renderer) render(t []uint32, n int) []uint32 {
	single := len(v.s.comps) == 1
	mx, my := v.mcu%v.width, v.mcu/v.width
	for ; n > 0; n-- {
		k := v.s.blocks[v.phase]
		c := v.s.comps[k].c
		bx, by := mx, my
		if !single {
			o := v.offs[v.phase]
			bx, by = mx*c.h+o[0], my*c.v+o[1]
		}
		dst := c.pix[(by*c.stride+bx)*8:]
		dc := (int32(int16(t[0])) + v.adjust[k]) * v.qdc[k]
		if t[0]&tokEnd != 0 {
			fillDC(dst, c.stride, int16(dc))
			t = t[1:]
		} else {
			v.coef[0] = int16(dc)
			i := 1
			for {
				x := t[i]
				v.coef[x>>16&63] = int16(x)
				i++
				if x&tokEnd != 0 {
					break
				}
			}
			t = t[i:]
			idct(dst, c.stride, &v.coef)
			v.coef = [64]int16{}
		}
		if v.phase++; v.phase == len(v.s.blocks) {
			v.phase = 0
			v.mcu++
			if mx++; mx == v.width {
				mx = 0
				my++
			}
		}
	}
	return t
}

// fillDC writes a block whose only coefficient is DC.
func fillDC(dst []byte, stride int, dc int16) {
	x := uint64(uint8(max(0, min(255, (int32(dc)+4)>>3+128)))) * 0x0101010101010101
	for y := range 8 {
		putU64(dst[y*stride:], x)
	}
}

// Images whose entropy coded data is at least this long per worker are
// decoded speculatively in parallel.
const minSplit = 48 << 10

func (d *decoder) seqScan(s *scanInfo, segs [][]byte) error {
	var q [4][64]int32
	for i, sc := range s.comps {
		for z, v := range d.quant[sc.c.tq] {
			q[i][z] = int32(v)
		}
	}
	size := 0
	for _, g := range segs {
		size += len(g)
	}
	workers := min(runtime.GOMAXPROCS(0), 1+size/minSplit)
	if len(segs) == 1 {
		if workers > 1 {
			return d.parallelScan(s, segs[0], &q, workers)
		}
		return d.serialRun(s, segs[0], &q, 0, s.mcus)
	}
	// Restart intervals are independent of each other.
	group := max(1, len(segs)/(workers*4))
	groups := (len(segs) + group - 1) / group
	errs := make([]error, groups)
	par.Each(groups, workers, func(g int) {
		for i := g * group; i < min(len(segs), (g+1)*group); i++ {
			first := i * s.ri
			if errs[g] = d.serialRun(s, segs[i], &q, first, min(s.mcus, first+s.ri)); errs[g] != nil {
				return
			}
		}
	})
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

var errHuffman = FormatError("bad Huffman code")
var errShortData = FormatError("short Huffman data")

// serialRun decodes and renders the MCUs [first, last) from one segment.
func (d *decoder) serialRun(s *scanInfo, seg []byte, q *[4][64]int32, first, last int) error {
	tok := tokenBufs.Get().(*tokens)
	defer tokenBufs.Put(tok)
	u := run{r: bitReader{p: seg}, tok: tok}
	v := d.newRenderer(s, first*len(s.blocks))
	for m := first; m < last; {
		n := min(last-m, 32)
		tok.t = tok.t[:0]
		for range n * len(s.blocks) {
			if !u.decodeBlock(s, q) {
				return errHuffman
			}
		}
		if u.r.overrun() {
			return errShortData
		}
		v.render(tok.t, n*len(s.blocks))
		m += n
	}
	return nil
}

// checkpoint is the state of a speculative run at the start of a block.
type checkpoint struct {
	bit    int
	phase  int
	pred   [4]int32
	tok    int // tokens emitted so far
	blocks int
}

const maxCheckpoints = 2048

// parallelScan decodes one long segment on several goroutines. Each starts at
// a guessed position; Huffman codes resynchronize on their own, so before
// long its block boundaries coincide with the true ones. The goroutine
// working on the preceding part keeps decoding until it meets a boundary the
// next one has recorded, which proves everything after it correct.
func (d *decoder) parallelScan(s *scanInfo, seg []byte, q *[4][64]int32, workers int) error {
	total := s.mcus * len(s.blocks)
	type part struct {
		run
		start  int // bit position of the guess
		checks []checkpoint
		first  checkpoint // where the part becomes valid
		joined int        // part whose checkpoint this one reached, or workers
	}
	parts := make([]*part, workers)
	ready := make([]chan struct{}, workers)
	for i := range parts {
		tok := tokenBufs.Get().(*tokens)
		tok.t = tok.t[:0]
		at := len(seg) / workers * i
		until := len(seg) / workers * (i + 1)
		parts[i] = &part{run: run{r: bitReader{p: seg, pos: at}, tok: tok, from: at * 8, to: until * 8}, start: at * 8}
		ready[i] = make(chan struct{})
	}
	defer func() {
		for _, p := range parts {
			tokenBufs.Put(p.tok)
		}
	}()
	end := len(seg) * 8

	par.Each(workers, workers, func(i int) {
		p := parts[i]
		if i > 0 {
			// Record block boundaries for the predecessor to meet.
			p.checks = make([]checkpoint, 0, maxCheckpoints)
			for len(p.checks) < maxCheckpoints && p.r.bitPos() < end {
				p.checks = append(p.checks, checkpoint{p.r.bitPos(), p.phase, p.pred, len(p.tok.t), p.blocks})
				if !p.decodeBlock(s, q) {
					// Still out of step: try again a little further on.
					p.r.refill()
					p.r.drop(1)
					p.phase = 0
				}
			}
			close(ready[i])
		}
		next := i + 1
		var checks []checkpoint
		stop := end
		if next < workers {
			stop = parts[next].start
		}
		p.joined = workers
		for p.blocks < total+maxCheckpoints {
			if pos := p.r.bitPos(); pos >= stop {
				if pos >= end {
					break
				}
				if checks == nil {
					<-ready[next]
					checks = parts[next].checks
				}
				for len(checks) > 0 && checks[0].bit < pos {
					checks = checks[1:]
				}
				if len(checks) > 0 && checks[0].bit == pos && checks[0].phase == p.phase {
					parts[next].first = checks[0]
					p.joined = next
					break
				}
				if len(checks) == 0 {
					// The neighbor never fell into step: take over its
					// part and aim for the one after.
					next++
					stop, checks = end, nil
					if next < workers {
						stop = parts[next].start
					}
					continue
				}
			}
			if !p.decodeBlock(s, q) {
				p.bad = true
				break
			}
		}
	})

	// Follow the chain of valid parts from the beginning.
	type piece struct {
		p      *part
		tok    int
		block  int // absolute index
		n      int
		adjust [4]int32
	}
	var pieces []piece
	block := 0
	var pred [4]int32
	for i := 0; i < workers && block < total; {
		p := parts[i]
		n := p.blocks - p.first.blocks
		var adj [4]int32
		for k := range adj {
			adj[k] = pred[k] - p.first.pred[k]
		}
		if p.bad && block+n < total {
			return errHuffman
		}
		if p.r.overrun() && block+n <= total && p.joined == workers {
			return errShortData
		}
		n = min(n, total-block)
		pieces = append(pieces, piece{p, p.first.tok, block, n, adj})
		block += n
		for k := range pred {
			pred[k] = p.pred[k] + adj[k]
		}
		i = p.joined
	}
	if block < total {
		return errShortData
	}
	par.Each(len(pieces), workers, func(i int) {
		x := pieces[i]
		v := d.newRenderer(s, x.block)
		v.adjust = x.adjust
		v.render(x.p.tok.t[x.tok:], x.n)
	})
	return nil
}
