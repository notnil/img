package bmff

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/notnil/img/internal/par"
	"github.com/notnil/img/internal/yuv"
)

// Decoder decodes the coded data of one item.
type Decoder func(it *Item, data []byte, workers int) (*yuv.Frame, error)

var errGrid = errors.New("bmff: invalid grid")

const maxPixels = 1 << 28

// Colour is the colour information that a file gives outside the coded data.
type Colour struct {
	Set                         bool
	Primaries, Transfer, Matrix int
	FullRange                   bool
	ICC                         []byte
}

// Colour returns the colour properties of an item.
func (it *Item) Colour() (c Colour) {
	for _, p := range it.Props {
		if p.Type != "colr" || len(p.Data) < 4 {
			continue
		}
		switch string(p.Data[:4]) {
		case "nclx":
			if d := p.Data[4:]; len(d) >= 7 && !c.Set {
				c.Set = true
				c.Primaries = int(binary.BigEndian.Uint16(d))
				c.Transfer = int(binary.BigEndian.Uint16(d[2:]))
				c.Matrix = int(binary.BigEndian.Uint16(d[4:]))
				c.FullRange = d[6]&0x80 != 0
			}
		case "prof", "rICC":
			if c.ICC == nil {
				c.ICC = p.Data[4:]
			}
		}
	}
	return c
}

// Decode decodes an item with everything that applies to it: tiles, colour
// description, cropping, rotation and mirroring.
func (f *File) Decode(it *Item, dec Decoder, workers int) (*yuv.Frame, error) {
	return f.derive(it, dec, workers, 0)
}

// maxDerived bounds how many items may be derived from one another in a row.
const maxDerived = 8

func (f *File) derive(it *Item, dec Decoder, workers, depth int) (m *yuv.Frame, err error) {
	if it.Type == "iden" {
		// The same picture as another item, with transformations of its own.
		src := f.Source(it)
		if src == nil || depth == maxDerived {
			return nil, ErrInvalid
		}
		m, err = f.derive(src, dec, workers, depth+1)
	} else {
		m, err = f.decode(it, dec, workers)
	}
	if err != nil {
		return nil, err
	}
	if c := it.Colour(); c.Set {
		m.Primaries, m.Transfer, m.Matrix, m.FullRange = c.Primaries, c.Transfer, c.Matrix, c.FullRange
	}
	for _, p := range it.Props {
		switch p.Type {
		case "clap":
			if x, y, w, h, ok := cleanAperture(p.Data, m.W, m.H); ok {
				m = m.Crop(x, y, w, h)
			}
		case "irot":
			if len(p.Data) > 0 && p.Data[0]&3 != 0 {
				m = m.Turn(yuv.Orient(p.Data[0]&3), workers)
			}
		case "imir":
			if len(p.Data) > 0 {
				o := yuv.FlipY
				if p.Data[0]&1 != 0 {
					o = yuv.FlipX
				}
				m = m.Turn(o, workers)
			}
		default:
			if p.Essential && !knownProps[p.Type] {
				return nil, fmt.Errorf("bmff: unsupported property %q", p.Type)
			}
		}
	}
	return m, nil
}

var knownProps = map[string]bool{
	"ispe": true, "pixi": true, "colr": true, "pasp": true, "auxC": true, "av1C": true, "hvcC": true,
	"a1op": true, "lsel": true, "a1lx": true, "clli": true, "mdcv": true, "amve": true, "cclv": true,
}

// Source returns the first item that a derived item is made of, or nil.
func (f *File) Source(it *Item) *Item {
	if ids := it.Refs["dimg"]; len(ids) > 0 {
		return f.Items[ids[0]]
	}
	return nil
}

// OrientedSize returns the size of an item after cropping and rotation.
func (it *Item) OrientedSize() (w, h int, ok bool) {
	if w, h, ok = it.Size(); !ok {
		return
	}
	for _, p := range it.Props {
		switch p.Type {
		case "clap":
			if _, _, cw, ch, ok := cleanAperture(p.Data, w, h); ok {
				w, h = cw, ch
			}
		case "irot":
			if len(p.Data) > 0 && p.Data[0]&1 != 0 {
				w, h = h, w
			}
		}
	}
	return
}

// cleanAperture works out a crop given as fractions around the centre.
func cleanAperture(b []byte, fw, fh int) (x, y, w, h int, ok bool) {
	if len(b) < 32 {
		return
	}
	var v [8]int64
	for i := range v {
		v[i] = int64(int32(binary.BigEndian.Uint32(b[4*i:])))
	}
	for i := 1; i < 8; i += 2 {
		if v[i] <= 0 {
			return
		}
	}
	if v[0] <= 0 || v[2] <= 0 || v[0]%v[1] != 0 || v[2]%v[3] != 0 {
		return
	}
	cw, ch := v[0]/v[1], v[2]/v[3]
	// The left edge is offset + (full - crop) / 2.
	at := func(n, d, full, crop int64) (int64, bool) {
		num, den := 2*n+(full-crop)*d, 2*d
		return num / den, num >= 0 && num%den == 0
	}
	x0, okX := at(v[4], v[5], int64(fw), cw)
	y0, okY := at(v[6], v[7], int64(fh), ch)
	if !okX || !okY || x0+cw > int64(fw) || y0+ch > int64(fh) {
		return
	}
	return int(x0), int(y0), int(cw), int(ch), true
}

func (f *File) decode(it *Item, dec Decoder, workers int) (*yuv.Frame, error) {
	data, err := f.Data(it)
	if err != nil {
		return nil, err
	}
	if it.Type != "grid" {
		return dec(it, data, workers)
	}
	r := &reader{b: data}
	r.uint(1)
	wide := int(r.uint(1)&1)*2 + 2
	rows, cols := int(r.uint(1))+1, int(r.uint(1))+1
	w, h := int(r.uint(wide)), int(r.uint(wide))
	ids := it.Refs["dimg"]
	if r.err || w == 0 || h == 0 || w > maxPixels/h || len(ids) != rows*cols {
		return nil, errGrid
	}
	// The first tile says what the rest look like.
	tile := func(i, workers int) (*yuv.Frame, error) {
		t := f.Items[ids[i]]
		if t == nil || t.Type == "grid" {
			return nil, errGrid
		}
		data, err := f.Data(t)
		if err != nil {
			return nil, err
		}
		return dec(t, data, workers)
	}
	first, err := tile(0, workers)
	if err != nil {
		return nil, err
	}
	if first.W*cols < w || first.H*rows < h || first.W*(cols-1) >= w || first.H*(rows-1) >= h ||
		cols > 1 && first.W&first.SubX != 0 || rows > 1 && first.H&first.SubY != 0 {
		return nil, errGrid
	}
	if len(ids) == 1 {
		return first.Crop(0, 0, w, h), nil
	}
	out := first.New(w, h)
	if err := out.Paste(first, 0, 0); err != nil {
		return nil, err
	}
	fw, fh := first.W, first.H
	first.Release()
	n := par.Workers(workers)
	inner := max(1, n/(len(ids)-1))
	var fail atomic.Pointer[error]
	par.Each(len(ids)-1, n, func(i int) {
		if fail.Load() != nil {
			return
		}
		i++
		m, err := tile(i, inner)
		if err == nil && (m.W != fw || m.H != fh) {
			err = errGrid
		}
		if err == nil {
			err = out.Paste(m, i%cols*fw, i/cols*fh)
			m.Release()
		}
		if err != nil {
			fail.CompareAndSwap(nil, &err)
		}
	})
	if err := fail.Load(); err != nil {
		return nil, *err
	}
	return out, nil
}
