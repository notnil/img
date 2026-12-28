package webp

import (
	"encoding/binary"
	"image"
	"io"
	"math/bits"
	"sync"

	"github.com/notnil/img/internal/par"
	"github.com/notnil/img/internal/pix"
)

const (
	transPredictor = iota
	transColor
	transGreen
	transPalette
)

const (
	numLiteral = 256
	numLength  = 24
	numDist    = 40
	tableBits  = 8
	root       = 1 << tableBits
	maxCodeLen = 15
	// From this many pixels on, the inverse transforms run beside entropy
	// decoding.
	pipelineMin = 200_000
)

type transform struct {
	kind int
	bits int // log2 of the tile size, or of the pixels bundled per word
	w    int // image width before the transform was applied
	data []uint32
}

// A table entry holds the symbol in the high half and the code length in the
// low byte. In the root table a length above tableBits points to a second
// table: the symbol is its offset and the length tableBits plus its width.
type huffTable []uint32

type group struct {
	t       [5]huffTable // green, red, blue, alpha, distance
	literal uint32       // red, blue and alpha when they take no bits
	trivial bool
	solid   bool // the green code takes no bits either and is a literal
}

type llDecoder struct {
	bitReader
	w, h   int
	trans  []transform
	tables []uint32 // arena for Huffman tables
	argb   []uint32 // pixels before the palette is applied
	above  []uint32 // see predictRows
}

var argbPool sync.Pool

func getARGB(n int) []uint32 {
	if v, _ := argbPool.Get().(*[]uint32); v != nil && cap(*v) >= n {
		return (*v)[:n]
	}
	return make([]uint32, n)
}

func putARGB(p []uint32) {
	if cap(p) <= 16<<20 {
		argbPool.Put(&p)
	}
}

func losslessHeader(b []byte) (w, h int, alpha bool, err error) {
	if len(b) < 5 {
		return 0, 0, false, io.ErrUnexpectedEOF
	}
	if b[0] != 0x2F || b[4]>>5 != 0 {
		return 0, 0, false, FormatError("bad lossless signature")
	}
	v := uint32(b[1]) | uint32(b[2])<<8 | uint32(b[3])<<16 | uint32(b[4])<<24
	return int(v&0x3FFF) + 1, int(v>>14&0x3FFF) + 1, v>>28&1 == 1, nil
}

func decodeLossless(b []byte) (image.Image, error) {
	w, h, _, err := losslessHeader(b)
	if err != nil {
		return nil, err
	}
	// A tile of constant colour costs no bits, so the size of the file says
	// little about that of the image; only guard against absurd claims.
	if w*h > 1<<26 && len(b) < w*h>>16 {
		return nil, FormatError("image too large for the file")
	}
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	out := pix.Words(m.Pix)
	d := &llDecoder{bitReader: bitReader{src: b, p: 5}, w: w, h: h}
	if err := d.decode(out); err != nil {
		return nil, err
	}
	workers := 0
	if w*h < 1<<18 {
		workers = 1
	}
	par.Rows(h, 1+(1<<17)/w, workers, func(lo, hi int) {
		pix.FromARGB(m.Pix[4*lo*w:4*hi*w], out[lo*w:hi*w])
	})
	return m, nil
}

// decodeARGB decodes a lossless image without a header.
func decodeARGB(b []byte, w, h, skip int) ([]uint32, func(), error) {
	out := getARGB(w * h)
	d := &llDecoder{bitReader: bitReader{src: b, p: skip}, w: w, h: h}
	if err := d.decode(out); err != nil {
		putARGB(out)
		return nil, nil, err
	}
	return out, func() { putARGB(out) }, nil
}

func (d *llDecoder) decode(out []uint32) error {
	w := d.w
	seen := 0
	for d.read(1) == 1 {
		t := transform{kind: d.read(2), w: w}
		if seen>>t.kind&1 == 1 {
			return FormatError("repeated transform")
		}
		seen |= 1 << t.kind
		switch t.kind {
		case transPredictor, transColor:
			t.bits = d.read(3) + 2
			tw, th := subSize(w, t.bits), subSize(d.h, t.bits)
			t.data = make([]uint32, tw*th)
			if err := d.image(t.data, tw, th, false, nil); err != nil {
				return err
			}
		case transPalette:
			n := d.read(8) + 1
			// Pad so that every index that fits in a pixel can be looked up.
			t.data = make([]uint32, 256)
			if err := d.image(t.data[:n], n, 1, false, nil); err != nil {
				return err
			}
			for i := 1; i < n; i++ {
				t.data[i] = addPixels(t.data[i], t.data[i-1])
			}
			switch {
			case n <= 2:
				t.bits = 3
			case n <= 4:
				t.bits = 2
			case n <= 16:
				t.bits = 1
			}
			w = subSize(w, t.bits)
		}
		d.trans = append(d.trans, t)
	}
	if len(d.trans) == 0 {
		return d.image(out, w, d.h, true, nil)
	}
	raw := getARGB(w * d.h)
	defer putARGB(raw)
	if d.w*d.h < pipelineMin || par.Workers(0) == 1 {
		done := 0
		return d.image(raw, w, d.h, true, func(rows int) {
			d.inverseAlone(out, raw, w, done, rows)
			d.inverseRest(out, raw, w, done, rows)
			done = rows
		})
	}
	// The transforms that treat every pixel alone get a goroutine of their own,
	// ahead of the one for the rest.
	decoded, alone := newRowQueue(d.h), newRowQueue(d.h)
	finished := make(chan struct{})
	go func() {
		decoded.each(func(lo, hi int) {
			d.inverseAlone(out, raw, w, lo, hi)
			alone.rows <- hi
		})
		close(alone.rows)
	}()
	go func() {
		alone.each(func(lo, hi int) { d.inverseRest(out, raw, w, lo, hi) })
		close(finished)
	}()
	err := d.image(raw, w, d.h, true, func(rows int) { decoded.rows <- rows })
	close(decoded.rows)
	<-finished
	return err
}

// A rowQueue tells how many rows are done.
type rowQueue struct{ rows chan int }

func newRowQueue(h int) rowQueue { return rowQueue{make(chan int, h+1)} }

// each calls fn with new rows until the queue is closed, with as many at once
// as there are.
func (q rowQueue) each(fn func(lo, hi int)) {
	done := 0
	for rows := range q.rows {
		for more := true; more; {
			select {
			case r, ok := <-q.rows:
				if more = ok; ok {
					rows = r
				}
			default:
				more = false
			}
		}
		if rows > done {
			fn(done, rows)
			done = rows
		}
	}
}

func subSize(n, bits int) int { return (n + 1<<bits - 1) >> bits }

// codeOrder is the order in which the lengths of the code length code come.
var codeOrder = [19]byte{17, 18, 0, 1, 2, 3, 4, 5, 16, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}

// huffman reads one prefix code for an alphabet of n symbols.
func (d *llDecoder) huffman(n int, lens []uint8) (huffTable, error) {
	lens = lens[:n]
	clear(lens)
	if d.read(1) == 1 {
		two := d.read(1)
		first := d.read(1 + 7*d.read(1))
		if first >= n {
			return nil, FormatError("bad symbol")
		}
		lens[first] = 1
		if two == 1 {
			second := d.read(8)
			if second >= n {
				return nil, FormatError("bad symbol")
			}
			lens[second] = 1
		}
		return d.build(lens)
	}
	var cl [19]uint8
	for _, i := range codeOrder[:d.read(4)+4] {
		cl[i] = uint8(d.read(3))
	}
	ct, err := d.build(cl[:])
	if err != nil {
		return nil, err
	}
	limit := n
	if d.read(1) == 1 {
		limit = 2 + d.read(2+2*d.read(3))
		if limit > n {
			return nil, FormatError("bad code length count")
		}
	}
	prev := uint8(8)
	for i := 0; i < n && limit > 0; limit-- {
		d.fill()
		e := ct[d.bb&(1<<tableBits-1)]
		d.bb >>= e & 0xFF
		d.bn -= int(e & 0xFF)
		s := uint8(e >> 16)
		if s < 16 {
			lens[i] = s
			i++
			if s != 0 {
				prev = s
			}
			continue
		}
		v, rep := uint8(0), 0
		switch s {
		case 16:
			v, rep = prev, 3+d.read(2)
		case 17:
			rep = 3 + d.read(3)
		default:
			rep = 11 + d.read(7)
		}
		if i+rep > n {
			return nil, FormatError("bad code length run")
		}
		if v != 0 {
			for k := range rep {
				lens[i+k] = v
			}
		}
		i += rep
	}
	if d.over {
		return nil, io.ErrUnexpectedEOF
	}
	return d.build(lens)
}

// build makes the lookup table for a set of code lengths.
func (d *llDecoder) build(lens []uint8) (huffTable, error) {
	var count [maxCodeLen + 1]int
	last := 0
	for i, l := range lens {
		if l > maxCodeLen {
			return nil, FormatError("bad code length")
		}
		count[l]++
		if l != 0 {
			last = i
		}
	}
	used := len(lens) - count[0]
	if used == 0 {
		return nil, FormatError("empty prefix code")
	}
	alloc := func(n int) []uint32 {
		if cap(d.tables)-len(d.tables) < n {
			d.tables = make([]uint32, 0, max(n, 64<<10))
		}
		d.tables = d.tables[:len(d.tables)+n]
		return d.tables[len(d.tables)-n : len(d.tables) : len(d.tables)]
	}
	if used == 1 {
		// A lone symbol takes no bits whatever its length.
		t := alloc(root)
		for i := range t {
			t[i] = uint32(last) << 16
		}
		return t, nil
	}
	// The code must be complete.
	left := 1
	for l := 1; l <= maxCodeLen; l++ {
		left = left<<1 - count[l]
		if left < 0 {
			return nil, FormatError("oversubscribed prefix code")
		}
	}
	if left != 0 {
		return nil, FormatError("incomplete prefix code")
	}
	var offs [maxCodeLen + 2]int
	for l := 1; l <= maxCodeLen; l++ {
		offs[l+1] = offs[l] + count[l]
	}
	var sorted [numLiteral + numLength + 1<<11]uint16
	next := offs
	for s, l := range lens {
		if l != 0 {
			sorted[next[l]] = uint16(s)
			next[l]++
		}
	}
	// Size the second-level tables first: every group of codes sharing the
	// same root bits gets a table as wide as its longest code.
	size := root
	{
		code := 0
		rem := count
		for l := 1; l <= maxCodeLen; l++ {
			code <<= 1
			if l <= tableBits {
				code += rem[l]
				continue
			}
			for rem[l] > 0 {
				w := subWidth(&rem, l)
				size += 1 << w
				// Consume the codes below this root entry.
				space := 1 << w
				for k := l; k <= maxCodeLen && space > 0; k++ {
					take := min(rem[k], space>>(w-(k-tableBits)))
					rem[k] -= take
					space -= take << (w - (k - tableBits))
				}
			}
		}
	}
	t := alloc(size)
	code, k := uint32(0), 0
	sub, subBits, prefix := root, 0, uint32(1<<31)
	rem := count
	end := root
	for l := 1; l <= maxCodeLen; l++ {
		for range count[l] {
			e := uint32(sorted[k]) << 16
			k++
			rev := bits.Reverse32(code) >> (32 - l)
			if l <= tableBits {
				e |= uint32(l)
				for i := rev; i < root; i += 1 << l {
					t[i] = e
				}
			} else {
				if p := rev & (root - 1); p != prefix {
					prefix = p
					sub = end
					subBits = subWidth(&rem, l)
					end += 1 << subBits
					t[p] = uint32(sub)<<16 | uint32(tableBits+subBits)
				}
				e |= uint32(l - tableBits)
				for i := rev >> tableBits; i < 1<<subBits; i += 1 << (l - tableBits) {
					t[uint32(sub)+i] = e
				}
			}
			rem[l]--
			code++
		}
		code <<= 1
	}
	return t, nil
}

// subWidth returns the width of the second-level table that starts with a
// code of length l, given how many codes of each length are left.
func subWidth(rem *[maxCodeLen + 1]int, l int) int {
	left := 1 << (l - tableBits)
	for l < maxCodeLen {
		left -= rem[l]
		if left <= 0 {
			break
		}
		l++
		left <<= 1
	}
	return l - tableBits
}

func (r *bitReader) symbol(t huffTable) uint32 {
	e := t[r.bb&(1<<tableBits-1)]
	n := e & 0xFF
	if n > tableBits {
		r.bb >>= tableBits
		r.bn -= tableBits
		e = t[uint64(e>>16)+r.bb&(1<<(n-tableBits)-1)]
		n = e & 0xFF
	}
	r.bb >>= n
	r.bn -= int(n)
	return e >> 16
}

// planeCodes maps short distance codes to offsets, x + y*width.
var planeCodes = [120]struct{ x, y int8 }{
	{0, 1}, {1, 0}, {1, 1}, {-1, 1}, {0, 2}, {2, 0}, {1, 2}, {-1, 2},
	{2, 1}, {-2, 1}, {2, 2}, {-2, 2}, {0, 3}, {3, 0}, {1, 3}, {-1, 3},
	{3, 1}, {-3, 1}, {2, 3}, {-2, 3}, {3, 2}, {-3, 2}, {0, 4}, {4, 0},
	{1, 4}, {-1, 4}, {4, 1}, {-4, 1}, {3, 3}, {-3, 3}, {2, 4}, {-2, 4},
	{4, 2}, {-4, 2}, {0, 5}, {3, 4}, {-3, 4}, {4, 3}, {-4, 3}, {5, 0},
	{1, 5}, {-1, 5}, {5, 1}, {-5, 1}, {2, 5}, {-2, 5}, {5, 2}, {-5, 2},
	{4, 4}, {-4, 4}, {3, 5}, {-3, 5}, {5, 3}, {-5, 3}, {0, 6}, {6, 0},
	{1, 6}, {-1, 6}, {6, 1}, {-6, 1}, {2, 6}, {-2, 6}, {6, 2}, {-6, 2},
	{4, 5}, {-4, 5}, {5, 4}, {-5, 4}, {3, 6}, {-3, 6}, {6, 3}, {-6, 3},
	{0, 7}, {7, 0}, {1, 7}, {-1, 7}, {5, 5}, {-5, 5}, {7, 1}, {-7, 1},
	{4, 6}, {-4, 6}, {6, 4}, {-6, 4}, {2, 7}, {-2, 7}, {7, 2}, {-7, 2},
	{3, 7}, {-3, 7}, {7, 3}, {-7, 3}, {5, 6}, {-5, 6}, {6, 5}, {-6, 5},
	{8, 0}, {4, 7}, {-4, 7}, {7, 4}, {-7, 4}, {8, 1}, {8, 2}, {6, 6},
	{-6, 6}, {8, 3}, {5, 7}, {-5, 7}, {7, 5}, {-7, 5}, {8, 4}, {6, 7},
	{-6, 7}, {7, 6}, {-7, 6}, {8, 5}, {7, 7}, {-7, 7}, {8, 6}, {8, 7},
}

func planeDistance(code, w int) int {
	if code > len(planeCodes) {
		return code - len(planeCodes)
	}
	p := planeCodes[code-1]
	return max(1, int(p.x)+int(p.y)*w)
}

const cacheMul = 0x1E35A7BD

// image decodes an entropy coded image of w by h pixels into out. progress,
// if not nil, is told how many rows are complete.
func (d *llDecoder) image(out []uint32, w, h int, top bool, progress func(rows int)) error {
	cacheBits := 0
	if d.read(1) == 1 {
		cacheBits = d.read(4)
		if cacheBits < 1 || cacheBits > 11 {
			return FormatError("bad colour cache size")
		}
	}
	nGroups := 1
	var tiles []uint32
	tileBits, tilesW := 31, 0
	var remap map[uint32]int
	if top && d.read(1) == 1 {
		tileBits = d.read(3) + 2
		tilesW = subSize(w, tileBits)
		th := subSize(h, tileBits)
		tiles = make([]uint32, tilesW*th)
		if err := d.image(tiles, tilesW, th, false, nil); err != nil {
			return err
		}
		for i, v := range tiles {
			tiles[i] = v >> 8 & 0xFFFF
			nGroups = max(nGroups, int(tiles[i])+1)
		}
		if nGroups > 1000 || nGroups > len(tiles) {
			// Only keep the groups that are used.
			remap = make(map[uint32]int)
			for i, v := range tiles {
				k, ok := remap[v]
				if !ok {
					k = len(remap)
					remap[v] = k
				}
				tiles[i] = uint32(k)
			}
		}
	}
	keep := nGroups
	if remap != nil {
		keep = len(remap)
	}
	groups := make([]group, keep)
	lens := make([]uint8, numLiteral+numLength+1<<11)
	cacheLen := 0
	if cacheBits > 0 {
		cacheLen = 1 << cacheBits
	}
	if d.tables == nil {
		d.tables = make([]uint32, 0, min(keep*5*300, 1<<20))
	}
	for i := range nGroups {
		mark := d.tables
		var g group
		for k, n := range [5]int{numLiteral + numLength + cacheLen, numLiteral, numLiteral, numLiteral, numDist} {
			t, err := d.huffman(n, lens)
			if err != nil {
				return err
			}
			g.t[k] = t
		}
		if d.over {
			return io.ErrUnexpectedEOF
		}
		r, b, a := g.t[1][0], g.t[2][0], g.t[3][0]
		if (r|b|a)&0xFF == 0 {
			g.trivial = true
			g.literal = r&0xFF0000 | b>>16 | a>>16<<24
			if e := g.t[0][0]; e&0xFF == 0 && e>>16 < numLiteral {
				g.solid = true
				g.literal |= e >> 16 << 8
			}
		}
		if remap == nil {
			groups[i] = g
		} else if k, ok := remap[uint32(i)]; ok {
			groups[k] = g
		} else {
			d.tables = mark
		}
	}

	var cache []uint32
	cacheShift := uint(32 - cacheBits)
	if cacheBits > 0 {
		cache = make([]uint32, cacheLen)
	}
	cached := 0 // pixels already entered in the cache
	total := w * h
	pos, x, y := 0, 0, 0
	mask := 1<<tileBits - 1
	reported := 0
	r := d.bitReader
	g := &groups[0]
	for pos < total {
		jumped := false
		if x&mask == 0 && tiles != nil {
			g = &groups[tiles[y>>tileBits*tilesW+x>>tileBits]]
		}
		if g.solid {
			n := w - x
			if tiles != nil {
				n = min(n, 1<<tileBits-x&mask)
			}
			run := out[pos : pos+n]
			for i := range run {
				run[i] = g.literal
			}
			pos += n
			x += n
		} else {
			// Runs of literals are decoded with the reader's state in local
			// variables, up to the end of the row or tile.
			stop := pos + w - x
			if tiles != nil {
				stop = min(stop, pos+1<<tileBits-x&mask)
			}
			bb, bn, p, start := r.bb, r.bn, r.p, pos
			src := r.src
			green, red, blue, alpha := (*[root]uint32)(g.t[0]), (*[root]uint32)(g.t[1]), (*[root]uint32)(g.t[2]), (*[root]uint32)(g.t[3])
			s := uint32(0)
			for pos < stop && p+16 <= len(src) {
				bb |= binary.LittleEndian.Uint64(src[p:]) << (bn & 63)
				p += (63 - bn) >> 3
				bn |= 56
				e := green[bb&(root-1)]
				n := e & 0xFF
				if n > tableBits {
					bb >>= tableBits
					bn -= tableBits
					e = g.t[0][uint64(e>>16)+bb&(1<<(n-tableBits)-1)]
					n = e & 0xFF
				}
				bb >>= n & 63
				bn -= int(n)
				if e >= numLiteral<<16 {
					s = e >> 16
					break
				}
				if g.trivial {
					out[pos] = g.literal | e>>8&0xFF00
					pos++
					continue
				}
				if bn < 3*maxCodeLen {
					bb |= binary.LittleEndian.Uint64(src[p:]) << (bn & 63)
					p += (63 - bn) >> 3
					bn |= 56
				}
				v := e >> 8 & 0xFF00
				e = red[bb&(root-1)]
				if n = e & 0xFF; n > tableBits {
					bb >>= tableBits
					bn -= tableBits
					e = g.t[1][uint64(e>>16)+bb&(1<<(n-tableBits)-1)]
					n = e & 0xFF
				}
				bb >>= n & 63
				bn -= int(n)
				v |= e &^ 0xFFFF
				e = blue[bb&(root-1)]
				if n = e & 0xFF; n > tableBits {
					bb >>= tableBits
					bn -= tableBits
					e = g.t[2][uint64(e>>16)+bb&(1<<(n-tableBits)-1)]
					n = e & 0xFF
				}
				bb >>= n & 63
				bn -= int(n)
				v |= e >> 16
				e = alpha[bb&(root-1)]
				if n = e & 0xFF; n > tableBits {
					bb >>= tableBits
					bn -= tableBits
					e = g.t[3][uint64(e>>16)+bb&(1<<(n-tableBits)-1)]
					n = e & 0xFF
				}
				bb >>= n & 63
				bn -= int(n)
				out[pos] = v | e>>16<<24
				pos++
			}
			r.bb, r.bn, r.p = bb, bn, p
			x += pos - start
			if s == 0 {
				if pos >= stop {
					goto next
				}
				// Near the end of the input.
				r.fill()
				s = r.symbol(g.t[0])
			}
			switch {
			case s < numLiteral:
				if g.trivial {
					out[pos] = g.literal | s<<8
				} else {
					if r.bn < 3*maxCodeLen {
						r.fill()
					}
					red := r.symbol(g.t[1])
					blue := r.symbol(g.t[2])
					alpha := r.symbol(g.t[3])
					out[pos] = alpha<<24 | red<<16 | s<<8 | blue
				}
				pos++
				x++
			case s < numLiteral+numLength:
				n := r.extended(int(s) - numLiteral)
				r.fill()
				ds := r.symbol(g.t[4])
				r.fill()
				dist := planeDistance(r.extended(int(ds)), w)
				if dist > pos || n > total-pos {
					if r.over {
						return io.ErrUnexpectedEOF
					}
					return FormatError("bad back reference")
				}
				copyPixels(out, pos, dist, n)
				pos += n
				x += n
				jumped = true
			default:
				for ; cached < pos; cached++ {
					v := out[cached]
					cache[v*cacheMul>>cacheShift] = v
				}
				i := int(s) - numLiteral - numLength
				if i >= len(cache) {
					return FormatError("bad colour cache index")
				}
				out[pos] = cache[i]
				pos++
				x++
			}
		}
	next:
		if x >= w {
			for x >= w {
				x -= w
				y++
			}
			if r.over {
				return io.ErrUnexpectedEOF
			}
			if cacheBits > 0 {
				// Keep the backlog short and in the CPU cache.
				for ; cached < pos; cached++ {
					v := out[cached]
					cache[v*cacheMul>>cacheShift] = v
				}
			}
			if progress != nil && y-reported >= 16 {
				progress(y)
				reported = y
			}
		}
		if jumped && tiles != nil && pos < total {
			g = &groups[tiles[y>>tileBits*tilesW+x>>tileBits]]
		}
	}
	d.bitReader = r
	if r.p*8-r.bn > len(r.src)*8 {
		return io.ErrUnexpectedEOF
	}
	if progress != nil && reported < h {
		progress(h)
	}
	return nil
}

// extended reads the extra bits of a length or distance symbol.
func (r *bitReader) extended(s int) int {
	if s < 4 {
		return s + 1
	}
	n := (s - 2) >> 1
	return (2+s&1)<<n + r.read(n) + 1
}

func copyPixels(out []uint32, pos, dist, n int) {
	dst, src := out[pos:pos+n], out[pos-dist:pos+n-dist]
	switch {
	case n <= 16 || dist < 8 && dist != 1 && n < 64:
		for i := range dst {
			dst[i] = src[i]
		}
	case dist >= n:
		copy(dst, src)
	case dist == 1:
		v := src[0]
		for i := range dst {
			dst[i] = v
		}
	default:
		// Each round doubles the length of the repeated part.
		k := copy(dst, src[:dist])
		for k < n {
			k += copy(dst[k:], dst[:k])
		}
	}
}
