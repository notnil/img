package png

import "encoding/binary"

func paeth(a, b, c int) byte {
	p := b - c
	q := a - c
	pa, pb, pc := p, q, p+q
	if pa < 0 {
		pa = -pa
	}
	if pb < 0 {
		pb = -pb
	}
	if pc < 0 {
		pc = -pc
	}
	if pa <= pb && pa <= pc {
		return byte(a)
	}
	if pb <= pc {
		return byte(b)
	}
	return byte(c)
}

// unfilterScalar reverses filter ft. dst may equal src; prev is the previous
// reconstructed row. All three have the same length.
func unfilterScalar(ft byte, dst, src, prev []byte, bpp int) {
	n := len(src)
	dst, prev = dst[:n], prev[:n]
	k := min(bpp, n)
	switch ft {
	case ftNone:
		copy(dst, src)
	case ftSub:
		copy(dst[:k], src)
		for i := k; i < n; i++ {
			dst[i] = src[i] + dst[i-k]
		}
	case ftUp:
		i := 0
		const lo7, hi1 = 0x7f7f7f7f7f7f7f7f, 0x8080808080808080
		for ; i+8 <= n; i += 8 {
			x := binary.LittleEndian.Uint64(src[i:])
			y := binary.LittleEndian.Uint64(prev[i:])
			binary.LittleEndian.PutUint64(dst[i:], (x&lo7+y&lo7)^(x^y)&hi1)
		}
		for ; i < n; i++ {
			dst[i] = src[i] + prev[i]
		}
	case ftAverage:
		for i := range k {
			dst[i] = src[i] + prev[i]/2
		}
		for i := k; i < n; i++ {
			dst[i] = src[i] + byte((int(dst[i-k])+int(prev[i]))/2)
		}
	case ftPaeth:
		for i := range k {
			dst[i] = src[i] + prev[i]
		}
		for i := k; i < n; i++ {
			dst[i] = src[i] + paeth(int(dst[i-k]), int(prev[i]), int(prev[i-k]))
		}
	}
}

// unfilterRGBScalar reverses filter ft on RGB src while expanding to RGBA in
// dst. prev is the previous RGBA row.
func unfilterRGBScalar(ft byte, dst, src, prev []byte) {
	n := len(src) / 3
	src, dst, prev = src[:3*n], dst[:4*n], prev[:4*n]
	switch ft {
	case ftNone:
		for i := range n {
			s, d := src[3*i:3*i+3], dst[4*i:4*i+4]
			d[0], d[1], d[2], d[3] = s[0], s[1], s[2], 0xff
		}
	case ftSub:
		var r, g, b byte
		for i := range n {
			s, d := src[3*i:3*i+3], dst[4*i:4*i+4]
			r, g, b = r+s[0], g+s[1], b+s[2]
			d[0], d[1], d[2], d[3] = r, g, b, 0xff
		}
	case ftUp:
		for i := range n {
			s, d, p := src[3*i:3*i+3], dst[4*i:4*i+4], prev[4*i:4*i+4]
			d[0], d[1], d[2], d[3] = s[0]+p[0], s[1]+p[1], s[2]+p[2], 0xff
		}
	case ftAverage:
		var r, g, b byte
		for i := range n {
			s, d, p := src[3*i:3*i+3], dst[4*i:4*i+4], prev[4*i:4*i+4]
			r = s[0] + byte((int(r)+int(p[0]))/2)
			g = s[1] + byte((int(g)+int(p[1]))/2)
			b = s[2] + byte((int(b)+int(p[2]))/2)
			d[0], d[1], d[2], d[3] = r, g, b, 0xff
		}
	case ftPaeth:
		var r, g, b, cr, cg, cb int
		for i := range n {
			s, d, p := src[3*i:3*i+3], dst[4*i:4*i+4], prev[4*i:4*i+4]
			br, bg, bb := int(p[0]), int(p[1]), int(p[2])
			r = int(s[0] + paeth(r, br, cr))
			g = int(s[1] + paeth(g, bg, cg))
			b = int(s[2] + paeth(b, bb, cb))
			cr, cg, cb = br, bg, bb
			d[0], d[1], d[2], d[3] = byte(r), byte(g), byte(b), 0xff
		}
	}
}

func abs8(v byte) int {
	if v < 128 {
		return int(v)
	}
	return 256 - int(v)
}

// filterScalar applies filter ft to cur[from:] and returns the sum of the
// residuals' magnitudes. from is 0 or a multiple of nothing in particular;
// bytes before it have been handled by the caller.
func filterScalar(ft byte, dst, cur, prev []byte, bpp, from int) int {
	n := len(cur)
	dst, prev = dst[:n], prev[:n]
	sum := 0
	for i := from; i < n; i++ {
		var a, c byte
		if i >= bpp {
			a, c = cur[i-bpp], prev[i-bpp]
		}
		v := cur[i]
		switch ft {
		case ftSub:
			v -= a
		case ftUp:
			v -= prev[i]
		case ftAverage:
			v -= byte((int(a) + int(prev[i])) / 2)
		case ftPaeth:
			v -= paeth(int(a), int(prev[i]), int(c))
		}
		dst[i] = v
		sum += abs8(v)
	}
	return sum
}
