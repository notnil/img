package main

import (
	"bytes"
	"image"
	"path/filepath"
	"testing"

	"github.com/notnil/img/webp"
	xwebp "golang.org/x/image/webp"
	"os"
)

// TestWebPPlanes compares planes with x/image/webp, which avoids differences
// in colour conversion and chroma upsampling between decoders.
func TestWebPPlanes(t *testing.T) {
	var files []string
	for _, g := range []string{os.Getenv("IMG_CORPUS") + "/webp-conformance/valid/*.webp", os.Getenv("BENCH_REF") + "/webp/*"} {
		m, _ := filepath.Glob(g)
		files = append(files, m...)
	}
	if len(files) == 0 {
		t.Skip("IMG_CORPUS and BENCH_REF are not set")
	}
	same := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		x, xerr := xwebp.Decode(bytes.NewReader(b))
		m, err := webp.DecodeBytes(b)
		if err != nil {
			if xerr == nil {
				t.Errorf("%s: %v", f, err)
			}
			continue
		}
		if xerr != nil {
			t.Logf("%s: only ours: %v", f, xerr)
			continue
		}
		if !samePlanes(m, x) {
			t.Errorf("%s: %T differs from x/image", f, m)
			continue
		}
		same++
	}
	t.Logf("%d of %d files identical", same, len(files))
}

func samePlanes(a, b image.Image) bool {
	plane := func(p, q []byte, ps, qs, w, h int) bool {
		for y := range h {
			if !bytes.Equal(p[y*ps:][:w], q[y*qs:][:w]) {
				return false
			}
		}
		return true
	}
	if a.Bounds().Size() != b.Bounds().Size() {
		return false
	}
	w, h := a.Bounds().Dx(), a.Bounds().Dy()
	ycc := func(p, q *image.YCbCr) bool {
		return plane(p.Y, q.Y, p.YStride, q.YStride, w, h) && plane(p.Cb, q.Cb, p.CStride, q.CStride, (w+1)/2, (h+1)/2) && plane(p.Cr, q.Cr, p.CStride, q.CStride, (w+1)/2, (h+1)/2)
	}
	switch p := a.(type) {
	case *image.NRGBA:
		q, ok := b.(*image.NRGBA)
		return ok && plane(p.Pix, q.Pix, p.Stride, q.Stride, 4*w, h)
	case *image.YCbCr:
		q, ok := b.(*image.YCbCr)
		return ok && ycc(p, q)
	case *image.NYCbCrA:
		q, ok := b.(*image.NYCbCrA)
		return ok && ycc(&p.YCbCr, &q.YCbCr) && plane(p.A, q.A, p.AStride, q.AStride, w, h)
	}
	return false
}
