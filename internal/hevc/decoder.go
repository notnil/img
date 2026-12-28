// Package hevc decodes and encodes still pictures in HEVC (H.265) format.
//
// The decoder covers intra coded pictures of the main and range extension
// profiles. Pictures that need inter prediction are not supported.
package hevc

import (
	"sync"
	"sync/atomic"

	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
	"github.com/notnil/img/internal/yuv"
)

// maxPixels bounds the size of a picture.
const maxPixels = 1 << 28

const (
	edgeV    = 1 // a block edge on the left that gets filtered
	edgeH    = 2 // the same at the top
	noFilter = 4 // samples that the loop filters leave alone
)

// picture is the state that a picture under decoding shares.
type picture struct {
	*sps
	pps   *pps
	frame *yuv.Frame

	slices []*sliceHeader // by coding tree block in raster order
	mode   []uint8        // luma prediction mode of each 4x4 block
	flags  []uint8        // edges of each 4x4 block
	depth  []uint8        // coding quadtree depth of each 8x8 block
	qp     []int8         // of each 8x8 block
	w4, w8 int
	params []saoParams

	rows []progress // by coding tree block row, for wavefronts
}

// progress counts the finished blocks of a row.
type progress struct {
	done atomic.Int32
	mu   sync.Mutex
	cond *sync.Cond
	ctx  contexts // as they were after the second block
	rice [4]uint8
	_    [64]byte
}

func (p *progress) advance(n int) {
	p.mu.Lock()
	p.done.Store(int32(n))
	p.mu.Unlock()
	p.cond.Broadcast()
}

func (p *progress) wait(n int) int {
	if v := int(p.done.Load()); v >= n {
		return v
	}
	p.mu.Lock()
	for int(p.done.Load()) < n {
		p.cond.Wait()
	}
	p.mu.Unlock()
	return int(p.done.Load())
}

// Options configures Decode.
type Options struct {
	Workers int
}

// params collects parameter sets.
type params struct {
	seqs [16]*sps
	pics [64]*pps
}

func (s *params) add(nal []byte) error {
	if len(nal) < 3 {
		return nil
	}
	b, _ := unescape(nal[2:])
	switch nal[0] >> 1 & 63 {
	case 33:
		q, err := parseSPS(b)
		if err != nil {
			return err
		}
		r := &bitReader{b: b}
		r.bits(4)
		layers := r.bits(3)
		r.bit()
		r.profile(layers)
		s.seqs[r.upTo(15)] = q
	case 34:
		p, id, err := parsePPS(b, &s.seqs)
		if err != nil {
			return err
		}
		s.pics[id] = p
	}
	return nil
}

// config reads the parameter sets of an hvcC box and returns the number of
// bytes that hold the size of each NAL unit.
func (s *params) config(c []byte) (size int, err error) {
	if len(c) < 23 {
		return 0, ErrInvalid
	}
	for _, want := range [2]byte{33, 34} {
		b := c[23:]
		for range c[22] {
			if len(b) < 3 {
				return 0, ErrInvalid
			}
			typ, n := b[0]&63, int(b[1])<<8|int(b[2])
			b = b[3:]
			for range n {
				if len(b) < 2 {
					return 0, ErrInvalid
				}
				l := int(b[0])<<8 | int(b[1])
				if b = b[2:]; len(b) < l {
					return 0, ErrInvalid
				}
				if typ == want {
					if err := s.add(b[:l]); err != nil {
						return 0, err
					}
				}
				b = b[l:]
			}
		}
	}
	return int(c[21]&3) + 1, nil
}

// ReadConfig describes the pictures that belong to an hvcC box as a frame
// without planes.
func ReadConfig(config []byte) (*yuv.Frame, error) {
	var s params
	if _, err := s.config(config); err != nil {
		return nil, err
	}
	for _, q := range s.seqs {
		if q != nil {
			return q.shape(), nil
		}
	}
	return nil, ErrInvalid
}

// Decode decodes the first picture of data, a sequence of NAL units that each
// follow their size, with the parameters of an hvcC box.
func Decode(config, data []byte, o Options) (*yuv.Frame, error) {
	var sets params
	size, err := sets.config(config)
	if err != nil {
		return nil, err
	}
	var segs []*segment
	for len(data) > size {
		n := 0
		for _, c := range data[:size] {
			n = n<<8 | int(c)
		}
		if data = data[size:]; n > len(data) {
			return nil, ErrInvalid
		}
		nal := data[:n]
		data = data[n:]
		if len(nal) < 3 || nal[0]&1 != 0 || nal[1]>>3 != 0 {
			continue // another layer
		}
		typ := int(nal[0] >> 1 & 63)
		if typ > 21 {
			if err := sets.add(nal); err != nil {
				return nil, err
			}
			continue
		}
		if len(segs) > 0 && nal[2]&0x80 != 0 {
			break // the next picture
		}
		var prev *segment
		if len(segs) > 0 {
			prev = segs[len(segs)-1]
		}
		seg, err := parseSegment(nal[2:], typ, &sets.pics, prev)
		if err != nil {
			return nil, err
		}
		if prev == nil && seg.addr != 0 || prev != nil && (seg.addr <= prev.addr || seg.pps.sps != prev.pps.sps) {
			return nil, ErrInvalid
		}
		segs = append(segs, seg)
	}
	if len(segs) == 0 {
		return nil, ErrInvalid
	}
	return decodePicture(segs, o.Workers)
}

// span is a run of coding tree blocks that one substream codes.
type span struct {
	seg      *segment
	from, to int // in tile order
	data     []byte
}

func decodePicture(segs []*segment, workers int) (*yuv.Frame, error) {
	p := segs[0].pps
	s := p.sps
	if int64(s.w)*int64(s.h) > maxPixels {
		return nil, ErrUnsupported
	}
	total := 0
	for _, seg := range segs {
		total += len(seg.data)
	}
	n := s.ctbW * s.ctbH
	if total < n/64 {
		return nil, ErrInvalid // far too short for the size it claims
	}
	shape := s.shape()
	shape.BitDepth = s.depthY
	pic := &picture{
		sps: s, pps: p, frame: shape.New(s.w, s.h),
		slices: make([]*sliceHeader, n), w4: s.w >> 2, w8: s.w >> 3,
	}
	pic.maps()
	defer pic.release()
	if s.sao {
		pic.params = make([]saoParams, n)
	}
	if p.wavefront {
		pic.rows = make([]progress, s.ctbH*(len(p.colBd)-1))
		for i := range pic.rows {
			pic.rows[i].cond = sync.NewCond(&pic.rows[i].mu)
		}
	}
	tasks, err := pic.plan(segs)
	if err != nil {
		return nil, err
	}
	var failed atomic.Bool
	par.Each(len(tasks), workers, func(i int) {
		w := newWorker(pic)
		defer w.release()
		for _, sp := range tasks[i] {
			if failed.Load() || !w.span(sp) {
				failed.Store(true)
				break
			}
		}
		if pic.rows != nil {
			row, _ := pic.row(tasks[i][0].from)
			pic.rows[row].advance(1 << 30) // release the rows that wait
		}
	})
	if failed.Load() {
		return nil, ErrInvalid
	}
	pic.deblock(workers)
	pic.offset(workers)
	f := pic.frame
	if !f.Mono && s.depthC != s.depthY {
		f.BitDepth = max(s.depthY, s.depthC)
		for i := range f.Planes {
			d := s.depthY
			if i > 0 {
				d = s.depthC
			}
			if sh := f.BitDepth - d; sh > 0 {
				for j := range f.Planes[i].Pix {
					f.Planes[i].Pix[j] <<= sh
				}
			}
		}
	}
	if s.crop != [4]int{} {
		c := f.Crop(s.crop[0], s.crop[2], shape.W, shape.H)
		f = c
	}
	return f, nil
}

// maps makes room for what is kept of each block.
func (p *picture) maps() {
	p.mode, p.flags = mem.Bytes.Zeroed(p.w>>2*(p.h>>2)), mem.Bytes.Zeroed(p.w>>2*(p.h>>2))
	p.depth, p.qp = mem.Bytes.Zeroed(p.w>>3*(p.h>>3)), mem.Int8.Zeroed(p.w>>3*(p.h>>3))
}

func (p *picture) release() {
	mem.Bytes.Put(p.mode)
	mem.Bytes.Put(p.flags)
	mem.Bytes.Put(p.depth)
	mem.Int8.Put(p.qp)
	p.mode, p.flags, p.depth, p.qp = nil, nil, nil, nil
}

// row returns the progress row of a block in tile order, and its tile column.
func (p *picture) row(ts int) (row, col int) {
	rs := int(p.pps.toRast[ts])
	x := rs % p.ctbW
	for p.pps.colBd[col+1] <= x {
		col++
	}
	return rs/p.ctbW*(len(p.pps.colBd)-1) + col, col
}

// plan cuts the segments into substreams and groups those that must run one
// after the other.
func (p *picture) plan(segs []*segment) (tasks [][]span, err error) {
	total := p.ctbW * p.ctbH
	for i, seg := range segs {
		seg.end = total
		if i+1 < len(segs) {
			seg.end = segs[i+1].addr
		}
		from, at, entry := seg.addr, 0, 0
		for ts := seg.addr; ts < seg.end; ts++ {
			rs := int(p.pps.toRast[ts])
			p.slices[rs] = seg.sliceHeader
			if ts == from || !p.boundary(ts) {
				continue
			}
			if entry >= len(seg.entries) {
				return nil, ErrInvalid
			}
			next := seg.entries[entry]
			tasks = p.add(tasks, span{seg, from, ts, seg.data[at:next]})
			from, at = ts, next
			entry++
		}
		tasks = p.add(tasks, span{seg, from, seg.end, seg.data[at:]})
	}
	return tasks, nil
}

// boundary reports whether a new substream starts at ts.
func (p *picture) boundary(ts int) bool {
	rs, prev := p.pps.toRast[ts], p.pps.toRast[ts-1]
	if p.pps.tileOf[rs] != p.pps.tileOf[prev] {
		return p.pps.tiles
	}
	return p.pps.wavefront && int(rs)/p.ctbW != int(prev)/p.ctbW
}

func (p *picture) add(tasks [][]span, s span) [][]span {
	join := false
	if len(tasks) > 0 && !p.boundary(s.from) {
		join = p.pps.wavefront || s.seg.dependent
	}
	if join {
		tasks[len(tasks)-1] = append(tasks[len(tasks)-1], s)
		return tasks
	}
	return append(tasks, []span{s})
}
