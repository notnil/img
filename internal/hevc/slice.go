package hevc

// sliceHeader holds what decoding needs of a slice segment header.
type sliceHeader struct {
	pps       *pps
	start     int // address of the slice in tile order
	qp        int
	qpOffset  [3]int
	chromaAdj bool
	sao       [2]bool
	noDeblock bool
	beta, tc  int
	across    bool // filter across the edges with earlier slices
}

// segment is a slice segment: a run of coding tree blocks with their data.
type segment struct {
	*sliceHeader
	addr, end int // in tile order
	dependent bool
	data      []byte
	entries   []int // offsets of the substreams after the first
}

// parseSegment reads a segment header from a NAL unit without its header.
func parseSegment(b []byte, nal int, sets *[64]*pps, prev *segment) (*segment, error) {
	b, removed := unescape(b)
	r := &bitReader{b: b}
	first := r.bit()
	if nal >= 16 && nal <= 23 {
		r.bit()
	}
	p := sets[r.upTo(63)]
	if p == nil || r.over {
		return nil, ErrInvalid
	}
	s := p.sps
	seg := &segment{}
	if !first {
		if p.dependentSlices {
			seg.dependent = r.bit()
		}
		rs := r.bits(ceilLog2(s.ctbW * s.ctbH))
		if rs >= s.ctbW*s.ctbH || rs == 0 {
			return nil, ErrInvalid
		}
		seg.addr = int(p.toTile[rs])
	}
	if seg.dependent {
		if prev == nil || prev.pps != p {
			return nil, ErrInvalid
		}
		seg.sliceHeader = prev.sliceHeader
	} else {
		h := &sliceHeader{pps: p, start: seg.addr}
		seg.sliceHeader = h
		r.skip(p.extraBits)
		if t := r.upTo(2); t != 2 && !r.over {
			return nil, ErrUnsupported
		}
		if p.outputFlag {
			r.bit()
		}
		if s.separate {
			r.bits(2)
		}
		if nal != 19 && nal != 20 {
			r.skip(s.pocBits)
			if !r.bit() {
				r.refSet(len(s.refSets), len(s.refSets), s.refSets)
			} else if len(s.refSets) > 1 {
				r.bits(ceilLog2(len(s.refSets)))
			}
			if s.longTerm {
				r.longTerm(s)
			}
			if s.temporal {
				r.bit()
			}
		}
		if s.sao {
			h.sao[0] = r.bit()
			if s.arrayType() != 0 {
				h.sao[1] = r.bit()
			}
		}
		h.qp = p.initQP + r.se()
		if h.qp < -6*(s.depthY-8) || h.qp > 51 {
			return nil, ErrInvalid
		}
		h.qpOffset = p.qpOffset
		if p.sliceQPOffsets {
			h.qpOffset[1] += r.within(-12, 12)
			h.qpOffset[2] += r.within(-12, 12)
		}
		if p.chromaOffsets {
			h.chromaAdj = r.bit()
		}
		h.noDeblock, h.beta, h.tc = p.noDeblock, p.beta, p.tc
		if p.deblockOverride && r.bit() {
			if h.noDeblock = r.bit(); !h.noDeblock {
				h.beta, h.tc = 2*r.within(-6, 6), 2*r.within(-6, 6)
			}
		}
		h.across = p.acrossSlices
		if h.across && (h.sao[0] || h.sao[1] || !h.noDeblock) {
			h.across = r.bit()
		}
	}
	if p.tiles || p.wavefront {
		if n := r.upTo(s.ctbW * s.ctbH); n > 0 {
			size := r.upTo(31) + 1
			if n*size > 8*len(b) {
				return nil, ErrInvalid
			}
			at := 0
			for range n {
				at += r.bits(size) + 1
				seg.entries = append(seg.entries, at)
			}
		}
	}
	if p.headerExtension {
		r.skip(8 * r.upTo(256))
	}
	r.bit()
	at := (r.pos + 7) >> 3
	if r.over || at >= len(b) {
		return nil, ErrInvalid
	}
	seg.data = b[at:]
	if len(seg.entries) > 0 && len(removed) > 0 {
		// The offsets count the bytes that unescape removed. The first
		// removed ones may belong to the header.
		k := 0
		for k < len(removed) && removed[k] < at+k {
			k++
		}
		start := at + k
		n := 0
		for i, e := range seg.entries {
			for k+n < len(removed) && removed[k+n] < start+e {
				n++
			}
			seg.entries[i] = e - n
		}
	}
	last := 0
	for _, e := range seg.entries {
		if e <= last || e >= len(seg.data) {
			return nil, ErrInvalid
		}
		last = e
	}
	return seg, nil
}

// longTerm skips the long term reference pictures of a slice.
func (r *bitReader) longTerm(s *sps) {
	fromSPS := 0
	if s.longCount > 0 {
		fromSPS = r.upTo(s.longCount)
	}
	n := fromSPS + r.upTo(32)
	for i := range n {
		if i < fromSPS {
			if s.longCount > 1 {
				r.bits(ceilLog2(s.longCount))
			}
		} else {
			r.skip(s.pocBits + 1)
		}
		if r.bit() {
			r.ue()
		}
	}
}
