// Package tiff implements a TIFF and BigTIFF decoder and a TIFF encoder.
//
// The decoder reads strips and tiles, chunky and planar, in either byte order,
// uncompressed or with LZW, Deflate, PackBits, CCITT Group 3 and 4, or JPEG
// compression. Samples may have 1 to 32 bits; floating point samples, CIELab
// and LogLuv are not supported. It returns the same image types as
// golang.org/x/image/tiff.
package tiff

import (
	"encoding/binary"
	"image"
	"io"
	"math"

	"github.com/notnil/img/internal/input"
)

// FormatError reports that the input is not a valid TIFF.
type FormatError string

func (e FormatError) Error() string { return "tiff: invalid format: " + string(e) }

// UnsupportedError reports a valid but unimplemented TIFF feature.
type UnsupportedError string

func (e UnsupportedError) Error() string { return "tiff: unsupported feature: " + string(e) }

func init() {
	for _, m := range []string{"II\x2a\x00", "MM\x00\x2a", "II\x2b\x00", "MM\x00\x2b"} {
		image.RegisterFormat("tiff", m, Decode, DecodeConfig)
	}
}

const (
	tagWidth           = 256
	tagHeight          = 257
	tagBitsPerSample   = 258
	tagCompression     = 259
	tagPhotometric     = 262
	tagFillOrder       = 266
	tagStripOffsets    = 273
	tagSamplesPerPixel = 277
	tagRowsPerStrip    = 278
	tagStripByteCounts = 279
	tagXResolution     = 282
	tagYResolution     = 283
	tagPlanarConfig    = 284
	tagT4Options       = 292
	tagResolutionUnit  = 296
	tagPredictor       = 317
	tagColorMap        = 320
	tagTileWidth       = 322
	tagTileHeight      = 323
	tagTileOffsets     = 324
	tagTileByteCounts  = 325
	tagExtraSamples    = 338
	tagSampleFormat    = 339
	tagJPEGTables      = 347
	tagJPEGOffset      = 513
	tagJPEGLength      = 514
	tagYCbCrCoeffs     = 529
	tagYCbCrSubsample  = 530
	tagReferenceBW     = 532
)

const (
	compNone        = 1
	compCCITT       = 2
	compG3          = 3
	compG4          = 4
	compLZW         = 5
	compOldJPEG     = 6
	compJPEG        = 7
	compDeflate     = 8
	compPackBits    = 32773
	compDeflateOld  = 32946
	maxDirectories  = 1 << 14
	maxPixels       = 1 << 31
	maxDecodedBytes = 1 << 34
)

const (
	photoWhiteIsZero = iota
	photoBlackIsZero
	photoRGB
	photoPalette
	photoMask
	photoCMYK
	photoYCbCr
)

type field struct {
	typ  uint16
	n    int
	data []byte
}

// file is a parsed TIFF header. dir holds the directory being decoded.
type file struct {
	b     []byte
	order binary.ByteOrder
	big   bool
}

type dir map[uint16]field

var typeSize = [...]int{1: 1, 2: 1, 3: 2, 4: 4, 5: 8, 6: 1, 7: 1, 8: 2, 9: 4, 10: 8, 11: 4, 12: 8, 13: 4, 16: 8, 17: 8, 18: 8}

func open(b []byte) (f file, first uint64, err error) {
	if len(b) < 8 {
		return f, 0, io.ErrUnexpectedEOF
	}
	f.b = b
	switch string(b[:2]) {
	case "II":
		f.order = binary.LittleEndian
	case "MM":
		f.order = binary.BigEndian
	default:
		return f, 0, FormatError("bad byte order mark")
	}
	switch f.order.Uint16(b[2:]) {
	case 42:
		return f, uint64(f.order.Uint32(b[4:])), nil
	case 43:
		if len(b) < 16 {
			return f, 0, io.ErrUnexpectedEOF
		}
		if f.order.Uint16(b[4:]) != 8 {
			return f, 0, FormatError("bad BigTIFF offset size")
		}
		f.big = true
		return f, f.order.Uint64(b[8:]), nil
	}
	return f, 0, FormatError("bad magic number")
}

// at returns n bytes at off, or nil if they are not all there.
func (f *file) at(off uint64, n int) []byte {
	if off > uint64(len(f.b)) || uint64(n) > uint64(len(f.b))-off {
		return nil
	}
	return f.b[off : off+uint64(n)]
}

// dir parses the directory at off and returns the offset of the next one.
func (f *file) dir(off uint64) (dir, uint64, error) {
	countSize, entry, inline := 2, 12, 4
	if f.big {
		countSize, entry, inline = 8, 20, 8
	}
	h := f.at(off, countSize)
	if h == nil {
		return nil, 0, io.ErrUnexpectedEOF
	}
	var n uint64
	if f.big {
		n = f.order.Uint64(h)
	} else {
		n = uint64(f.order.Uint16(h))
	}
	if n > 1<<16 {
		return nil, 0, FormatError("too many directory entries")
	}
	e := f.at(off+uint64(countSize), int(n)*entry)
	if e == nil {
		return nil, 0, io.ErrUnexpectedEOF
	}
	d := make(dir, n)
	for ; len(e) > 0; e = e[entry:] {
		tag, typ := f.order.Uint16(e), f.order.Uint16(e[2:])
		var cnt uint64
		if f.big {
			cnt = f.order.Uint64(e[4:])
		} else {
			cnt = uint64(f.order.Uint32(e[4:]))
		}
		if int(typ) >= len(typeSize) || typeSize[typ] == 0 {
			continue
		}
		if cnt > uint64(len(f.b)) {
			continue
		}
		size := int(cnt) * typeSize[typ]
		v := e[entry-inline : entry]
		if size > inline {
			var p uint64
			if f.big {
				p = f.order.Uint64(v)
			} else {
				p = uint64(f.order.Uint32(v))
			}
			if v = f.at(p, size); v == nil {
				continue
			}
		}
		if _, dup := d[tag]; !dup {
			d[tag] = field{typ, int(cnt), v[:size]}
		}
	}
	// Tolerate a missing link: single images are often cut short here.
	var next uint64
	link := f.at(off+uint64(countSize)+n*uint64(entry), inline)
	if link != nil {
		if f.big {
			next = f.order.Uint64(link)
		} else {
			next = uint64(f.order.Uint32(link))
		}
	}
	return d, next, nil
}

// uint returns element i of an integer field.
func (f *file) uint(v field, i int) uint64 {
	switch v.typ {
	case 1, 6, 7:
		return uint64(v.data[i])
	case 3, 8:
		return uint64(f.order.Uint16(v.data[2*i:]))
	case 4, 9, 13:
		return uint64(f.order.Uint32(v.data[4*i:]))
	case 16, 17, 18:
		return f.order.Uint64(v.data[8*i:])
	}
	return 0
}

// first returns the first element of tag, or def if it is absent.
func (f *file) first(d dir, tag uint16, def int) int {
	v, ok := d[tag]
	if !ok || v.n == 0 {
		return def
	}
	return int(min(f.uint(v, 0), math.MaxInt32))
}

func (f *file) rational(v field, i int) float64 {
	switch v.typ {
	case 5:
		a, b := f.order.Uint32(v.data[8*i:]), f.order.Uint32(v.data[8*i+4:])
		if b == 0 {
			return 0
		}
		return float64(a) / float64(b)
	case 11:
		return float64(math.Float32frombits(f.order.Uint32(v.data[4*i:])))
	}
	return float64(f.uint(v, i))
}

// Decode reads the first image of a TIFF file from r.
func Decode(r io.Reader) (image.Image, error) {
	data, release, err := input.ReadAll(r)
	if err != nil {
		return nil, err
	}
	defer release()
	return DecodeBytes(data)
}

// DecodeBytes decodes the first image of a TIFF file held in memory. The
// result does not alias data.
func DecodeBytes(data []byte) (image.Image, error) {
	f, off, err := open(data)
	if err != nil {
		return nil, err
	}
	d, _, err := f.dir(off)
	if err != nil {
		return nil, err
	}
	return f.decode(d)
}

// DecodeAll reads every image of a multi-page TIFF file.
func DecodeAll(r io.Reader) ([]image.Image, error) {
	data, release, err := input.ReadAll(r)
	if err != nil {
		return nil, err
	}
	defer release()
	f, off, err := open(data)
	if err != nil {
		return nil, err
	}
	var out []image.Image
	seen := map[uint64]bool{}
	for off != 0 && len(out) < maxDirectories && !seen[off] {
		seen[off] = true
		d, next, err := f.dir(off)
		if err != nil {
			return out, err
		}
		m, err := f.decode(d)
		if err != nil {
			return out, err
		}
		out = append(out, m)
		off = next
	}
	if len(out) == 0 {
		return nil, FormatError("no images")
	}
	return out, nil
}

// DecodeConfig returns the colour model and dimensions of the first image of a
// TIFF file.
func DecodeConfig(r io.Reader) (image.Config, error) {
	data, release, err := input.ReadAll(r)
	if err != nil {
		return image.Config{}, err
	}
	defer release()
	f, off, err := open(data)
	if err != nil {
		return image.Config{}, err
	}
	d, _, err := f.dir(off)
	if err != nil {
		return image.Config{}, err
	}
	l, err := f.layout(d)
	if err != nil {
		return image.Config{}, err
	}
	return image.Config{ColorModel: l.model(), Width: l.w, Height: l.h}, nil
}
