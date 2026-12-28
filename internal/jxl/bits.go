// Package jxl reads and writes the JPEG XL codestream of ISO/IEC 18181-1.
package jxl

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"runtime"
)

// ErrUnsupported reports a valid stream that needs a missing feature.
var ErrUnsupported = errors.New("unsupported feature")

type streamError struct{ msg string }

func (e streamError) Error() string { return e.msg }

// fail abandons the decoding of a malformed stream. catch turns it into an
// error on the same goroutine.
func fail(format string, args ...any) { panic(streamError{fmt.Sprintf(format, args...)}) }

func unsupported(what string) { panic(fmt.Errorf("%w: %s", ErrUnsupported, what)) }

func catch(err *error) {
	switch e := recover().(type) {
	case nil:
	case runtime.Error:
		panic(e)
	case error:
		*err = e
	default:
		panic(e)
	}
}

// bitReader reads bits from the low end of each byte. Reading past the end
// gives zeros, which check reports.
type bitReader struct {
	data []byte
	pos  int
	buf  uint64
	n    uint
	// Goroutines read sections side by side, so readers must not share a cache
	// line.
	_ [128]byte
}

// refill makes at least 56 bits available.
func (r *bitReader) refill() {
	if r.pos+8 <= len(r.data) {
		r.buf |= binary.LittleEndian.Uint64(r.data[r.pos:]) << (r.n & 63)
		r.pos += int(63-r.n) >> 3
		r.n |= 56
		return
	}
	r.refillSlow()
}

func (r *bitReader) refillSlow() {
	for r.n < 56 {
		if r.pos < len(r.data) {
			r.buf |= uint64(r.data[r.pos]) << r.n
		}
		r.pos++
		r.n += 8
	}
}

// take removes n bits that a refill made available.
func (r *bitReader) take(n uint) uint32 {
	v := uint32(r.buf & (1<<(n&63) - 1))
	r.buf >>= n & 63
	r.n -= n
	return v
}

// bits reads up to 32 bits.
func (r *bitReader) bits(n uint) uint32 {
	if r.n < n {
		r.refill()
	}
	return r.take(n)
}

func (r *bitReader) flag() bool { return r.bits(1) != 0 }

// used is the number of bits consumed.
func (r *bitReader) used() int { return r.pos*8 - int(r.n) }

func (r *bitReader) left() int { return len(r.data)*8 - r.used() }

func (r *bitReader) check() {
	if r.left() < 0 {
		fail("truncated data")
	}
}

func (r *bitReader) skip(n int) {
	if n > r.left() {
		fail("truncated data")
	}
	at := r.used() + n
	r.pos, r.buf, r.n = at>>3, 0, 0
	r.bits(uint(at & 7))
}

// align moves to a byte boundary over bits that must be zero.
func (r *bitReader) align() {
	if n := uint(-r.used() & 7); n > 0 && r.bits(n) != 0 {
		fail("padding is not zero")
	}
	r.check()
}

// section cuts the next n bytes into their own reader.
func (r *bitReader) section(n int) *bitReader {
	at := r.used() >> 3
	if n < 0 || n > len(r.data)-at {
		fail("truncated section")
	}
	r.pos, r.buf, r.n = at+n, 0, 0
	return &bitReader{data: r.data[at : at+n : at+n]}
}

// A choice is one of the four ways that a header field can be coded.
type choice struct {
	bits   uint
	offset uint32
}

func (r *bitReader) u32(a, b, c, d choice) uint32 {
	k := [4]choice{a, b, c, d}[r.bits(2)]
	return r.bits(k.bits) + k.offset
}

func val(v uint32) choice             { return choice{0, v} }
func wide(bits uint) choice           { return choice{bits, 0} }
func from(bits uint, o uint32) choice { return choice{bits, o} }

func (r *bitReader) u64() uint64 {
	switch r.bits(2) {
	case 0:
		return 0
	case 1:
		return 1 + uint64(r.bits(4))
	case 2:
		return 17 + uint64(r.bits(8))
	}
	v := uint64(r.bits(12))
	for shift := 12; r.flag(); shift += 8 {
		if shift == 60 {
			return v | uint64(r.bits(4))<<60
		}
		v |= uint64(r.bits(8)) << shift
	}
	return v
}

func (r *bitReader) enum() uint32 { return r.u32(val(0), val(1), from(4, 2), from(6, 18)) }

func (r *bitReader) half() float32 {
	b := r.bits(16)
	sign, exp, frac := b>>15, b>>10&31, b&0x3ff
	switch exp {
	case 31:
		fail("number is not finite")
	case 0:
		v := float32(frac) / (1 << 24)
		if sign != 0 {
			v = -v
		}
		return v
	}
	return math.Float32frombits(sign<<31 | (exp+112)<<23 | frac<<13)
}

func (r *bitReader) halves(p []float32) {
	for i := range p {
		p[i] = r.half()
	}
}

func signed(v uint32) int32 { return int32(v>>1) ^ -int32(v&1) }

// log2ceil is the number of bits that tell v values apart.
func log2ceil(v int) uint {
	if v <= 1 {
		return 0
	}
	return uint(bits.Len(uint(v - 1)))
}

func ceilDiv(a, b int) int { return (a + b - 1) / b }

func shiftUp(a int, s uint) int { return (a + 1<<s - 1) >> s }

func clampInt(v, lo, hi int) int { return min(max(v, lo), hi) }
