//go:build goexperiment.simd && amd64 && !nosimd

package png

import (
	"encoding/binary"
	"simd/archsimd"
	"unsafe"
)

var hasAVX2 = archsimd.X86.AVX2()

var (
	rgbSpread = [32]int8{0, 1, 2, -1, 3, 4, 5, -1, 6, 7, 8, -1, 9, 10, 11, -1, 0, 1, 2, -1, 3, 4, 5, -1, 6, 7, 8, -1, 9, 10, 11, -1}
	packLo16  = [16]int8{0, 2, 4, 6, 8, 10, 12, 14, -1, -1, -1, -1, -1, -1, -1, -1}
)

func at16(p unsafe.Pointer, i int) *[16]uint8 { return (*[16]uint8)(unsafe.Add(p, i)) }
func at32(p unsafe.Pointer, i int) *[32]uint8 { return (*[32]uint8)(unsafe.Add(p, i)) }

func unfilter(ft byte, dst, src, prev []byte, bpp int) {
	n := len(src)
	if !hasAVX2 || n < 64 {
		unfilterScalar(ft, dst, src, prev, bpp)
		return
	}
	if ft == ftUp {
		d, s, p := unsafe.Pointer(&dst[:n][0]), unsafe.Pointer(&src[0]), unsafe.Pointer(&prev[:n][0])
		i := 0
		for ; i+32 <= n; i += 32 {
			archsimd.LoadUint8x32Array(at32(s, i)).Add(archsimd.LoadUint8x32Array(at32(p, i))).StoreArray(at32(d, i))
		}
		archsimd.ClearAVXUpperBits()
		for ; i < n; i++ {
			dst[i] = src[i] + prev[i]
		}
		return
	}
	if bpp != 4 || ft == ftNone || n&3 != 0 {
		unfilterScalar(ft, dst, src, prev, bpp)
		return
	}
	d, s, p := unsafe.Pointer(&dst[:n][0]), unsafe.Pointer(&src[0]), unsafe.Pointer(&prev[:n][0])
	switch ft {
	case ftSub:
		var zero, last archsimd.Uint8x16
		i := 0
		for ; i+16 <= n; i += 16 {
			x := archsimd.LoadUint8x16Array(at16(s, i))
			x = x.Add(x.ConcatShiftBytesRight(zero, 12))
			x = x.Add(x.ConcatShiftBytesRight(zero, 8)).Add(last)
			x.StoreArray(at16(d, i))
			last = x.AsUint32x4().PermuteScalars(3, 3, 3, 3).AsUint8x16()
		}
		for ; i < n; i++ {
			dst[i] = src[i] + dst[i-4]
		}
	case ftAverage:
		avgPixels(d, s, p, n/4, 4, 0xffffffff, 0)
	case ftPaeth:
		paethPixels(d, s, p, n/4, 4, 0xffffffff, 0)
	}
}

// avgPixels and paethPixels reconstruct n four byte pixels from source pixels
// step bytes apart. mask selects the meaningful bytes of a source pixel and
// alpha is merged into the stored result. The source must be readable for
// four bytes at every pixel.
func avgPixels(d, s, p unsafe.Pointer, n, step int, mask, alpha uint32) {
	one := archsimd.BroadcastUint8x16(1)
	var a archsimd.Uint8x16
	for i := range n {
		x := archsimd.BroadcastUint32x4(*(*uint32)(unsafe.Add(s, i*step)) & mask).AsUint8x16()
		b := archsimd.BroadcastUint32x4(*(*uint32)(unsafe.Add(p, i*4))).AsUint8x16()
		avg := a.Average(b).Sub(a.Xor(b).And(one))
		a = x.Add(avg)
		*(*uint32)(unsafe.Add(d, i*4)) = a.AsUint32x4().GetElem(0) | alpha
	}
}

func paethPixels(d, s, p unsafe.Pointer, n, step int, mask, alpha uint32) {
	low := archsimd.BroadcastInt16x8(255)
	pack := archsimd.LoadInt8x16Array(&packLo16)
	var a, c archsimd.Int16x8
	for i := range n {
		x := archsimd.BroadcastUint32x4(*(*uint32)(unsafe.Add(s, i*step)) & mask).AsUint8x16().ExtendLo8ToUint16().AsInt16x8()
		b := archsimd.BroadcastUint32x4(*(*uint32)(unsafe.Add(p, i*4))).AsUint8x16().ExtendLo8ToUint16().AsInt16x8()
		pa := b.Sub(c)
		pb := a.Sub(c)
		pc := pa.Add(pb).Abs()
		pa, pb = pa.Abs(), pb.Abs()
		m := pa.Min(pb).Min(pc)
		pred := a.IfElse(m.Equal(pa), b.IfElse(m.Equal(pb), c))
		a = pred.Add(x).And(low)
		c = b
		*(*uint32)(unsafe.Add(d, i*4)) = a.AsUint8x16().PermuteOrZero(pack).AsUint32x4().GetElem(0) | alpha
	}
}

func unfilterRGB(ft byte, dst, src, prev []byte) {
	n := len(src) / 3
	if !hasAVX2 || n < 24 {
		unfilterRGBScalar(ft, dst, src, prev)
		return
	}
	d, s, p := unsafe.Pointer(&dst[:4*n][0]), unsafe.Pointer(&src[0]), unsafe.Pointer(&prev[:4*n][0])
	const opaque = 0xff000000
	// 256-bit values stay out of the per-pixel branches: scalar moves with
	// dirty upper halves are very slow.
	switch ft {
	case ftNone, ftUp:
		alpha := archsimd.BroadcastUint32x8(opaque).AsUint8x32()
		spread := archsimd.LoadInt8x32Array(&rgbSpread)
		i := 0
		for ; i+10 <= n; i += 8 { // reads 28 source bytes
			x := archsimd.LoadUint8x16Array(at16(s, 3*i))
			y := archsimd.LoadUint8x16Array(at16(s, 3*i+12))
			var v archsimd.Uint8x32
			v = v.SetLo(x).SetHi(y).PermuteOrZeroGrouped(spread)
			if ft == ftUp {
				v = v.Add(archsimd.LoadUint8x32Array(at32(p, 4*i)))
			}
			v.Or(alpha).StoreArray(at32(d, 4*i))
		}
		archsimd.ClearAVXUpperBits()
		for ; i < n; i++ {
			v := uint32(src[3*i]) | uint32(src[3*i+1])<<8 | uint32(src[3*i+2])<<16
			if ft == ftUp {
				q := binary.LittleEndian.Uint32(prev[4*i:])
				v = (v&0x7f7f7f + q&0x7f7f7f) ^ (v^q)&0x808080
			}
			binary.LittleEndian.PutUint32(dst[4*i:], v|opaque)
		}
	case ftSub:
		var zero, last archsimd.Uint8x16
		sp := archsimd.LoadInt8x16Array((*[16]int8)(rgbSpread[:16]))
		al := archsimd.BroadcastUint32x4(opaque).AsUint8x16()
		i := 0
		for ; i+6 <= n; i += 4 {
			x := archsimd.LoadUint8x16Array(at16(s, 3*i)).PermuteOrZero(sp)
			x = x.Add(x.ConcatShiftBytesRight(zero, 12))
			x = x.Add(x.ConcatShiftBytesRight(zero, 8)).Add(last)
			x.Or(al).StoreArray(at16(d, 4*i))
			last = x.AsUint32x4().PermuteScalars(3, 3, 3, 3).AsUint8x16()
		}
		for ; i < n; i++ {
			dst[4*i] = src[3*i] + dst[4*i-4]
			dst[4*i+1] = src[3*i+1] + dst[4*i-3]
			dst[4*i+2] = src[3*i+2] + dst[4*i-2]
			dst[4*i+3] = 0xff
		}
	default:
		// The last pixel cannot be read as four bytes.
		if ft == ftAverage {
			avgPixels(d, s, p, n-1, 3, 0xffffff, opaque)
		} else {
			paethPixels(d, s, p, n-1, 3, 0xffffff, opaque)
		}
		i := n - 1
		for k := range 3 {
			a, b, c := dst[4*i-4+k], prev[4*i+k], prev[4*i-4+k]
			if ft == ftAverage {
				dst[4*i+k] = src[3*i+k] + byte((int(a)+int(b))/2)
			} else {
				dst[4*i+k] = src[3*i+k] + paeth(int(a), int(b), int(c))
			}
		}
		dst[4*i+3] = 0xff
	}
}

// filterRow applies filter ft and returns the sum of residual magnitudes.
func filterRow(ft byte, dst, cur, prev []byte, bpp int) int {
	n := len(cur)
	if !hasAVX2 || n < bpp+32 {
		return filterScalar(ft, dst, cur, prev, bpp, 0)
	}
	// Bytes without a left neighbour.
	sum := filterScalar(ft, dst[:bpp], cur[:bpp], prev[:bpp], bpp, 0)
	d, s, p := unsafe.Pointer(&dst[:n][0]), unsafe.Pointer(&cur[0]), unsafe.Pointer(&prev[:n][0])
	var acc archsimd.Uint64x4
	var zero archsimd.Uint8x32
	one := archsimd.BroadcastUint8x32(1)
	i := bpp
	for ; i+32 <= n; i += 32 {
		x := archsimd.LoadUint8x32Array(at32(s, i))
		var v archsimd.Uint8x32
		switch ft {
		case ftNone:
			v = x
		case ftSub:
			v = x.Sub(archsimd.LoadUint8x32Array(at32(s, i-bpp)))
		case ftUp:
			v = x.Sub(archsimd.LoadUint8x32Array(at32(p, i)))
		case ftAverage:
			a := archsimd.LoadUint8x32Array(at32(s, i-bpp))
			b := archsimd.LoadUint8x32Array(at32(p, i))
			v = x.Sub(a.Average(b).Sub(a.Xor(b).And(one)))
		default:
			a := archsimd.LoadUint8x32Array(at32(s, i-bpp))
			b := archsimd.LoadUint8x32Array(at32(p, i))
			c := archsimd.LoadUint8x32Array(at32(p, i-bpp))
			// |b-c| and |a-c| fit a byte. |a+b-2c| is their difference
			// when the signs differ and at least their maximum otherwise,
			// in which case c can only win a tie it must lose.
			bc, cb := b.SubSaturated(c), c.SubSaturated(b)
			ac, ca := a.SubSaturated(c), c.SubSaturated(a)
			pa, pb := bc.Or(cb), ac.Or(ca)
			diff := pa.SubSaturated(pb).Or(pb.SubSaturated(pa))
			// Same sign when b>c and a>c agree.
			same := bc.Equal(zero).ToInt8x32().Xor(ca.Equal(zero).ToInt8x32()).AsUint8x32()
			pc := diff.Or(same)
			m := pa.Min(pb).Min(pc)
			pred := a.IfElse(m.Equal(pa), b.IfElse(m.Equal(pb), c))
			v = x.Sub(pred)
		}
		v.StoreArray(at32(d, i))
		acc = acc.Add(v.AsInt8x32().Abs().AsUint8x32().SumOf8AbsDiff(zero))
	}
	var t [4]uint64
	acc.StoreArray(&t)
	archsimd.ClearAVXUpperBits()
	sum += int(t[0] + t[1] + t[2] + t[3])
	if i < n {
		sum += filterScalar(ft, dst, cur, prev, bpp, i)
	}
	return sum
}

var rgbSqueeze = [32]int8{0, 1, 2, 4, 5, 6, 8, 9, 10, 12, 13, 14, -1, -1, -1, -1, 0, 1, 2, 4, 5, 6, 8, 9, 10, 12, 13, 14, -1, -1, -1, -1}

// packRGB drops every fourth byte.
func packRGB(dst, src []byte) {
	n := len(src) / 4
	if !hasAVX2 || n < 24 {
		packRGBScalar(dst, src)
		return
	}
	dst = dst[:3*n]
	d, s := unsafe.Pointer(&dst[0]), unsafe.Pointer(&src[0])
	sq := archsimd.LoadInt8x32Array(&rgbSqueeze)
	i := 0
	for ; i+10 <= n; i += 8 { // writes 28 bytes
		v := archsimd.LoadUint8x32Array(at32(s, 4*i)).PermuteOrZeroGrouped(sq)
		v.GetLo().StoreArray(at16(d, 3*i))
		v.GetHi().StoreArray(at16(d, 3*i+12))
	}
	archsimd.ClearAVXUpperBits()
	packRGBScalar(dst[3*i:], src[4*i:])
}
