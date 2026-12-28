package hevc

import (
	"encoding/binary"
	"math/bits"
)

// Context indices. Only the contexts of intra slices exist here.
const (
	ctxSaoMerge     = 0
	ctxSaoType      = 1
	ctxSplit        = 2
	ctxBypass       = 5
	ctxPart         = 6
	ctxPrevIntra    = 7
	ctxChroma       = 8
	ctxQPDelta      = 9
	ctxSplitTx      = 11
	ctxCbfLuma      = 14
	ctxCbfChroma    = 16
	ctxSkipTx       = 21
	ctxChromaAdj    = 23
	ctxChromaAdjIdx = 24
	ctxResScale     = 25
	ctxResSign      = 33
	ctxLastX        = 35
	ctxLastY        = 53
	ctxGroup        = 71
	ctxSig          = 75
	ctxGreater1     = 119
	ctxGreater2     = 143
	numContexts     = 149
)

// contexts are probability states: the state index shifted up by one, with
// the more probable symbol in the low bit.
type contexts [numContexts]uint8

func (c *contexts) init(qp int) {
	qp = min(max(qp, 0), 51)
	for i, v := range initValues {
		slope, offset := int(v>>4)*5-45, int(v&15)<<3-16
		s := min(max(slope*qp>>4+offset, 1), 126)
		if s >= 64 {
			c[i] = uint8((s-64)<<1 | 1)
		} else {
			c[i] = uint8((63 - s) << 1)
		}
	}
}

// decoder is the arithmetic decoder. val holds the offset with more bits
// below it that have been read ahead.
type arith struct {
	val  uint64
	rng  uint32
	more int // number of bits read ahead
	pos  int
	data []byte
	ctx  contexts
}

func (d *arith) start(data []byte, pos int) {
	d.data, d.pos = data, pos
	d.val, d.rng, d.more = 0, 510, -9
	d.fill()
	// No valid stream starts at the end of the range or beyond.
	d.val = min(d.val, uint64(d.rng)<<uint(d.more)-1)
}

// fill reads four bytes, or zeros past the end.
func (d *arith) fill() {
	var v uint32
	if d.pos+4 <= len(d.data) {
		v = binary.BigEndian.Uint32(d.data[d.pos:])
	} else {
		var w [4]byte
		if d.pos < len(d.data) {
			copy(w[:], d.data[d.pos:])
		}
		v = binary.BigEndian.Uint32(w[:])
	}
	d.pos += 4
	d.val = d.val<<32 | uint64(v)
	d.more += 32
}

// bytePos is the position of the first whole byte after the bits consumed.
func (d *arith) bytePos() int { return (8*d.pos - d.more + 7) >> 3 }

// overrun reports whether decoding went well past the end of the data.
func (d *arith) overrun() bool { return d.bytePos() > len(d.data)+8 }

func (d *arith) bin(ctx int) uint32 {
	c := &d.ctx[ctx]
	s := *c
	lps := uint32(rangeLPS[s>>1][d.rng>>6&3])
	rng := d.rng - lps
	scaled := uint64(rng) << (uint(d.more) & 63)
	if d.val < scaled {
		*c = nextState[s&127][0]
		if rng < 256 {
			rng <<= 1
			if d.more--; d.more < 0 {
				d.rng = rng
				d.fill()
				return uint32(s & 1)
			}
		}
		d.rng = rng
		return uint32(s & 1)
	}
	d.val -= scaled
	*c = nextState[s&127][1]
	n := bits.LeadingZeros32(lps) - 23
	d.rng = lps << (uint(n) & 31)
	if d.more -= n; d.more < 0 {
		d.fill()
	}
	return uint32(s&1) ^ 1
}

func (d *arith) bypass() uint32 {
	if d.more--; d.more < 0 {
		d.fill()
	}
	scaled := uint64(d.rng) << (uint(d.more) & 63)
	if d.val >= scaled {
		d.val -= scaled
		return 1
	}
	return 0
}

// peek returns the next n bypass bins, at most 16, without consuming them.
func (d *arith) peek(n int) uint32 {
	if d.more < n {
		d.fill()
	}
	return uint32(d.val / (uint64(d.rng) << (uint(d.more-n) & 63)))
}

// skip consumes n bins whose value is v.
func (d *arith) skip(n int, v uint32) {
	d.more -= n
	d.val -= uint64(v) * (uint64(d.rng) << (uint(d.more) & 63))
}

func (d *arith) bypassBits(n int) uint32 {
	var v uint32
	for n > 16 {
		h := d.peek(16)
		d.skip(16, h)
		v = v<<16 | h
		n -= 16
	}
	l := d.peek(n)
	d.skip(n, l)
	return v<<(uint(n)&31) | l
}

// significant decodes the bins for positions from down to 1 of a group. tab gives
// the context of each, on top of base. It adds the positions of the set ones
// to at, which holds n already, and returns their new number.
//
// The outcome of these bins is hard to foresee, so this avoids branches.
func (d *arith) significant(base int, tab *[16]uint8, from int, at *[16]uint8, n int) int {
	val, rng, more := d.val, d.rng, d.more
	ctx := (*[16]uint8)(d.ctx[base:])
	for k := from; k > 0; k-- {
		c := &ctx[tab[k&15]&15]
		s := uint32(*c)
		lps := uint32(rangeLPS[s>>1&63][rng>>6&3])
		rng -= lps
		scaled := uint64(rng) << (uint(more) & 63)
		less := uint64(int64(val-scaled) >> 63) // all ones for the likely symbol
		val -= scaled &^ less
		rng = lps ^ (lps^rng)&uint32(less)
		miss := uint32(1 + less) // one for the unlikely symbol
		*c = nextState[s&127][miss&1]
		shift := bits.LeadingZeros32(rng) - 23
		rng <<= uint(shift) & 31
		at[n&15] = uint8(k)
		n += int((s ^ miss) & 1)
		if more -= shift; more < 0 {
			d.val, d.more = val, more
			d.fill()
			val, more = d.val, d.more
		}
	}
	d.val, d.rng, d.more = val, rng, more
	return n
}

// terminate decodes a bin that ends a run of coded data when set.
func (d *arith) terminate() bool {
	d.rng -= 2
	scaled := uint64(d.rng) << (uint(d.more) & 63)
	if d.val >= scaled {
		return true
	}
	if d.rng < 256 {
		d.rng <<= 1
		if d.more--; d.more < 0 {
			d.fill()
		}
	}
	return false
}
