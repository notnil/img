package hevc

import (
	"errors"
	"math"
	"sync"
	"sync/atomic"

	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
	"github.com/notnil/img/internal/yuv"
)

// EncodeOptions controls Encode.
type EncodeOptions struct {
	QP       int // quantization parameter from 0 to 51
	Lossless bool
	Effort   int // 1 to 3
	Workers  int
}

// searchOptions says how hard to look.
type searchOptions struct {
	step      int     // between the directions tried first
	around    int     // how many of the best directions to refine
	full      int     // luma modes priced exactly
	fullUV    int     // the same for chroma
	margin    float32 // how much worse than the best guess those may look
	splitTx   bool    // try four transforms in a coding unit
	skip      bool    // try blocks without a transform
	parts     float32 // bits per sample from which four modes are tried in 8x8
	skipLimit float32 // bits below which a unit is not split
	rough     float32 // rank per sample from which units are split unseen
	settled   float32 // and below which they are not split
	sao       bool
}

var efforts = [4]searchOptions{
	1: {step: 4, around: 1, full: 1, fullUV: 1, margin: 1.1, parts: 0.8, skipLimit: 12, rough: 1.5, settled: 0.1},
	2: {step: 4, around: 2, full: 3, fullUV: 1, margin: 1.15, skip: true, parts: 0.4, skipLimit: 6, rough: 3, settled: 0.03, sao: true},
	3: {step: 2, around: 2, full: 6, fullUV: 3, margin: 1.3, splitTx: true, skip: true, skipLimit: 0, rough: 99, sao: true},
}

// scales are what depends on the quantization parameter.
type scales struct {
	step [3]float32 // of the quantizer
	inv  [3]float32 // price of squared error in bits
	root float32    // square root of that for luma
}

// encoder holds a picture while it is encoded. The embedded picture carries
// the reconstruction.
type encoder struct {
	*picture
	seg      *segment
	src      [3]yuv.Plane
	scales   [52]scales
	targets  []int8 // quantization parameters by coding tree block
	lossless bool
	opt      searchOptions
	workers  int
	trees    []treeOutput
}

var errSize = errors.New("hevc: picture is too large")

const (
	lambdaScale  = 0.1  // price of a bit in squared quantizer steps
	chromaWeight = 1.25 // of errors in chroma against those in luma
	adaptation   = 0.7  // change of the quantizer for twice the variance
)

// Encode codes a frame as one intra picture. It returns the content of an hvcC
// box and the slice after its size in four bytes, and releases the frame. Frames with subsampled
// chroma must have an even size.
func Encode(f *yuv.Frame, o EncodeOptions) (config, data []byte, err error) {
	e, err := newEncoder(f, o)
	if err != nil {
		return nil, nil, err
	}
	e.search()
	e.deblock(e.workers)
	if e.sao {
		e.chooseOffsets()
	}
	e.frame.Release()
	for c := range e.src {
		mem.Uint16.Put(e.src[c].Pix)
	}
	return e.write()
}

func newEncoder(f *yuv.Frame, o EncodeOptions) (*encoder, error) {
	if f.W < 1 || f.H < 1 || f.W > 65535-8 || f.H > 65535-8 || int64(f.W)*int64(f.H) > maxPixels {
		return nil, errSize
	}
	e := &encoder{lossless: o.Lossless, workers: par.Workers(o.Workers), opt: efforts[min(max(o.Effort, 1), 3)]}
	s := &sps{
		w: (f.W + 7) &^ 7, h: (f.H + 7) &^ 7, depthY: f.BitDepth, depthC: f.BitDepth,
		minCb: 3, ctb: 5, minTb: 2, maxTb: 5, sao: e.opt.sao && !o.Lossless, strongSmoothing: true,
		fullRange: f.FullRange, primaries: f.Primaries, transfer: f.Transfer, matrix: f.Matrix,
	}
	if !f.Mono {
		s.chroma, s.subX, s.subY = 3-2*f.SubX, f.SubX, f.SubY
	}
	if e.opt.splitTx {
		s.maxDepthIntra = 1
	}
	s.crop = [4]int{0, s.w - f.W, 0, s.h - f.H}
	s.ctbW, s.ctbH = (s.w+1<<s.ctb-1)>>s.ctb, (s.h+1<<s.ctb-1)>>s.ctb
	p := &pps{
		sps: s, initQP: o.QP, signHiding: !o.Lossless, transformSkip: e.opt.skip && !o.Lossless, maxSkip: 2,
		bypass: o.Lossless, noDeblock: o.Lossless, wavefront: true, acrossTiles: true,
		colBd: []int{0, s.ctbW}, rowBd: []int{0, s.ctbH},
	}
	if o.Lossless {
		s.skipContext, s.riceAdaptation = true, true
		s.skipRotation, s.implicitRdpcm = true, true
		p.crossComponent = s.chroma == 3
	}
	p.cuDelta = !o.Lossless
	p.scan()
	h := &sliceHeader{pps: p, qp: o.QP, sao: [2]bool{s.sao, s.sao && !f.Mono}, noDeblock: p.noDeblock}
	e.seg = &segment{sliceHeader: h}

	n := s.ctbW * s.ctbH
	shape := *f
	e.picture = &picture{
		sps: s, pps: p, frame: shape.New(s.w, s.h),
		slices: make([]*sliceHeader, n), w4: s.w >> 2, w8: s.w >> 3,
		params: make([]saoParams, n), rows: make([]progress, s.ctbH),
	}
	e.maps()
	for i := range e.rows {
		e.rows[i].cond = sync.NewCond(&e.rows[i].mu)
	}
	for i := range e.slices {
		e.slices[i] = h
	}
	e.trees = make([]treeOutput, n)

	w := worker{picture: e.picture, seg: e.seg}
	for qp := range e.scales {
		k := &e.scales[qp]
		w.lumaQP = qp
		for c := range f.Count() {
			q := w.quantizer(c)
			k.step[c] = float32(levelScale[q%6]<<(q/6)) / 64
			k.inv[c] = 1 / (lambdaScale * k.step[c] * k.step[c])
			if c > 0 {
				k.inv[c] *= chromaWeight
			}
		}
		k.root = float32(math.Sqrt(float64(k.inv[0])))
		if o.Lossless {
			k.root = 0.3
		}
	}

	// Copy the picture and repeat its borders.
	dst := e.frame.New(s.w, s.h)
	for c := range f.Count() {
		in, out := &f.Planes[c], &dst.Planes[c]
		par.Rows(out.H, 256, e.workers, func(lo, hi int) {
			for y := lo; y < hi; y++ {
				row := out.Row(y)
				copy(row, in.Row(min(y, in.H-1)))
				spread(row[in.W:], row[in.W-1])
			}
		})
		e.src[c] = *out
	}
	f.Release()
	e.targets = make([]int8, n)
	for i := range e.targets {
		e.targets[i] = int8(o.QP)
	}
	if p.cuDelta {
		e.adapt(o.QP)
	}
	return e, nil
}

// wave runs fn for every coding tree block, rows in parallel, each two blocks
// behind the one above it. begin starts a row and end finishes it.
func (e *encoder) wave(begin func(w *search, y int), fn func(w *search, x, y int)) {
	for i := range e.rows {
		e.rows[i].done.Store(0)
	}
	var next atomic.Int64
	run := func() {
		w := newSearch(e)
		defer w.release()
		for {
			y := int(next.Add(1)) - 1
			if y >= e.ctbH {
				return
			}
			begin(w, y)
			ready := 0
			for x := range e.ctbW {
				if y > 0 && ready < min(x+2, e.ctbW) {
					ready = e.rows[y-1].wait(min(x+2, e.ctbW))
				}
				if x == 0 {
					w.syn.ctx.init(e.seg.qp)
					w.syn.rice = [4]uint8{}
					if y > 0 && e.ctbW > 1 {
						w.syn.ctx, w.syn.rice = e.rows[y-1].ctx, e.rows[y-1].rice
					}
				}
				fn(w, x, y)
				if x == 1 {
					e.rows[y].ctx, e.rows[y].rice = w.syn.ctx, w.syn.rice
				}
				e.rows[y].advance(x + 1)
			}
		}
	}
	var wg sync.WaitGroup
	for range min(e.workers, e.ctbH) - 1 {
		wg.Go(run)
	}
	run()
	wg.Wait()
}

// search chooses the coding of every coding tree block.
func (e *encoder) search() {
	e.wave(func(w *search, y int) { w.syn.dry = true }, func(w *search, x, y int) {
		w.treeBlock(x, y)
	})
}

func (e *encoder) write() (config, data []byte, err error) {
	rows := make([][]byte, e.ctbH)
	e.wave(func(w *search, y int) {
		w.syn.dry = false
		w.syn.start()
		w.syn.out = w.syn.out[:0]
	}, func(w *search, x, y int) {
		tree := &e.trees[y*e.ctbW+x]
		w.syn.treeBlock(x, y, tree)
		unitPool.Put(tree.units)
		mem.Int16.Put(tree.levels)
		end := x == e.ctbW-1
		w.syn.terminate(end && y == e.ctbH-1)
		if end {
			if y < e.ctbH-1 {
				w.syn.terminate(true)
			}
			rows[y] = appendEscaped(mem.Bytes.Get(len(w.syn.out) + len(w.syn.out)/64 + 16)[:0], w.syn.out)
		}
	})
	e.release()
	sizes := make([]int, len(rows))
	total := 0
	for i, r := range rows {
		sizes[i] = len(r)
		total += len(r)
	}
	head := appendUnit(nil, nalIDR, e.seg.writeHeader(sizes))
	total += len(head)
	data = mem.Bytes.Get(total + 4)[:0]
	data = append(data, byte(total>>24), byte(total>>16), byte(total>>8), byte(total))
	data = append(data, head...)
	for _, r := range rows {
		data = append(data, r...)
		mem.Bytes.Put(r)
	}
	s := e.sps
	return s.writeConfig([3][]byte{
		appendUnit(nil, nalVPS, s.writeVPS()), appendUnit(nil, nalSPS, s.writeSPS()), appendUnit(nil, nalPPS, e.pps.writePPS()),
	}), data, nil
}

// adapt lowers the quantizer where the picture is smooth, as errors show
// there, and raises it where there is detail to hide them.
func (e *encoder) adapt(qp int) {
	size := 1 << e.ctb
	src := &e.src[0]
	unit := float32(int32(1) << (2 * (e.depthY - 8)))
	level := make([]float32, len(e.targets))
	par.Rows(e.ctbH, 1, e.workers, func(lo, hi int) {
		for i := lo * e.ctbW; i < hi*e.ctbW; i++ {
			x0, y0 := i%e.ctbW*size, i/e.ctbW*size
			sum, n := float32(0), 0
			for y := y0; y < min(y0+size, e.h); y += 8 {
				for x := x0; x < min(x0+size, e.w); x += 8 {
					s, q := int64(0), int64(0)
					for j := range 8 {
						for _, v := range src.Pix[(y+j)*src.Stride+x:][:8] {
							s += int64(v)
							q += int64(v) * int64(v)
						}
					}
					sum += float32(math.Log2(float64(float32(q-s*s/64)/unit + 256)))
					n++
				}
			}
			level[i] = sum / float32(n)
		}
	})
	mean := float32(0)
	for _, v := range level {
		mean += v
	}
	mean /= float32(len(level))
	for i, v := range level {
		d := min(max((v-mean)*adaptation, -6), 6)
		e.targets[i] = int8(min(max(int(math.Round(float64(float32(qp)+d))), 0), 51))
	}
}
