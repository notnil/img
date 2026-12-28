package av1

import (
	"errors"
	"math"
	"sync"
	"sync/atomic"

	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
)

// EncodeOptions controls Encode.
type EncodeOptions struct {
	Q       int // quantizer index from 0, which is lossless, to 255
	Effort  int // 1 to 3
	Workers int
}

// searchOptions says how hard to look.
type searchOptions struct {
	modes, uvModes []uint8
	types          []uint8 // transform types for luma
	angles         bool    // fine angles
	filters        bool    // recursive filter prediction
	rect           float32 // ratio of costs up to which rectangles are tried
	full, fullUV   int     // modes priced exactly
	margin         float32 // how much worse than the best guess those may look
	typeMargin     float32 // the same for transform types
	splitTx        uint8   // largest transform to try splitting
	largest        int     // block levels tried
	smallest       int
	skipLimit      float32
	rough          [nBlLevels]float32 // rank from which a block is split unseen
	cdefSample     int                // blocks and strengths to choose directional filters from
	cdefChoices    int
	settled        [nBlLevels]float32 // rank below which it is not split
}

var efforts = [4]searchOptions{
	1: {
		modes:   []uint8{dcPred, vertPred, horPred, smoothPred, paethPred, diagDownRightPred, diagDownLeftPred, horUpPred},
		uvModes: []uint8{smoothPred}, types: []uint8{dctDct, adstAdst}, angles: true, full: 1, fullUV: 1, margin: 1.1, typeMargin: 1.02,
		splitTx: tx4x4, largest: bl32x32, smallest: bl8x8, skipLimit: 60, cdefSample: 16, cdefChoices: 4,
		rough:   [nBlLevels]float32{0, 0.25, 0.5, 2, 99},
		settled: [nBlLevels]float32{0, 0.1, 0.2, 0.6, 99},
	},
	2: {
		modes: []uint8{dcPred, vertPred, horPred, smoothPred, smoothVPred, smoothHPred, paethPred,
			diagDownRightPred, diagDownLeftPred, horUpPred, vertRightPred, horDownPred, vertLeftPred},
		uvModes: []uint8{smoothPred, vertPred, horPred}, types: []uint8{dctDct, adstAdst, adstDct, dctAdst},
		angles: true, full: 3, fullUV: 1, margin: 1.1, typeMargin: 1.04,
		splitTx: tx32x32, largest: bl64x64, smallest: bl8x8, skipLimit: 40, cdefSample: 32, cdefChoices: 5,
		rough:   [nBlLevels]float32{0, 0.35, 0.8, 4, 99},
		settled: [nBlLevels]float32{0, 0.05, 0.12, 0.45, 99},
	},
	3: {
		modes: []uint8{dcPred, vertPred, horPred, smoothPred, smoothVPred, smoothHPred, paethPred,
			diagDownRightPred, diagDownLeftPred, horUpPred, vertRightPred, horDownPred, vertLeftPred},
		uvModes: []uint8{smoothPred, vertPred, horPred, paethPred}, types: []uint8{dctDct, adstAdst, adstDct, dctAdst, idtx},
		angles: true, filters: true, rect: 1.15, full: 3, fullUV: 2, margin: 1.2, typeMargin: 1.1,
		splitTx: tx64x64, largest: bl64x64, smallest: nBlLevels, skipLimit: 20, cdefSample: 100, cdefChoices: 12,
		rough:   [nBlLevels]float32{0, 0.7, 2, 99, 99},
		settled: [nBlLevels]float32{0, 0, 0.05, 0.2, 0.6},
	},
}

// encoder holds a picture while it is encoded. Its decoder carries the
// reconstruction and the header.
type encoder struct {
	d       *decoder
	src     [3]Plane
	planes  int
	quant   [3]quantizer
	lambda  float32
	invRoot float32 // 1/sqrt(lambda)
	cells   []cell
	opt     searchOptions
}

var errSize = errors.New("av1: picture is too large")

// Encode codes a frame as a sequence header and a key frame. It returns the
// open bitstream units and, on its own, the sequence header unit. It releases
// the frame.
func Encode(f *Frame, o EncodeOptions) (data, seq []byte, err error) {
	if f.W < 1 || f.H < 1 || f.W > 65536 || f.H > 65536 || int64(f.W)*int64(f.H) > maxSamples {
		return nil, nil, errSize
	}
	s := &seqHeader{
		still: true, reduced: true, maxW: f.W, maxH: f.H, filterIntra: o.Effort > 2, intraEdge: true,
		screenContent: adaptive, intMV: adaptive, cdef: o.Q > 0,
		bitDepth: f.BitDepth, mono: f.Mono, pri: f.Primaries, trc: f.Transfer, mtrx: f.Matrix,
		fullRange: f.FullRange, subX: f.SubX, subY: f.SubY,
	}
	switch {
	case f.Mono:
		s.subX, s.subY = 1, 1
	case f.SubX == 0 && f.SubY == 0:
		s.profile = 1
	case f.SubX == 1 && f.SubY == 0:
		s.profile = 2
	}
	if f.BitDepth == 12 {
		s.profile = 2
	}
	h := &frameHeader{
		key: true, w: f.W, h: f.H, upW: f.W, denom: 8, qidx: o.Q, refresh: 0xff,
		txSwitchable: o.Q > 0, lfIntra: 1,
	}
	h.allLossles = o.Q == 0
	fill(h.lossless[:], o.Q == 0)
	fill(h.segQ[:], o.Q)
	h.layTiles()

	d := &decoder{
		s: s, h: h, workers: par.Workers(o.Workers), sx: s.subX, sy: s.subY, layout: s.layout(),
		bw: (h.w + 7) >> 3 << 1, bh: (h.h + 7) >> 3 << 1, sbStep: 16, maxv: 1<<s.bitDepth - 1,
	}
	d.w64, d.h64 = (d.bw+15)>>4, (d.bh+15)>>4
	e := &encoder{d: d, planes: f.Count(), opt: efforts[clip(o.Effort, 1, 3)]}
	e.load(f)
	e.cells = cellPool.Zeroed(d.bw * d.bh)
	dq := &dqTbl[(s.bitDepth-8)/2][o.Q]
	for p := range e.quant {
		e.quant[p] = newQuantizer(dq[0], dq[1])
	}
	step := e.quant[0].stepAC
	e.lambda = lambdaScale * step * step
	e.invRoot = float32(1 / math.Sqrt(float64(e.lambda)))

	if o.Q > 0 {
		d.coded = make([]bool, d.bw/2*(d.bh/2))
		d.lf[0] = mem.Bytes.Zeroed(d.bw * d.bh)
		if e.planes > 1 {
			d.lf[1] = mem.Bytes.Zeroed(d.bw >> d.sx * (d.bh >> d.sy))
		}
	}
	outs := e.search()
	if o.Q > 0 {
		e.chooseFilters()
	}
	tiles := make([][]byte, h.tileCols*h.tileRows)
	for p := range e.planes {
		mem.Uint16.Put(e.src[p].Pix)
		mem.Uint16.Put(d.pl[p].Pix)
	}
	mem.Bytes.Put(d.lf[0])
	mem.Bytes.Put(d.lf[1])
	cellPool.Put(e.cells)
	par.Each(len(tiles), d.workers, func(i int) { tiles[i] = e.writeTile(i, outs) })

	seq = appendUnit(nil, obuSequence, s.marshal())
	fh := &headerWriter{}
	h.marshal(fh, s)
	fh.align()
	if len(tiles) > 1 {
		fh.put(0, 1)
		fh.align()
	}
	body := fh.b
	size := len(body)
	for _, t := range tiles {
		size += len(t) + 4
	}
	body = append(mem.Bytes.Get(size)[:0], body...)
	for i, t := range tiles {
		if i < len(tiles)-1 {
			n := len(t) - 1
			body = append(body, byte(n), byte(n>>8), byte(n>>16), byte(n>>24))
		}
		body = append(body, t...)
		mem.Bytes.Put(t)
	}
	data = appendUnit(append(mem.Bytes.Get(size + len(seq) + 16)[:0], seq...), obuFrame, body)
	mem.Bytes.Put(body)
	return data, seq, nil
}

const lambdaScale = 0.12

// load copies the picture and repeats its borders to whole superblocks.
func (e *encoder) load(f *Frame) {
	d := e.d
	padW, padH := (d.bw+15)&^15*4, (d.bh+15)&^15*4
	for p := range e.planes {
		sx, sy := subOf(p, d.sx), subOf(p, d.sy)
		in := &f.Planes[p]
		e.src[p] = newPlane(in.W, in.H, padW>>sx, padH>>sy)
		out := &e.src[p]
		w := padW >> sx
		par.Rows(padH>>sy, 256, d.workers, func(lo, hi int) {
			for y := lo; y < hi; y++ {
				row := out.Pix[y*out.Stride:][:w]
				copy(row, in.Row(min(y, in.H-1)))
				fill(row[in.W:], row[in.W-1])
			}
		})
	}
	f.Release()
	// The reconstruction can now take over the memory of the frame.
	for p := range e.planes {
		sx, sy := subOf(p, d.sx), subOf(p, d.sy)
		d.pl[p] = newPlane(e.src[p].W, e.src[p].H, padW>>sx, padH>>sy)
	}
}

// layTiles splits the picture into as few tiles as the format allows.
func (h *frameHeader) layTiles() {
	sbw, sbh := (h.w+63)>>6, (h.h+63)>>6
	h.log2Cols = tileLog2(64, sbw)
	minTiles := max(tileLog2(4096*2304>>12, sbw*sbh), h.log2Cols)
	h.log2Rows = min(max(minTiles-h.log2Cols, 0), tileLog2(1, min(sbh, 64)))
	w, n := 1+(sbw-1)>>h.log2Cols, 1+(sbh-1)>>h.log2Rows
	for x := 0; x < sbw; x += w {
		h.colStart = append(h.colStart, x)
	}
	for y := 0; y < sbh; y += n {
		h.rowStart = append(h.rowStart, y)
	}
	h.tileCols, h.tileRows = len(h.colStart), len(h.rowStart)
	h.colStart = append(h.colStart, sbw)
	h.rowStart = append(h.rowStart, sbh)
	h.tileSizeBytes = 4
}

func (e *encoder) newWriter(i int) *writer {
	d, h := e.d, e.d.h
	col, row := i%h.tileCols, i/h.tileCols
	w := &writer{
		d: d, cdf: new(cdfs),
		x0: h.colStart[col] * 16, x1: min(h.colStart[col+1]*16, d.bw),
		y0: h.rowStart[row] * 16, y1: min(h.rowStart[row+1]*16, d.bh),
		left: newEdgeState(64, false),
	}
	w.sym.init()
	return w
}

// search chooses the coding of every superblock row, in parallel. Each row
// stays two superblocks behind the one above it, whose samples it predicts
// from and whose adapted distributions it starts with, so the result does not
// depend on timing.
func (e *encoder) search() [][]encOutput {
	d, h := e.d, e.d.h
	type job struct {
		tile, row int
		above     *edgeState
		done      []progress
		cdfs      []cdfs
	}
	var jobs []job
	outs := make([][]encOutput, h.tileCols*h.tileRows)
	for i := range outs {
		w := e.newWriter(i)
		above := newEdgeState(w.x1-w.x0+48, false)
		above.reset()
		rows := (w.y1 - w.y0 + 15) >> 4
		outs[i] = make([]encOutput, rows*((w.x1-w.x0+15)>>4))
		done := make([]progress, rows)
		for k := range done {
			done[k].cond.L = &done[k].mu
		}
		starts := make([]cdfs, rows+1)
		starts[0].init(h.qidx)
		for r := range rows {
			jobs = append(jobs, job{i, r, above, done, starts})
		}
	}
	var next atomic.Int64
	run := func() {
		s := &search{e: e, d: d, c: new(costs)}
		for {
			n := int(next.Add(1)) - 1
			if n >= len(jobs) {
				return
			}
			j := &jobs[n]
			w := e.newWriter(j.tile)
			w.above, w.sym.dry, w.mark = j.above, true, d.coded != nil
			s.w = w
			s.r = &recon{d: d, x0: w.x0, x1: w.x1, y0: w.y0, y1: w.y1}
			cols := (w.x1 - w.x0 + 15) >> 4
			y := w.y0 + j.row*16
			for col := range cols {
				if j.row > 0 {
					j.done[j.row-1].wait(min(col+2, cols))
				}
				if col == 0 {
					*w.cdf = j.cdfs[j.row]
					w.startRow(y)
				}
				s.c.update(w.cdf, e.lambda, d.sx, d.sy)
				s.out.reset()
				s.region(bl64x64, w.x0+col*16, y, hasTR, float32(math.Inf(1)))
				w.in, w.at = &s.out, encMark{}
				w.superblock(w.x0+col*16, y, 0)
				outs[j.tile][j.row*cols+col] = s.out.keep()
				if col == min(1, cols-1) {
					j.cdfs[j.row+1] = *w.cdf
				}
				j.done[j.row].set(col + 1)
			}
		}
	}
	var wg sync.WaitGroup
	for range d.workers - 1 {
		wg.Go(run)
	}
	run()
	wg.Wait()
	return outs
}

func (e *encoder) writeTile(i int, outs [][]encOutput) []byte {
	d := e.d
	w := e.newWriter(i)
	w.cdf.init(d.h.qidx)
	w.above = newEdgeState(w.x1-w.x0+48, false)
	w.above.reset()
	k := 0
	for y := w.y0; y < w.y1; y += 16 {
		w.startRow(y)
		for x := w.x0; x < w.x1; x += 16 {
			w.in, w.at = &outs[i][k], encMark{}
			cdef := int8(-1)
			if d.cdefIdx != nil {
				cdef = d.cdefIdx[y>>4*d.w64+x>>4]
			} else if !d.h.allLossles {
				cdef = 0
			}
			w.superblock(x, y, cdef)
			outs[i][k].release()
			k++
		}
	}
	return w.sym.finish()
}
