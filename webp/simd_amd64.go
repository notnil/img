//go:build goexperiment.simd && amd64 && !nosimd

package webp

import (
	"simd/archsimd"
	"unsafe"
)

var hasAVX2 = archsimd.X86.AVX2()

func load8(p []uint32) archsimd.Uint32x8 {
	return archsimd.LoadUint32x8Array((*[8]uint32)(p))
}

func store8(p []uint32, v archsimd.Uint8x32) {
	v.StoreArray((*[32]uint8)(unsafe.Pointer((*[8]uint32)(p))))
}

func addGreen(p []uint32) {
	i := 0
	if hasAVX2 {
		low := archsimd.BroadcastUint32x8(0xFF)
		for ; i+8 <= len(p); i += 8 {
			v := load8(p[i:])
			g := v.ShiftAllRight(8).And(low)
			g = g.Or(g.ShiftAllLeft(16))
			store8(p[i:], v.AsUint8x32().Add(g.AsUint8x32()))
		}
		archsimd.ClearAVXUpperBits()
	}
	addGreenScalar(p[i:])
}

func addColor(p []uint32, code uint32) {
	i := 0
	if hasAVX2 {
		// The channels sit in the high byte of 16-bit lanes and multipliers
		// are scaled by 8, so that the high half of the product is the delta.
		scale := func(m uint32) uint32 { return uint32(uint16(int16(int8(m)) << 3)) }
		m1 := archsimd.BroadcastUint32x8(scale(code)<<16 | scale(code>>8)).AsInt16x16()
		m2 := archsimd.BroadcastUint32x8(scale(code>>16) << 16).AsInt16x16()
		high := archsimd.BroadcastUint32x8(0xFF00FF00)
		for ; i+8 <= len(p); i += 8 {
			v := load8(p[i:])
			ag := v.And(high)
			g := ag.ShiftAllLeft(16)
			g = g.Or(g.ShiftAllRight(16))
			e := v.AsUint8x32().Add(g.AsInt16x16().MulHigh(m1).AsUint8x32())
			rb := e.AsUint16x16().ShiftAllLeft(8)
			d := rb.AsInt16x16().MulHigh(m2).AsUint32x8().ShiftAllRight(8)
			rb = rb.AsUint8x32().Add(d.AsUint8x32()).AsUint16x16().ShiftAllRight(8)
			store8(p[i:], ag.Or(rb.AsUint32x8()).AsUint8x32())
		}
		archsimd.ClearAVXUpperBits()
	}
	addColorScalar(p[i:], code)
}

func unpredict(mode int, p []uint32, w, n int) {
	i := 0
	if hasAVX2 && n >= 8 {
		cur, up := p[w+1:], p
		one := archsimd.BroadcastUint8x32(1)
		// The hardware average rounds up.
		avg := func(a, b archsimd.Uint8x32) archsimd.Uint8x32 {
			return a.Average(b).Sub(a.Xor(b).And(one))
		}
		switch mode {
		case 2, 3, 4:
			up := up
			switch mode {
			case 2:
				up = p[1:]
			case 3:
				up = p[2:]
			}
			for ; i+8 <= n; i += 8 {
				store8(cur[i:], load8(cur[i:]).AsUint8x32().Add(load8(up[i:]).AsUint8x32()))
			}
		case 8, 9:
			a, b := up[mode-8:], up[mode-7:]
			for ; i+8 <= n; i += 8 {
				store8(cur[i:], load8(cur[i:]).AsUint8x32().Add(avg(load8(a[i:]).AsUint8x32(), load8(b[i:]).AsUint8x32())))
			}
		}
		archsimd.ClearAVXUpperBits()
	}
	if i < n {
		unpredictScalar(mode, p[i:], w, n-i)
	}
}
