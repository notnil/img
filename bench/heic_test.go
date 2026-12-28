package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	ref "github.com/gen2brain/h265/hevc"
	"github.com/notnil/img/internal/bmff"
	"github.com/notnil/img/internal/hevc"
	"github.com/notnil/img/internal/yuv"
)

// referenceHEVC decodes the first picture of an item with gen2brain/h265.
func referenceHEVC(config, data []byte) (*ref.Picture, error) {
	var d ref.Decoder
	b := config[23:]
	var sets []byte
	for range config[22] {
		n := int(b[1])<<8 | int(b[2])
		b = b[3:]
		for range n {
			l := int(b[0])<<8 | int(b[1])
			sets = append(append(sets, 0, 0, 0, 1), b[2:2+l]...)
			b = b[2+l:]
		}
	}
	nals := ref.SplitAnnexB(sets)
	for _, n := range append(nals, ref.SplitHVCC(data, int(config[21]&3)+1)...) {
		out, err := d.DecodeNAL(n)
		if err != nil {
			return nil, err
		}
		if len(out) > 0 {
			return out[0], nil
		}
	}
	if out := d.Flush(); len(out) > 0 {
		return out[0], nil
	}
	return nil, ref.ErrInvalid
}

// TestHEVCPlanes compares decoded planes with gen2brain/h265, item by item.
func TestHEVCPlanes(t *testing.T) {
	root := os.Getenv("IMG_CORPUS")
	if root == "" {
		t.Skip("IMG_CORPUS is not set")
	}
	files, _ := filepath.Glob(root + "/heic-conformance/valid/*/*.hei[cf]")
	more, _ := filepath.Glob(os.Getenv("HEIC_FILES") + "/*.heic")
	same, total := 0, 0
	for _, p := range append(files, more...) {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		f, err := bmff.Parse(b)
		if err != nil {
			t.Logf("%s: %v", filepath.Base(p), err)
			continue
		}
		for _, it := range f.Items {
			if it.Type != "hvc1" {
				continue
			}
			data, err := f.Data(it)
			if err != nil {
				continue
			}
			name := filepath.Base(p)
			got, err := hevc.Decode(it.Prop("hvcC"), data, hevc.Options{})
			w, wantErr := referenceHEVC(it.Prop("hvcC"), data)
			if w == nil {
				t.Logf("%s item %d: h265 fails (%v), we return %v", name, it.ID, wantErr, err)
				continue
			}
			total++
			if err != nil {
				t.Errorf("%s item %d: %v", name, it.ID, err)
				continue
			}
			if w.CropW != got.W || w.CropH != got.H {
				t.Errorf("%s item %d: %dx%d, h265 has %dx%d", name, it.ID, got.W, got.H, w.CropW, w.CropH)
				continue
			}
			ok := true
			for i := range got.Count() {
				pl := &got.Planes[i]
				d8, d16 := [3][]uint8{w.Y, w.Cb, w.Cr}[i], [3][]uint16{w.Y16, w.Cb16, w.Cr16}[i]
				st, cx, cy := w.StrideY, w.CropX, w.CropY
				if i > 0 {
					st, cx, cy = w.StrideC, cx>>got.SubX, cy>>got.SubY
				}
				bad, fx, fy := 0, -1, -1
				for y := range pl.H {
					for x, v := range pl.Row(y) {
						o := (y+cy)*st + x + cx
						r := uint16(0)
						if d16 != nil {
							r = d16[o]
						} else {
							r = uint16(d8[o])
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

// TestLibheif compares decoded planes with libheif.
func TestLibheif(t *testing.T) {
	files, _ := filepath.Glob(os.Getenv("IMG_CORPUS") + "/heic-conformance/*/*/*.hei[cf]")
	more, _ := filepath.Glob(os.Getenv("HEIC_FILES") + "/*.heic")
	if files = append(files, more...); len(files) == 0 {
		t.Skip("IMG_CORPUS is not set")
	}
	cmd := exec.Command("python3", "heifplanes.py")
	cmd.Stdin = strings.NewReader(strings.Join(files, "\n"))
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Skip("libheif is not available: ", err)
	}
	same := 0
	for i, want := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		b, err := os.ReadFile(files[i])
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if f, err := bmff.Parse(b); err != nil {
			got = "error " + err.Error()
		} else if m, err := f.Decode(f.Items[f.Primary], func(it *bmff.Item, data []byte, workers int) (*yuv.Frame, error) {
			if it.Type != "hvc1" {
				return nil, errors.New("type " + it.Type)
			}
			return hevc.Decode(it.Prop("hvcC"), data, hevc.Options{Workers: workers})
		}, 0); err != nil {
			got = "error " + err.Error()
		} else {
			for c := range m.Count() {
				p := &m.Planes[c]
				h := sha256.New()
				for y := range p.H {
					var row []byte
					for _, v := range p.Row(y) {
						if row = append(row, byte(v)); m.BitDepth > 8 {
							row = append(row, byte(v>>8))
						}
					}
					h.Write(row)
				}
				got += fmt.Sprintf(" %dx%d/%d:%x", p.W, p.H, m.BitDepth, h.Sum(nil)[:8])
			}
			got = strings.TrimSpace(got)
		}
		if got == want {
			same++
			continue
		}
		if !strings.HasPrefix(got, "error type") {
			t.Logf("%s:\n\tours    %s\n\tlibheif %s", filepath.Base(files[i]), got, want)
		}
	}
	t.Logf("%d of %d files identical", same, len(files))
}
