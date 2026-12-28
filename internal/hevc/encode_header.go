package hevc

import "math/bits"

// bitWriter writes headers.
type bitWriter struct {
	b []byte
	n int // free bits in the last byte
}

func (w *bitWriter) put(v uint32, n int) {
	for n--; n >= 0; n-- {
		if w.n == 0 {
			w.b = append(w.b, 0)
			w.n = 8
		}
		w.n--
		w.b[len(w.b)-1] |= byte(v>>uint(n)&1) << uint(w.n)
	}
}

func (w *bitWriter) flags(v ...bool) {
	for _, f := range v {
		w.put(b2u(f), 1)
	}
}

func (w *bitWriter) ue(v ...int) {
	for _, x := range v {
		n := bits.Len(uint(x + 1))
		w.put(0, n-1)
		w.put(uint32(x+1), n)
	}
}

func (w *bitWriter) se(v int) {
	if v > 0 {
		w.ue(2*v - 1)
	} else {
		w.ue(-2 * v)
	}
}

// trail writes the bit that ends a unit and fills up the byte.
func (w *bitWriter) trail() []byte {
	w.put(1, 1)
	w.n = 0
	return w.b
}

const (
	nalVPS = 32
	nalSPS = 33
	nalPPS = 34
	nalIDR = 20
)

// appendUnit appends a NAL unit, with emulation prevention, without its size.
func appendUnit(out []byte, typ int, parts ...[]byte) []byte {
	out = append(out, byte(typ)<<1, 1)
	for _, p := range parts {
		out = appendEscaped(out, p)
	}
	return out
}

// appendEscaped inserts a 3 before any byte up to 3 that follows two zeros in
// b.
func appendEscaped(out, b []byte) []byte {
	zeros, from := 0, 0
	for i, c := range b {
		if zeros == 2 && c <= 3 {
			out = append(out, b[from:i]...)
			out = append(out, 3)
			from, zeros = i, 0
		}
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return append(out, b[from:]...)
}

// levels lists the largest picture of each level.
var levels = [...]struct{ idc, samples int }{
	{30, 36864}, {60, 122880}, {63, 245760}, {90, 552960}, {93, 983040}, {120, 2228224}, {150, 8912896}, {180, 35651584},
}

func (s *sps) level() int {
	for _, l := range levels {
		if s.w*s.h <= l.samples && max(s.w, s.h)*max(s.w, s.h) <= 8*l.samples {
			return l.idc
		}
	}
	return 255 // beyond all levels
}

// profile returns the twelve bytes that say what a decoder has to support.
func (s *sps) profileBytes() []byte {
	w := &bitWriter{}
	idc, compatible := 4, uint32(1)<<(31-4)
	if s.chroma == 1 && !s.ranged() {
		switch max(s.depthY, s.depthC) {
		case 8:
			idc, compatible = 3, 7<<(31-3) // the main profiles can do it too
		case 10:
			idc, compatible = 2, 1<<(31-2)
		}
	}
	w.put(uint32(idc), 8)
	w.put(compatible, 32)
	w.flags(true, false, true, true)
	if idc == 4 {
		deep := s.depthY > 8
		w.flags(true, !deep || s.depthY <= 10, !deep, s.chroma != 3, s.chroma < 2, s.chroma == 0, true, true, true)
	} else {
		w.put(0, 9)
	}
	w.put(0, 32)
	w.put(0, 3)
	w.put(uint32(s.level()), 8)
	return w.b
}

// ranged reports whether a tool of the range extensions is on.
func (s *sps) ranged() bool {
	return s.skipRotation || s.skipContext || s.implicitRdpcm || s.riceAdaptation
}

func (w *bitWriter) bytes(b []byte) {
	for _, c := range b {
		w.put(uint32(c), 8)
	}
}

func (s *sps) writeVPS() []byte {
	w := &bitWriter{}
	w.put(0, 4)
	w.put(3, 2)
	w.put(0, 9)
	w.put(1, 1)
	w.put(0xffff, 16)
	w.bytes(s.profileBytes())
	w.put(1, 1)
	w.ue(0, 0, 0)
	w.put(0, 6)
	w.ue(0)
	w.put(0, 2)
	return w.trail()
}

func (s *sps) writeSPS() []byte {
	w := &bitWriter{}
	w.put(1, 8)
	w.bytes(s.profileBytes())
	w.ue(0, s.chroma)
	if s.chroma == 3 {
		w.put(0, 1)
	}
	w.ue(s.w, s.h)
	crop := s.crop != [4]int{}
	w.flags(crop)
	if crop {
		w.ue(s.crop[0]>>s.subX, s.crop[1]>>s.subX, s.crop[2]>>s.subY, s.crop[3]>>s.subY)
	}
	w.ue(s.depthY-8, s.depthC-8, 0)
	w.put(1, 1)
	w.ue(0, 0, 0)
	w.ue(s.minCb-3, s.ctb-s.minCb, s.minTb-2, s.maxTb-s.minTb, 0, s.maxDepthIntra)
	w.flags(false, false, s.sao, false)
	w.ue(0)
	w.flags(false, false, s.strongSmoothing)
	w.put(1, 1) // usability information
	w.put(0, 2)
	w.put(1, 1)
	w.put(5, 3)
	w.flags(s.fullRange, true)
	w.put(uint32(s.primaries), 8)
	w.put(uint32(s.transfer), 8)
	w.put(uint32(s.matrix), 8)
	w.put(0, 7)
	w.flags(s.ranged())
	if s.ranged() {
		w.put(1<<7, 8)
		w.flags(s.skipRotation, s.skipContext, s.implicitRdpcm, false, false, false, false, s.riceAdaptation, false)
	}
	return w.trail()
}

func (p *pps) writePPS() []byte {
	w := &bitWriter{}
	w.ue(0, 0)
	w.put(0, 5)
	w.flags(p.signHiding, false)
	w.ue(0, 0)
	w.se(p.initQP - 26)
	w.flags(false, p.transformSkip, p.cuDelta)
	if p.cuDelta {
		w.ue(p.deltaDepth)
	}
	w.se(p.qpOffset[1])
	w.se(p.qpOffset[2])
	w.flags(false, false, false, p.bypass, false, p.wavefront, false)
	control := p.noDeblock || p.beta|p.tc != 0
	w.flags(control)
	if control {
		w.flags(false, p.noDeblock)
		if !p.noDeblock {
			w.se(p.beta / 2)
			w.se(p.tc / 2)
		}
	}
	w.put(0, 2)
	w.ue(0)
	w.flags(false, p.crossComponent)
	if p.crossComponent {
		w.put(1<<7, 8)
		if p.transformSkip {
			w.ue(p.maxSkip - 2)
		}
		w.flags(true, false)
		w.ue(p.saoShift[0], p.saoShift[1])
	}
	return w.trail()
}

// writeHeader returns the header of the only slice. sizes are those of the
// substreams.
func (h *sliceHeader) writeHeader(sizes []int) []byte {
	w := &bitWriter{}
	w.put(2, 2)
	w.ue(0, 2)
	s := h.pps.sps
	if s.sao {
		w.flags(h.sao[0])
		if s.arrayType() != 0 {
			w.flags(h.sao[1])
		}
	}
	w.se(h.qp - h.pps.initQP)
	if h.pps.wavefront {
		n, most := len(sizes)-1, 1
		w.ue(n)
		for _, v := range sizes[:n] {
			most = max(most, v)
		}
		if n > 0 {
			l := max(bits.Len(uint(most-1)), 1)
			w.ue(l - 1)
			for _, v := range sizes[:n] {
				w.put(uint32(v-1), l)
			}
		}
	}
	return w.trail()
}

// writeConfig returns the hvcC box content for three parameter sets.
func (s *sps) writeConfig(sets [3][]byte) []byte {
	b := append([]byte{1}, s.profileBytes()...)
	b = append(b, 0xf0, 0, 0xfc, 0xfc|byte(s.chroma), 0xf8|byte(s.depthY-8), 0xf8|byte(s.depthC-8), 0, 0, 0x0f, 3)
	for i, u := range sets {
		b = append(b, 0x80|byte(nalVPS+i), 0, 1, byte(len(u)>>8), byte(len(u)))
		b = append(b, u...)
	}
	return b
}
