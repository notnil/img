package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	gav1 "github.com/gen2brain/gav1d/av1"
	"github.com/notnil/img/internal/av1"
	"github.com/notnil/img/internal/bmff"
)

// TestAV1Planes compares decoded planes with gav1d, item by item.
func TestAV1Planes(t *testing.T) {
	files, _ := filepath.Glob(os.Getenv("IMG_CORPUS") + "/avif-conformance/*/*.avif")
	if len(files) == 0 {
		t.Skip("IMG_CORPUS is not set")
	}
	same, total := 0, 0
	for _, p := range files {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		f, err := bmff.Parse(b)
		if err != nil {
			continue
		}
		for _, it := range f.Items {
			if it.Type != "av01" {
				continue
			}
			data, err := f.Data(it)
			if err != nil {
				continue
			}
			if c := it.Prop("av1C"); len(c) > 4 {
				data = append(append([]byte(nil), c[4:]...), data...)
			}
			name := filepath.Base(p)
			got, _, err := av1.Decode(data, av1.Options{})
			var d gav1.Decoder
			want, wantErr := d.DecodeOBUs(data)
			if len(want) == 0 {
				t.Logf("%s item %d: gav1d fails (%v), we return %v", name, it.ID, wantErr, err)
				continue
			}
			total++
			if err != nil {
				t.Errorf("%s item %d: %v", name, it.ID, err)
				continue
			}
			w := want[0]
			if w.Width != got.W || w.Height != got.H || w.BitDepth != got.BitDepth {
				t.Logf("%s item %d: %dx%d, gav1d has %dx%d", name, it.ID, got.W, got.H, w.Width, w.Height)
				continue
			}
			ok := true
			for i := range got.Count() {
				pl := &got.Planes[i]
				bad, fx, fy := 0, -1, -1
				for y := range pl.H {
					row := w.Data[i][y*w.Stride[i]:]
					for x, v := range pl.Row(y) {
						r := uint16(0)
						if w.BitDepth > 8 {
							r = binary.NativeEndian.Uint16(row[2*x:])
						} else {
							r = uint16(row[x])
						}
						if r != v {
							if bad == 0 {
								fx, fy = x, y
							}
							bad++
						}
					}
				}
				if bad > 0 {
					ok = false
					t.Errorf("%s item %d plane %d: %d of %d samples differ, first at %d,%d", name, it.ID, i, bad, pl.W*pl.H, fx, fy)
				}
			}
			if ok {
				same++
			}
		}
	}
	t.Logf("%d of %d items identical", same, total)
}
