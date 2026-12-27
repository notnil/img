package av1

import "math/bits"

// headerWriter writes bits most significant first.
type headerWriter struct {
	b []byte
	n int // bits used of the last byte, 0 when full
}

func (w *headerWriter) put(v, n int) {
	for n--; n >= 0; n-- {
		if w.n == 0 {
			w.b = append(w.b, 0)
		}
		w.b[len(w.b)-1] |= byte(v>>n&1) << (7 - w.n)
		w.n = (w.n + 1) & 7
	}
}

func (w *headerWriter) flag(v bool) { w.put(b2i(v), 1) }
func (w *headerWriter) align()      { w.n = 0 }

func appendUnit(b []byte, typ int, data []byte) []byte {
	b = append(b, byte(typ<<3|2))
	n := len(data)
	for ; n >= 128; n >>= 7 {
		b = append(b, byte(n)|0x80)
	}
	return append(append(b, byte(n)), data...)
}

// Level returns the smallest sequence level that admits a still picture of
// this size.
func (s *seqHeader) level() int {
	for _, l := range [...]struct{ idx, area, w, h int }{
		{0, 147456, 2048, 1152}, {1, 278784, 2816, 1584}, {4, 665856, 4352, 2448}, {5, 1065024, 5504, 3096},
		{8, 2359296, 6144, 3456}, {12, 8912896, 8192, 4352}, {16, 35651584, 16384, 8704},
	} {
		if s.maxW*s.maxH <= l.area && s.maxW <= l.w && s.maxH <= l.h {
			return l.idx
		}
	}
	return 31
}

func (s *seqHeader) marshal() []byte {
	w := &headerWriter{}
	w.put(s.profile, 3)
	w.put(3, 2) // a still picture with a reduced header
	w.put(s.level(), 5)
	wb, hb := max(bits.Len(uint(s.maxW-1)), 1), max(bits.Len(uint(s.maxH-1)), 1)
	w.put(wb-1, 4)
	w.put(hb-1, 4)
	w.put(s.maxW-1, wb)
	w.put(s.maxH-1, hb)
	w.flag(s.sb128)
	w.flag(s.filterIntra)
	w.flag(s.intraEdge)
	w.flag(s.superRes)
	w.flag(s.cdef)
	w.flag(s.restoration)
	w.flag(s.bitDepth > 8)
	if s.profile == 2 && s.bitDepth > 8 {
		w.flag(s.bitDepth == 12)
	}
	if s.profile != 1 {
		w.flag(s.mono)
	}
	w.put(1, 1) // colour description
	w.put(s.pri, 8)
	w.put(s.trc, 8)
	w.put(s.mtrx, 8)
	if s.mono {
		w.flag(s.fullRange)
	} else {
		if s.pri != 1 || s.trc != 13 || s.mtrx != 0 {
			w.flag(s.fullRange)
			if s.profile == 2 && s.bitDepth == 12 {
				w.put(s.subX, 1)
				if s.subX != 0 {
					w.put(s.subY, 1)
				}
			}
			if s.subX&s.subY != 0 {
				w.put(0, 2) // chroma position
			}
		}
		w.put(0, 1) // no separate deltas for U and V
	}
	w.put(0, 1) // film grain
	w.put(1, 1) // trailing bit
	return w.b
}

// marshal writes the header of a key frame in a reduced sequence.
func (h *frameHeader) marshal(w *headerWriter, s *seqHeader) {
	w.put(0, 1) // distributions adapt
	w.flag(h.screenContent)
	if h.screenContent {
		w.put(0, 1) // vectors may have fractions
	}
	w.put(0, 1) // render size
	if h.screenContent {
		w.flag(h.intrabc)
	}

	sbw, sbh := (h.w+63)>>6, (h.h+63)>>6
	w.put(1, 1) // uniform tiles
	minCols := tileLog2(64, sbw)
	for range h.log2Cols - minCols {
		w.put(1, 1)
	}
	if h.log2Cols < tileLog2(1, min(sbw, 64)) {
		w.put(0, 1)
	}
	minTiles := max(tileLog2(4096*2304>>12, sbw*sbh), minCols)
	for range h.log2Rows - max(minTiles-h.log2Cols, 0) {
		w.put(1, 1)
	}
	if h.log2Rows < tileLog2(1, min(sbh, 64)) {
		w.put(0, 1)
	}
	if h.log2Cols+h.log2Rows > 0 {
		w.put(0, h.log2Cols+h.log2Rows)
		w.put(h.tileSizeBytes-1, 2)
	}

	w.put(h.qidx, 8)
	w.put(0, 1) // no offset for luma DC
	if !s.mono {
		w.put(0, 2) // nor for chroma
	}
	w.put(0, 1) // no quantizer matrices
	w.put(0, 1) // no segments
	if h.qidx != 0 {
		w.put(0, 1) // no changes of quantizer
	}
	if !h.allLossles && !h.intrabc {
		w.put(h.lfLevel[0], 6)
		w.put(h.lfLevel[1], 6)
		if !s.mono && h.lfLevel[0]|h.lfLevel[1] != 0 {
			w.put(h.lfLevel[2], 6)
			w.put(h.lfLevel[3], 6)
		}
		w.put(h.sharpness, 3)
		w.put(0, 1) // no level offsets
		if s.cdef {
			w.put(h.cdefDamping-3, 2)
			w.put(h.cdefBits, 2)
			for i := range 1 << h.cdefBits {
				w.put(h.cdefY[i], 6)
				if !s.mono {
					w.put(h.cdefUV[i], 6)
				}
			}
		}
	}
	if !h.allLossles {
		w.flag(h.txSwitchable)
	}
	w.flag(h.reducedTx)
}

// Config returns the start of the configuration record of a frame that Encode
// has coded; the sequence header unit follows it.
func Config(f *Frame) []byte {
	profile := 0
	if !f.Mono && f.SubX == 0 {
		profile = 1
	}
	s := seqHeader{maxW: f.W, maxH: f.H}
	b := f.SubX<<3 | f.SubY<<2 | b2i(f.BitDepth > 8)<<6
	if f.Mono {
		b |= 1<<4 | 3<<2
	}
	return []byte{0x81, byte(profile<<5 | s.level()), byte(b), 0}
}
