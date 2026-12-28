package jxl

import "encoding/binary"

// readICC reads the color profile that follows the headers.
func readICC(r *bitReader) []byte {
	n := r.u64()
	if n > 1<<28 || int(n) > 64*r.left()+1<<16 {
		fail("bad color profile")
	}
	s := newSymbols(readCode(r, 41, true), r, 0)
	var out []byte
	var b1, b2 uint8
	for i := range int(n) {
		context := 0
		if i > 128 {
			context = 1 + iccClass(b1) + 8*iccClassBefore(b2)
		}
		v := s.read(r, context)
		if v > 255 {
			fail("bad color profile")
		}
		if i&1023 == 0 {
			r.check()
		}
		out = append(out, uint8(v))
		b2, b1 = b1, uint8(v)
	}
	s.finish(r)
	return unpackICC(out)
}

func letter(b uint8) bool { return b|32 >= 'a' && b|32 <= 'z' }
func number(b uint8) bool { return b >= '0' && b <= '9' || b == '.' || b == ',' }

func iccClass(b uint8) int {
	switch {
	case letter(b):
		return 0
	case number(b):
		return 1
	case b <= 1:
		return 2 + int(b)
	case b < 16:
		return 4
	case b == 255:
		return 6
	case b > 240:
		return 5
	}
	return 7
}

func iccClassBefore(b uint8) int {
	switch {
	case letter(b):
		return 0
	case number(b):
		return 1
	case b < 16:
		return 2
	case b > 240:
		return 3
	}
	return 4
}

type iccReader struct{ p []byte }

func (r *iccReader) take(n uint64) []byte {
	if n > uint64(len(r.p)) {
		fail("bad color profile")
	}
	b := r.p[:n]
	r.p = r.p[n:]
	return b
}

func (r *iccReader) number() (v uint64) {
	for shift := 0; shift < 63; shift += 7 {
		b := r.take(1)[0]
		v |= uint64(b&127) << shift
		if b < 128 {
			break
		}
	}
	return v
}

const (
	iccTags  = "cprtwtpt" + "bkptrXYZgXYZbXYZkXYZrTRCgTRCbTRCkTRCchaddescchrmdmnddmddlumi"
	iccTypes = "XYZ desctextmlucparacurvsf32gbd "
)

// unpackICC undoes the prediction of a profile.
func unpackICC(in []byte) []byte {
	data := &iccReader{in}
	size := data.number()
	commands := &iccReader{}
	commands.p = data.take(data.number())
	if size > 1<<28 || size+65536 < uint64(len(in)) || size > uint64(len(in))*256+1<<16 {
		fail("bad color profile")
	}
	out := make([]byte, 0, size)
	for i, b := range data.take(min(size, 128)) {
		out = append(out, b+iccHeader(out, i, uint32(size)))
	}
	u32 := func(v uint32) { out = binary.BigEndian.AppendUint32(out, v) }
	if len(commands.p) == 0 {
		if len(out) != int(size) {
			fail("bad color profile")
		}
		return out
	}
	if n := commands.number(); n > 0 {
		n--
		if n > size/12 {
			fail("bad color profile")
		}
		u32(uint32(n))
		start, length := uint32(128+12*n), uint32(0)
		for len(commands.p) > 0 {
			c := commands.take(1)[0]
			code := int(c & 63)
			if code == 0 {
				break
			}
			var tag string
			switch {
			case code == 1:
				tag = string(data.take(4))
			case code == 2:
				tag = "rTRC"
			case code == 3:
				tag = "rXYZ"
			case code <= 20:
				tag = iccTags[(code-4)*4:][:4]
			default:
				fail("bad color profile")
			}
			if start += length; c&64 != 0 {
				start = uint32(commands.number())
			}
			if c&128 != 0 {
				length = uint32(commands.number())
			} else {
				switch tag {
				case "rXYZ", "gXYZ", "bXYZ", "kXYZ", "wtpt", "bkpt", "lumi":
					length = 20
				}
			}
			put := func(tag string, start uint32) {
				out = append(out, tag...)
				u32(start)
				u32(length)
			}
			put(tag, start)
			switch code {
			case 2:
				put("gTRC", start)
				put("bTRC", start)
			case 3:
				put("gXYZ", start+length)
				put("bXYZ", start+2*length)
			}
			if len(out) > int(size) {
				fail("bad color profile")
			}
		}
	}
	for len(commands.p) > 0 {
		switch c := commands.take(1)[0]; {
		case c == 1:
			out = append(out, data.take(commands.number())...)
		case c == 2 || c == 3:
			out = append(out, unshuffle(data.take(commands.number()), int(c-1)*2)...)
		case c == 4:
			out = iccPredict(out, commands, data)
		case c == 10:
			out = append(append(out, "XYZ \x00\x00\x00\x00"...), data.take(12)...)
		case c >= 16 && c < 24:
			out = append(append(out, iccTypes[(c-16)*4:][:4]...), 0, 0, 0, 0)
		default:
			fail("bad color profile")
		}
		if len(out) > int(size) {
			fail("bad color profile")
		}
	}
	if len(out) != int(size) {
		fail("bad color profile")
	}
	return out
}

// iccHeader predicts byte i of the header.
func iccHeader(p []byte, i int, size uint32) byte {
	switch {
	case i < 4:
		return byte(size >> (24 - 8*i))
	case i == 8:
		return 4
	case i >= 12 && i < 24:
		return "mntrRGB XYZ "[i-12]
	case i >= 36 && i < 40:
		return "acsp"[i-36]
	case i > 40 && i < 44:
		switch p[40] {
		case 'A':
			return "APPL"[i-40]
		case 'M':
			return "MSFT"[i-40]
		case 'S':
			if i > 41 && p[41] == 'G' {
				return "SGI "[i-40]
			} else if i > 41 && p[41] == 'U' {
				return "SUNW"[i-40]
			}
		}
	case i >= 68 && i < 80:
		return "\x00\x00\xf6\xd6\x00\x01\x00\x00\x00\x00\xd3\x2d"[i-68]
	case i >= 80 && i < 84:
		return p[i-76]
	}
	return 0
}

// unshuffle joins bytes that were sorted by their place in words.
func unshuffle(in []byte, width int) []byte {
	out := make([]byte, 0, len(in))
	rows := (len(in) + width - 1) / width
	for i := range rows {
		for k, at := 0, i; k < width && at < len(in); k++ {
			if len(out) < len(in) {
				out = append(out, in[at])
			}
			// The first planes are longer when the words do not fill up.
			at += rows
			if short := len(in) % width; short != 0 && k >= short {
				at--
			}
		}
	}
	return out
}

func iccPredict(out []byte, commands, data *iccReader) []byte {
	flags := commands.take(1)[0]
	width, order := int(flags&3)+1, int(flags>>2&3)
	stride := width
	if flags&16 != 0 {
		stride = int(min(commands.number(), 1<<28))
	}
	if width == 3 || order == 3 || stride < width || stride*4 >= len(out) {
		fail("bad color profile")
	}
	in := data.take(commands.number())
	if width > 1 {
		in = unshuffle(in, width)
	}
	for i := 0; i < len(in); i += width {
		base := len(out)
		var prev [3]uint32
		for k := range order + 1 {
			for _, b := range out[base-stride*(k+1):][:width] {
				prev[k] = prev[k]<<8 | uint32(b)
			}
		}
		p := prev[0]
		switch order {
		case 1:
			p = 2*prev[0] - prev[1]
		case 2:
			p = 3*(prev[0]-prev[1]) + prev[2]
		}
		for k := 0; k < width && i+k < len(in); k++ {
			out = append(out, in[i+k]+byte(p>>(8*(width-1-k))))
		}
	}
	return out
}
