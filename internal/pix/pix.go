// Package pix has pixel format conversions shared by the codecs.
package pix

import (
	"encoding/binary"
	"image"
	"image/color"
	"image/draw"
	"sync/atomic"
	"unsafe"

	"github.com/notnil/img/internal/par"
)

// Opaque reports whether every alpha byte of n RGBA pixels is 0xff.
func Opaque(p []byte, n int) bool { return opaque(p[:4*n]) }

func opaqueScalar(p []byte) bool {
	const m = 0xff000000ff000000
	for len(p) >= 32 {
		q := p[:32]
		if binary.LittleEndian.Uint64(q)&binary.LittleEndian.Uint64(q[8:])&binary.LittleEndian.Uint64(q[16:])&binary.LittleEndian.Uint64(q[24:])&m != m {
			return false
		}
		p = p[32:]
	}
	for i := 3; i < len(p); i += 4 {
		if p[i] != 0xff {
			return false
		}
	}
	return true
}

// OpaqueRows reports whether an image of 4-byte pixels has no transparency.
func OpaqueRows(pix []byte, stride, w, h int) bool {
	var clear atomic.Bool
	par.Rows(h, max(1, 1<<20/w), 0, func(lo, hi int) {
		for y := lo; y < hi && !clear.Load(); y++ {
			if !Opaque(pix[y*stride:], w) {
				clear.Store(true)
			}
		}
	})
	return !clear.Load()
}

// NRGBA returns m as 8-bit non-premultiplied pixels with its origin at the
// start of the slice, and whether it is fully opaque. The pixels alias m when
// its layout allows, so they must not be modified.
func NRGBA(m image.Image) (p []byte, stride int, opaque bool) {
	b := m.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, 0, true
	}
	switch m := m.(type) {
	case *image.NRGBA:
		p = m.Pix[m.PixOffset(b.Min.X, b.Min.Y):]
		return p, m.Stride, OpaqueRows(p, m.Stride, w, h)
	case *image.RGBA:
		p = m.Pix[m.PixOffset(b.Min.X, b.Min.Y):]
		if OpaqueRows(p, m.Stride, w, h) {
			return p, m.Stride, true
		}
	}
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	par.Rows(h, max(1, 1<<16/w), 0, func(lo, hi int) {
		switch m := m.(type) {
		case *image.YCbCr:
			for y := lo; y < hi; y++ {
				d := out.Pix[y*out.Stride:][:4*w]
				for x := range w {
					yi, ci := m.YOffset(b.Min.X+x, b.Min.Y+y), m.COffset(b.Min.X+x, b.Min.Y+y)
					d[4*x], d[4*x+1], d[4*x+2] = color.YCbCrToRGB(m.Y[yi], m.Cb[ci], m.Cr[ci])
					d[4*x+3] = 0xff
				}
			}
		case *image.Gray:
			for y := lo; y < hi; y++ {
				d, s := out.Pix[y*out.Stride:][:4*w], m.Pix[m.PixOffset(b.Min.X, b.Min.Y+y):][:w]
				for x, v := range s {
					binary.LittleEndian.PutUint32(d[4*x:], uint32(v)*0x010101|0xff000000)
				}
			}
		default:
			r := image.Rect(0, lo, w, hi)
			draw.Draw(out, r, m, image.Pt(b.Min.X, b.Min.Y+lo), draw.Src)
		}
	})
	return out.Pix, out.Stride, OpaqueRows(out.Pix, out.Stride, w, h)
}

func expandScalar(dst, src []byte, swap bool) {
	n := len(src) / 3
	for i := range n {
		s, d := src[3*i:3*i+3], dst[4*i:4*i+4]
		a, b := s[0], s[2]
		if swap {
			a, b = b, a
		}
		d[0], d[1], d[2], d[3] = a, s[1], b, 0xff
	}
}

func squeezeScalar(dst, src []byte, swap bool) {
	n := len(dst) / 3
	for i := range n {
		s, d := src[4*i:4*i+4], dst[3*i:3*i+3]
		a, b := s[0], s[2]
		if swap {
			a, b = b, a
		}
		d[0], d[1], d[2] = a, s[1], b
	}
}

func swapScalar(dst, src []byte) {
	for i := 0; i+4 <= len(src); i += 4 {
		s, d := src[i:i+4], dst[i:i+4]
		d[0], d[1], d[2], d[3] = s[2], s[1], s[0], s[3]
	}
}

// SetOpaque makes every pixel opaque.
func SetOpaque(p []byte) {
	for ; len(p) >= 8; p = p[8:] {
		binary.LittleEndian.PutUint64(p, binary.LittleEndian.Uint64(p)|0xff000000ff000000)
	}
	if len(p) >= 4 {
		p[3] = 0xff
	}
}

// Words returns p, whose length must be a multiple of 4, as 32-bit words in
// native byte order. p must be aligned, as freshly made slices are.
func Words(p []byte) []uint32 {
	if len(p) == 0 {
		return nil
	}
	return unsafe.Slice((*uint32)(unsafe.Pointer(&p[0])), len(p)/4)
}

var littleEndian = binary.NativeEndian.Uint16([]byte{1, 0}) == 1

// FromARGB stores 0xAARRGGBB words as RGBA bytes. dst and src may be the same
// memory.
func FromARGB(dst []byte, src []uint32) {
	if len(src) == 0 {
		return
	}
	if littleEndian {
		SwapRB(dst, unsafe.Slice((*byte)(unsafe.Pointer(&src[0])), 4*len(src)))
		return
	}
	for i, v := range src {
		binary.BigEndian.PutUint32(dst[4*i:], v<<8|v>>24)
	}
}

// ToARGB is the inverse of FromARGB.
func ToARGB(dst []uint32, src []byte) {
	if len(dst) == 0 {
		return
	}
	if littleEndian {
		SwapRB(unsafe.Slice((*byte)(unsafe.Pointer(&dst[0])), 4*len(dst)), src)
		return
	}
	for i := range dst {
		v := binary.BigEndian.Uint32(src[4*i:])
		dst[i] = v>>8 | v<<24
	}
}
