// Package bmff reads and writes the parts of the ISO base media file format
// that still picture formats such as AVIF and HEIC use.
package bmff

import (
	"encoding/binary"
	"errors"
	"strings"
)

var (
	ErrInvalid = errors.New("bmff: invalid file structure")
	errShort   = errors.New("bmff: unexpected end of data")
)

const (
	maxItems  = 1 << 14
	maxCopies = 1 << 28 // bytes gathered for one item
)

// Next splits the first box off b. Full boxes keep their version and flags in
// the data.
func Next(b []byte) (typ string, data, rest []byte, err error) {
	if len(b) < 8 {
		return "", nil, nil, errShort
	}
	size := uint64(binary.BigEndian.Uint32(b))
	typ = string(b[4:8])
	head := uint64(8)
	switch size {
	case 0:
		size = uint64(len(b))
	case 1:
		if len(b) < 16 {
			return "", nil, nil, errShort
		}
		size, head = binary.BigEndian.Uint64(b[8:]), 16
	}
	if typ == "uuid" {
		head += 16
	}
	if size < head {
		return "", nil, nil, ErrInvalid
	}
	if size > uint64(len(b)) {
		return typ, b[min(head, uint64(len(b))):], nil, errShort
	}
	return typ, b[head:size], b[size:], nil
}

// each calls fn for every box in b.
func each(b []byte, fn func(typ string, data []byte) error) error {
	for len(b) > 0 {
		typ, data, rest, err := Next(b)
		if err != nil {
			return err
		}
		if err := fn(typ, data); err != nil {
			return err
		}
		b = rest
	}
	return nil
}

// reader consumes big endian fields.
type reader struct {
	b   []byte
	err bool
}

func (r *reader) uint(n int) uint64 {
	if len(r.b) < n {
		r.err, r.b = true, nil
		return 0
	}
	v := uint64(0)
	for _, c := range r.b[:n] {
		v = v<<8 | uint64(c)
	}
	r.b = r.b[n:]
	return v
}

func (r *reader) full() (version, flags int) {
	v := r.uint(4)
	return int(v >> 24), int(v & 0xffffff)
}

func (r *reader) string() string {
	i := strings.IndexByte(string(r.b), 0)
	if i < 0 {
		s := string(r.b)
		r.b = nil
		return s
	}
	s := string(r.b[:i])
	r.b = r.b[i+1:]
	return s
}

// Prop is an item property.
type Prop struct {
	Type      string
	Data      []byte
	Essential bool
}

type extent struct{ off, size uint64 }

// Item is one entry of a meta box.
type Item struct {
	ID      uint32
	Type    string
	Mime    string
	Props   []Prop
	Refs    map[string][]uint32
	method  int
	extents []extent
	direct  []byte // the data itself, for samples of a track
}

// Prop returns the data of the first property of a type.
func (it *Item) Prop(typ string) []byte {
	for _, p := range it.Props {
		if p.Type == typ {
			return p.Data
		}
	}
	return nil
}

// Size returns the dimensions that the item declares.
func (it *Item) Size() (w, h int, ok bool) {
	p := it.Prop("ispe")
	if len(p) < 12 {
		return 0, 0, false
	}
	return int(binary.BigEndian.Uint32(p[4:])), int(binary.BigEndian.Uint32(p[8:])), true
}

// File is a parsed file.
type File struct {
	Brands  []string // the major brand first
	Primary uint32
	Items   map[uint32]*Item
	raw     []byte
	idat    []byte
}

// HasBrand reports whether b starts with a file type box naming one of the
// brands.
func HasBrand(b []byte, brands ...string) bool {
	typ, data, _, err := Next(b)
	if err != nil && len(data) == 0 || typ != "ftyp" {
		return false
	}
	for _, have := range brandsOf(data) {
		for _, want := range brands {
			if have == want {
				return true
			}
		}
	}
	return false
}

func brandsOf(data []byte) (out []string) {
	for i := 0; i+4 <= len(data); i += 4 {
		if i != 4 {
			out = append(out, string(data[i:i+4]))
		}
	}
	return
}

// Parse reads the structure of a file. A file without a primary item gets one
// from the first sample of its picture track.
func Parse(b []byte) (*File, error) {
	f := &File{Items: map[uint32]*Item{}, raw: b}
	var moov []byte
	for rest := b; len(rest) > 0; {
		typ, data, next, err := Next(rest)
		if err != nil {
			// A media box may be cut off, anything else is an error unless the
			// structure is already known.
			if typ == "mdat" || f.Primary != 0 || moov != nil {
				break
			}
			return nil, err
		}
		rest = next
		switch typ {
		case "ftyp":
			f.Brands = brandsOf(data)
		case "meta":
			if f.Primary == 0 {
				if err := f.meta(data); err != nil {
					return nil, err
				}
			}
		case "moov":
			moov = data
		}
	}
	if len(f.Brands) == 0 {
		return nil, ErrInvalid
	}
	if f.Items[f.Primary] == nil {
		if moov == nil {
			return nil, ErrInvalid
		}
		if err := f.movie(moov); err != nil {
			return nil, err
		}
	}
	return f, nil
}

func (f *File) item(id uint32) *Item {
	it := f.Items[id]
	if it == nil && len(f.Items) < maxItems {
		it = &Item{ID: id, Refs: map[string][]uint32{}}
		f.Items[id] = it
	}
	if it == nil {
		return &Item{ID: id, Refs: map[string][]uint32{}}
	}
	return it
}

func (f *File) meta(b []byte) error {
	if len(b) < 4 {
		return errShort
	}
	var props []Prop
	var assoc [][]byte
	err := each(b[4:], func(typ string, data []byte) error {
		r := &reader{b: data}
		switch typ {
		case "pitm":
			v, _ := r.full()
			f.Primary = uint32(r.uint(2 + 2*min(v, 1)))
		case "iloc":
			f.locations(r)
		case "iinf":
			v, _ := r.full()
			r.uint(2 + 2*min(v, 1))
			return each(r.b, func(typ string, data []byte) error {
				if typ == "infe" {
					f.info(&reader{b: data})
				}
				return nil
			})
		case "iref":
			v, _ := r.full()
			n := 2 + 2*min(v, 1)
			return each(r.b, func(typ string, data []byte) error {
				r := &reader{b: data}
				it := f.item(uint32(r.uint(n)))
				for c := r.uint(2); c > 0 && !r.err; c-- {
					if id := uint32(r.uint(n)); !r.err {
						it.Refs[typ] = append(it.Refs[typ], id)
					}
				}
				return nil
			})
		case "iprp":
			return each(data, func(typ string, data []byte) error {
				switch typ {
				case "ipco":
					return each(data, func(typ string, data []byte) error {
						props = append(props, Prop{Type: typ, Data: data})
						return nil
					})
				case "ipma":
					assoc = append(assoc, data)
				}
				return nil
			})
		case "idat":
			f.idat = data
		}
		if r.err {
			return errShort
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, a := range assoc {
		r := &reader{b: a}
		v, flags := r.full()
		for n := r.uint(4); n > 0 && !r.err; n-- {
			it := f.item(uint32(r.uint(2 + 2*min(v, 1))))
			for c := r.uint(1); c > 0 && !r.err; c-- {
				i := int(r.uint(1))
				essential := i&0x80 != 0
				i &= 0x7f
				if flags&1 != 0 {
					i = i<<8 | int(r.uint(1))
				}
				if i == 0 {
					continue
				}
				if i > len(props) {
					return ErrInvalid
				}
				p := props[i-1]
				p.Essential = essential
				it.Props = append(it.Props, p)
			}
		}
		if r.err {
			return errShort
		}
	}
	return nil
}

func (f *File) info(r *reader) {
	v, _ := r.full()
	if v < 2 {
		return
	}
	id := uint32(r.uint(2 * (v - 1)))
	r.uint(2)
	typ := string(r.b[:min(4, len(r.b))])
	r.uint(4)
	if r.err {
		return
	}
	it := f.item(id)
	it.Type = typ
	r.string()
	if typ == "mime" {
		it.Mime = r.string()
	}
}

func (f *File) locations(r *reader) {
	v, _ := r.full()
	s := int(r.uint(2))
	offSize, lenSize, baseSize, idxSize := s>>12, s>>8&15, s>>4&15, s&15
	if v == 0 {
		idxSize = 0
	}
	if max(offSize, lenSize, baseSize, idxSize) > 8 {
		r.err = true
		return
	}
	wide := 2
	if v == 2 {
		wide = 4
	}
	for n := r.uint(wide); n > 0 && !r.err; n-- {
		it := f.item(uint32(r.uint(wide)))
		if v > 0 {
			it.method = int(r.uint(2) & 15)
		}
		if r.uint(2) != 0 {
			it.method = -1 // the data is in another file
		}
		base := r.uint(baseSize)
		for c := r.uint(2); c > 0 && !r.err; c-- {
			r.uint(idxSize)
			off := base + r.uint(offSize)
			it.extents = append(it.extents, extent{off, r.uint(lenSize)})
			if offSize+lenSize == 0 && len(it.extents) > 1 {
				r.err = true
			}
		}
	}
}

// Data returns the content of an item.
func (f *File) Data(it *Item) ([]byte, error) {
	if it.direct != nil {
		return it.direct, nil
	}
	src := f.raw
	switch it.method {
	case 0:
	case 1:
		src = f.idat
	default:
		return nil, ErrInvalid
	}
	var out []byte
	for i, e := range it.extents {
		if e.off > uint64(len(src)) {
			return nil, errShort
		}
		part := src[e.off:]
		if e.size > uint64(len(part)) {
			return nil, errShort
		}
		if e.size != 0 {
			part = part[:e.size]
		}
		if i == 0 && len(it.extents) == 1 {
			return part, nil
		}
		if len(out)+len(part) > maxCopies {
			return nil, ErrInvalid
		}
		out = append(out, part...)
	}
	if len(out) == 0 {
		return nil, errShort
	}
	return out, nil
}

// Alpha returns the item that holds the transparency of it, and whether the
// colours are already multiplied by it.
func (f *File) Alpha(it *Item) (alpha *Item, premultiplied bool) {
	for _, a := range f.Items {
		if (alpha == nil || a.ID < alpha.ID) && isAlpha(a) {
			for _, id := range a.Refs["auxl"] {
				if id == it.ID {
					alpha = a
				}
			}
		}
	}
	if alpha == nil {
		return nil, false
	}
	for _, id := range it.Refs["prem"] {
		premultiplied = premultiplied || id == alpha.ID
	}
	return alpha, premultiplied
}

func isAlpha(it *Item) bool {
	p := it.Prop("auxC")
	if len(p) < 4 {
		return false
	}
	r := &reader{b: p[4:]}
	return alphaURN(r.string())
}

func alphaURN(s string) bool {
	return s == "urn:mpeg:mpegB:cicp:systems:auxiliary:alpha" || s == "urn:mpeg:hevc:2015:auxid:1"
}

// movie turns the first sample of the first picture track into the primary
// item, and that of its alpha track into another.
func (f *File) movie(b []byte) error {
	type track struct {
		id   uint32
		item *Item
		aux  bool
		auxl []uint32
		prem []uint32
	}
	var tracks []track
	err := each(b, func(typ string, data []byte) error {
		if typ != "trak" || len(tracks) > 64 {
			return nil
		}
		var t track
		var handler string
		var s sampleTable
		err := walk(data, func(typ string, data []byte) error {
			r := &reader{b: data}
			switch typ {
			case "tkhd":
				v, _ := r.full()
				r.uint(8 + 8*min(v, 1))
				t.id = uint32(r.uint(4))
			case "hdlr":
				r.full()
				r.uint(4)
				if len(r.b) >= 4 && handler == "" {
					handler = string(r.b[:4])
				}
			case "tref":
				return each(data, func(typ string, data []byte) error {
					r := &reader{b: data}
					for len(r.b) >= 4 {
						id := uint32(r.uint(4))
						switch typ {
						case "auxl":
							t.auxl = append(t.auxl, id)
						case "prem":
							t.prem = append(t.prem, id)
						}
					}
					return nil
				})
			default:
				s.box(typ, r)
			}
			if r.err {
				return errShort
			}
			return nil
		})
		if err != nil {
			return err
		}
		if handler != "pict" && handler != "auxv" || s.item == nil {
			return nil
		}
		if s.offset > uint64(len(f.raw)) || s.size > uint64(len(f.raw))-s.offset {
			return nil
		}
		t.aux = handler == "auxv"
		t.item = s.item
		t.item.direct = f.raw[s.offset:][:s.size]
		tracks = append(tracks, t)
		return nil
	})
	if err != nil {
		return err
	}
	for i := range tracks {
		t := &tracks[i]
		if t.aux || t.id == 0 {
			continue
		}
		t.item.ID, f.Primary = t.id, t.id
		t.item.Refs = map[string][]uint32{"prem": t.prem}
		f.Items = map[uint32]*Item{t.id: t.item}
		for _, a := range tracks {
			for _, id := range a.auxl {
				if a.aux && id == t.id && a.id != t.id {
					a.item.ID = a.id
					a.item.Refs = map[string][]uint32{"auxl": {t.id}}
					f.Items[a.id] = a.item
				}
			}
		}
		return nil
	}
	return ErrInvalid
}

// walk visits the boxes of a track, entering those that only hold others.
func walk(b []byte, fn func(typ string, data []byte) error) error {
	return each(b, func(typ string, data []byte) error {
		switch typ {
		case "mdia", "minf", "stbl":
			return walk(data, fn)
		}
		return fn(typ, data)
	})
}

type sampleTable struct {
	item         *Item
	offset, size uint64
}

func (s *sampleTable) box(typ string, r *reader) {
	switch typ {
	case "stsd":
		r.full()
		if r.uint(4) == 0 {
			return
		}
		typ, data, _, err := Next(r.b)
		if err != nil || len(data) < 78 {
			r.err = true
			return
		}
		it := &Item{Type: typ}
		w, h := binary.BigEndian.Uint16(data[24:]), binary.BigEndian.Uint16(data[26:])
		ispe := make([]byte, 12)
		binary.BigEndian.PutUint32(ispe[4:], uint32(w))
		binary.BigEndian.PutUint32(ispe[8:], uint32(h))
		it.Props = append(it.Props, Prop{Type: "ispe", Data: ispe})
		if each(data[78:], func(typ string, data []byte) error {
			if typ == "auxi" {
				typ = "auxC"
			}
			it.Props = append(it.Props, Prop{Type: typ, Data: data})
			return nil
		}) != nil {
			r.err = true
			return
		}
		s.item = it
	case "stco", "co64":
		r.full()
		if r.uint(4) > 0 {
			s.offset = r.uint(4 << b2i(typ == "co64"))
		}
	case "stsz":
		r.full()
		size := r.uint(4)
		if n := r.uint(4); size == 0 && n > 0 {
			size = r.uint(4)
		}
		s.size = size
	}
}

func b2i(v bool) int {
	if v {
		return 1
	}
	return 0
}
