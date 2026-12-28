package av1

import (
	"sync"
	"sync/atomic"

	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
)

// maxSamples bounds the luma size of a frame.
const maxSamples = 1 << 28

// decoder holds one frame while it is decoded.
type decoder struct {
	s       *seqHeader
	h       *frameHeader
	workers int

	sx, sy   int // chroma subsampling
	layout   int
	bw, bh   int // size in units of four samples, rounded up to eight samples
	sbStep   int // superblock size in the same units
	w64, h64 int
	maxv     int

	pl     [3]Plane
	cdefPl [3]Plane

	cdefIdx   []int8 // for each 64x64, nil without CDEF
	coded     []bool // 8x8 blocks with residual
	deblocked bool   // by decodeTiles
	segMap    []uint8
	refs      []refBlock
	restore   bool
	lr        [3]lrPlane

	lf      [2][]uint8 // transform edges of luma and chroma
	lvl     [][4]uint8 // filter level of each 4x4 when they vary
	flatLvl [4]uint8   // filter level of every block otherwise
	lim     [64]limits
}

// Options controls decoding.
type Options struct {
	Workers int  // goroutines, 0 for GOMAXPROCS
	NoGrain bool // leave out film grain synthesis
}

// Decode decodes the first picture of a sequence of open bitstream units that
// does not depend on another. Of several such pictures, as in a layered image,
// the last is returned. more reports that others follow which refine it but
// need inter prediction.
func Decode(data []byte, o Options) (f *Frame, more bool, err error) {
	var (
		seq   *seqHeader
		h     *frameHeader
		tiles [][]byte
		last  struct {
			s     *seqHeader
			h     *frameHeader
			tiles [][]byte
		}
	)
	finish := func() {
		if h != nil && len(tiles) == h.tileCols*h.tileRows {
			last.s, last.h, last.tiles = seq, h, tiles
			h = nil
		}
	}
	units := 0
	for len(data) > 0 {
		u, rest, err := nextUnit(data)
		if err != nil {
			if last.h != nil {
				break
			}
			return nil, false, err
		}
		data = rest
		if seq != nil && u.ext && seq.opIdc[0] != 0 &&
			(seq.opIdc[0]>>u.tid&1 == 0 || seq.opIdc[0]>>(u.sid+8)&1 == 0) {
			continue
		}
		switch u.typ {
		case obuTemporal:
			if units++; units > 1 && last.h != nil {
				data = nil
			}
		case obuSequence:
			if seq, err = parseSeqHeader(u.data); err != nil {
				return nil, false, err
			}
			h = nil
		case obuFrame, obuFrameHeader:
			if seq == nil {
				return nil, false, errInvalid
			}
			if h != nil {
				continue // a repeated header
			}
			r := &bitReader{data: u.data}
			fh, kind, err := parseFrameHeader(r, seq, u.tid, u.sid)
			if err != nil {
				return nil, false, err
			}
			if kind != kindFrame {
				if last.h == nil {
					return nil, false, ErrUnsupported
				}
				data, more = nil, true
				continue
			}
			h, tiles = fh, nil
			if u.typ == obuFrame {
				r.align()
				if tiles, err = h.tileGroup(tiles, u.data[min(r.pos>>3, len(u.data)):]); err != nil {
					return nil, false, err
				}
				finish()
			}
		case obuTileGroup:
			if h == nil {
				continue
			}
			if tiles, err = h.tileGroup(tiles, u.data); err != nil {
				return nil, false, err
			}
			finish()
		}
	}
	if last.h == nil {
		return nil, false, errShort
	}
	f, err = decodeFrame(last.s, last.h, last.tiles, o)
	return f, more, err
}

// ReadConfig returns the properties of a picture without decoding it.
func ReadConfig(data []byte) (*Frame, error) {
	for len(data) > 0 {
		u, rest, err := nextUnit(data)
		if err != nil {
			return nil, err
		}
		data = rest
		if u.typ == obuSequence {
			s, err := parseSeqHeader(u.data)
			if err != nil {
				return nil, err
			}
			return newFrame(s, s.maxW, s.maxH), nil
		}
	}
	return nil, errShort
}

func newFrame(s *seqHeader, w, h int) *Frame {
	return &Frame{
		W: w, H: h, BitDepth: s.bitDepth, SubX: s.subX, SubY: s.subY, Mono: s.mono,
		FullRange: s.fullRange, Primaries: s.pri, Transfer: s.trc, Matrix: s.mtrx,
	}
}

const (
	obuSequence    = 1
	obuTemporal    = 2
	obuFrameHeader = 3
	obuTileGroup   = 4
	obuFrame       = 6
)

type unit struct {
	typ, tid, sid int
	ext           bool
	data          []byte
}

func nextUnit(b []byte) (u unit, rest []byte, err error) {
	h := b[0]
	if h&0x80 != 0 {
		return u, nil, errInvalid
	}
	u.typ = int(h >> 3 & 15)
	b = b[1:]
	if u.ext = h&4 != 0; u.ext {
		if len(b) == 0 {
			return u, nil, errShort
		}
		u.tid, u.sid = int(b[0]>>5), int(b[0]>>3&3)
		b = b[1:]
	}
	size := uint64(len(b))
	if h&2 != 0 {
		size = 0
		for i := 0; ; i++ {
			if i >= len(b) || i == 8 {
				return u, nil, errShort
			}
			size |= uint64(b[i]&0x7f) << (7 * i)
			if b[i]&0x80 == 0 {
				b = b[i+1:]
				break
			}
		}
		if size > uint64(len(b)) {
			return u, nil, errShort
		}
	}
	u.data = b[:size]
	return u, b[size:], nil
}

// tileGroup appends the data of each tile in a tile group.
func (h *frameHeader) tileGroup(tiles [][]byte, data []byte) ([][]byte, error) {
	n := h.tileCols * h.tileRows
	start, end := 0, n-1
	r := &bitReader{data: data}
	if n > 1 && r.flag() {
		b := h.log2Cols + h.log2Rows
		start, end = r.bits(b), r.bits(b)
	}
	r.align()
	if r.err || start != len(tiles) || end < start || end >= n {
		return nil, errInvalid
	}
	data = data[r.pos>>3:]
	for i := start; i <= end; i++ {
		size := len(data)
		if i < end {
			if len(data) < h.tileSizeBytes {
				return nil, errShort
			}
			size = 0
			for k := range h.tileSizeBytes {
				size |= int(data[k]) << (8 * k)
			}
			size++
			data = data[h.tileSizeBytes:]
		}
		if size == 0 || size > len(data) {
			return nil, errShort
		}
		tiles = append(tiles, data[:size])
		data = data[size:]
	}
	return tiles, nil
}

func newPlane(w, h, padW, padH int) Plane {
	st := (padW + 31) &^ 31
	return Plane{Pix: mem.Uint16.Zeroed(st*padH + 32), Stride: st, W: w, H: h}
}

func decodeFrame(s *seqHeader, h *frameHeader, tiles [][]byte, o Options) (*Frame, error) {
	if int64(h.upW)*int64(h.h) > maxSamples {
		return nil, errInvalid
	}
	d := &decoder{
		s: s, h: h, workers: par.Workers(o.Workers), sx: s.subX, sy: s.subY, layout: s.layout(),
		bw: (h.w + 7) >> 3 << 1, bh: (h.h + 7) >> 3 << 1, sbStep: 16 << b2i(s.sb128),
		maxv: 1<<s.bitDepth - 1,
	}
	d.w64, d.h64 = (d.bw+15)>>4, (d.bh+15)>>4
	planes := 1
	if !s.mono {
		planes = 3
	}
	// Blocks may reach past the picture by up to a superblock.
	padW, padH := (d.bw+d.sbStep-1)&^(d.sbStep-1)*4, (d.bh+d.sbStep-1)&^(d.sbStep-1)*4
	alloc := func(w int) (pl [3]Plane) {
		for p := range planes {
			sx, sy := 0, 0
			if p > 0 {
				sx, sy = d.sx, d.sy
			}
			pl[p] = newPlane((w+sx)>>sx, (h.h+sy)>>sy, max(padW, w)>>sx, padH>>sy)
		}
		return
	}
	d.pl = alloc(h.w)

	cdef := h.cdefDamping > 0 && (h.cdefBits > 0 || h.cdefY[0]|h.cdefUV[0] != 0)
	if cdef {
		d.cdefIdx = make([]int8, d.w64*d.h64)
		fill(d.cdefIdx, -1)
		d.coded = make([]bool, d.bw/2*(d.bh/2))
	}
	if h.segEnabled {
		d.segMap = make([]uint8, d.bw*d.bh)
	}
	if h.intrabc {
		d.refs = make([]refBlock, d.bw*d.bh)
	}
	for p := range planes {
		if h.lrType[p] == restoreNone {
			continue
		}
		d.restore = true
		sx, sy := 0, 0
		if p > 0 {
			sx, sy = d.sx, d.sy
		}
		u := h.lrUnit[p]
		n := func(v int) int { return max(1, (v+1<<u>>1)>>u) }
		g := lrPlane{cols: n((h.upW + sx) >> sx), rows: n((h.h + sy) >> sy)}
		g.units = make([]lrParams, g.cols*g.rows)
		d.lr[p] = g
	}
	deblock := h.lfLevel[0]|h.lfLevel[1] != 0
	if deblock {
		d.lf[0] = mem.Bytes.Zeroed(d.bw * d.bh)
		if planes > 1 {
			d.lf[1] = mem.Bytes.Zeroed(d.bw >> d.sx * (d.bh >> d.sy))
		}
		vary := h.deltaLF
		for i := range h.seg {
			vary = vary || h.seg[i].lf != [4]int{}
		}
		if vary {
			d.lvl = make([][4]uint8, d.bw*d.bh)
		}
		t := &tile{d: d}
		t.setLevels()
		d.flatLvl = t.lvl[0]
		for i := range d.lim {
			d.lim[i] = limitsOf(i, d.h.sharpness, d.s.bitDepth)
		}
	}

	if err := d.decodeTiles(tiles); err != nil {
		return nil, err
	}

	if deblock && !d.deblocked {
		for _, vertical := range [2]bool{true, false} {
			for p := range planes {
				n := d.bh
				n >>= subOf(p, d.sy)
				par.Rows(n, 8, d.workers, func(lo, hi int) { d.deblock(p, lo, hi, vertical) })
			}
		}
	}
	mem.Bytes.Put(d.lf[0])
	mem.Bytes.Put(d.lf[1])
	free := func(pl [3]Plane) {
		for p := range pl {
			mem.Uint16.Put(pl[p].Pix)
		}
	}
	up := func(from [3]Plane) [3]Plane {
		to := alloc(h.upW)
		for p := range planes {
			upscale(&to[p], &from[p], from[p].W, d.bw*4>>subOf(p, d.sx), d.maxv, d.workers)
		}
		return to
	}
	scaled := h.w != h.upW
	var edges [3][]uint16
	if d.restore {
		if scaled {
			full := up(d.pl)
			edges = d.stripeEdges(&full)
			free(full)
		} else {
			edges = d.stripeEdges(&d.pl)
		}
	}
	if cdef {
		d.applyCDEF()
	}
	if scaled {
		full := up(d.pl)
		free(d.pl)
		d.pl = full
	}
	for p := range planes {
		if h.lrType[p] != restoreNone {
			d.restorePlane(p, &d.pl[p], edges[p])
			mem.Uint16.Put(edges[p])
		}
	}
	if h.grain != nil && !o.NoGrain {
		d.addGrain(&d.pl)
	}
	f := newFrame(s, h.upW, h.h)
	f.Planes = d.pl
	return f, nil
}

func (d *decoder) newTile(i int, data []byte) *tile {
	h := d.h
	col, row := i%h.tileCols, i/h.tileCols
	t := &tile{
		d: d, cdf: new(cdfs),
		x0: h.colStart[col] * d.sbStep, x1: min(h.colStart[col+1]*d.sbStep, d.bw),
		y0: h.rowStart[row] * d.sbStep, y1: min(h.rowStart[row+1]*d.sbStep, d.bh),
	}
	t.cdf.init(h.qidx)
	t.sym.init(data, h.noCDFUpdate)
	t.above = newEdgeState(t.x1-t.x0+48, h.screenContent)
	t.above.reset()
	t.left = newEdgeState(64, h.screenContent)
	t.setQ(h.qidx)
	t.setLevels()
	for p := range t.lr {
		t.lr[p] = lrParams{v: [3]int8{3, -7, 15}, h: [3]int8{3, -7, 15}, w: [2]int8{-32, 31}}
	}
	return t
}

func (d *decoder) decodeTiles(tiles [][]byte) error {
	errs := make([]error, len(tiles))
	rows := 0
	for i := range d.h.tileRows {
		rows = max(rows, d.h.rowStart[i+1]-d.h.rowStart[i])
	}
	if d.workers == 1 || len(tiles) >= d.workers || rows == 1 {
		par.Each(len(tiles), d.workers, func(i int) { errs[i] = d.newTile(i, tiles[i]).run() })
	} else {
		var wg sync.WaitGroup
		for i := range tiles {
			wg.Go(func() { errs[i] = d.newTile(i, tiles[i]).runParallel(d.workers) })
		}
		wg.Wait()
	}
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func (t *tile) newRecon() *recon {
	return &recon{d: t.d, x0: t.x0, x1: t.x1, y0: t.y0, y1: t.y1}
}

// run decodes a tile on the calling goroutine.
func (t *tile) run() error {
	r := t.newRecon()
	t.out = outputs.Get().(*output)
	defer func() { outputs.Put(t.out) }()
	for y := t.y0; y < t.y1; y += t.d.sbStep {
		t.out.reset()
		t.parseRow(y)
		if t.out.err != nil {
			return t.out.err
		}
		c := cursor{o: t.out}
		for i := range t.out.blocks {
			r.block(&c, &t.out.blocks[i])
		}
	}
	return nil
}

var outputs = sync.Pool{New: func() any { return new(output) }}

// progress counts the superblocks of a row that are done.
type progress struct {
	n       atomic.Int32
	waiting atomic.Int32
	mu      sync.Mutex
	cond    sync.Cond
}

func (p *progress) set(n int) {
	p.n.Store(int32(n))
	if p.waiting.Load() != 0 {
		p.mu.Lock()
		p.cond.Broadcast()
		p.mu.Unlock()
	}
}

func (p *progress) wait(n int) {
	if p.n.Load() >= int32(n) {
		return
	}
	p.mu.Lock()
	p.waiting.Add(1)
	for p.n.Load() < int32(n) {
		p.cond.Wait()
	}
	p.waiting.Add(-1)
	p.mu.Unlock()
}

// runParallel parses on one goroutine and rebuilds rows of superblocks on
// others, each row staying behind the one above it.
func (t *tile) runParallel(workers int) error {
	d := t.d
	step := d.sbStep
	rows := (t.y1 - t.y0 + step - 1) / step
	cols := (t.x1 - t.x0 + step - 1) / step
	lag := 1
	if d.h.intrabc {
		lag = 96 / step
	}
	done := make([]progress, rows)
	for i := range done {
		done[i].cond.L = &done[i].mu
	}
	workers = min(workers, rows)
	type job struct {
		row int
		o   *output
	}
	// With a single tile, rows are deblocked as soon as nothing is predicted from
	// them any more, while they are still in the cache.
	filter := len(d.h.colStart) == 2 && len(d.h.rowStart) == 2 && d.lf[0] != nil
	d.deblocked = filter
	upright := make([]progress, rows)
	for i := range upright {
		upright[i].cond.L = &upright[i].mu
	}
	deblock := func(row int) {
		y0 := t.y0 + row*step
		y1 := min(y0+step, t.y1)
		for p := range d.planes() {
			sy := subOf(p, d.sy)
			d.deblock(p, y0>>sy, y1>>sy, true)
		}
		upright[row].set(1)
		if row > 0 {
			upright[row-1].wait(1)
		}
		for p := range d.planes() {
			sy := subOf(p, d.sy)
			d.deblock(p, y0>>sy, y1>>sy, false)
		}
	}
	work := make(chan job, rows)
	// Rows on their way hold one of these. Those done last are used first, as
	// their memory is large.
	slots := make(chan struct{}, workers+2)
	var mu sync.Mutex
	var free []*output
	most := 0 // coefficients in a row so far
	take := func() *output {
		slots <- struct{}{}
		mu.Lock()
		defer mu.Unlock()
		if n := len(free); n > 0 {
			o := free[n-1]
			free = free[:n-1]
			return o
		}
		return outputs.Get().(*output)
	}
	give := func(o *output) {
		mu.Lock()
		free = append(free, o)
		mu.Unlock()
		<-slots
	}
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			r := t.newRecon()
			for j := range work {
				c := cursor{o: j.o}
				b := 0
				for col, end := range j.o.sbEnd {
					if j.row > 0 {
						done[j.row-1].wait(min(col+1+lag, cols))
					}
					for ; b < int(end); b++ {
						r.block(&c, &j.o.blocks[b])
					}
					done[j.row].set(col + 1)
				}
				give(j.o)
				if filter && j.row > 0 {
					deblock(j.row - 1)
				}
				if filter && j.row == rows-1 {
					deblock(j.row)
				}
			}
		})
	}
	var err error
	for i := range rows {
		t.out = take()
		t.out.reset()
		if cap(t.out.coef) < most {
			t.out.coef = make([]coef, 0, most+most/4)
		}
		t.parseRow(t.y0 + i*step)
		if err = t.out.err; err != nil {
			break
		}
		most = max(most, len(t.out.coef))
		work <- job{i, t.out}
	}
	close(work)
	wg.Wait()
	for _, o := range free {
		outputs.Put(o)
	}
	return err
}
