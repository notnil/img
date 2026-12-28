package flate

import (
	"encoding/binary"
	"math/bits"
	"sync"
	"unsafe"

	"github.com/notnil/img/internal/huff"
	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
)

// Level selects the effort spent on matching.
type Level int

const (
	Store   Level = iota // no compression
	Fast                 // single probe, greedy
	Default              // hash chains, lazy
	Best                 // long hash chains, near-optimal parsing
)

const (
	hashBits    = 15
	hashSize    = 1 << hashBits
	windowMask  = windowSize - 1
	blockTokens = 1 << 15
	// Large inputs are compressed in chunks of maxChunk bytes, small ones in
	// smaller chunks. Output depends on it, so it must not vary with
	// GOMAXPROCS.
	maxChunk = 512 << 10

	tokMatch = 1 << 31 // tokMatch | (len-3)<<16 | (dist-1); literals are bare
)

var (
	lenSym  [256]uint8 // len-3 -> symbol-257
	lenBase [29]uint16
	lenBits [29]uint8
	offSymT [512]uint8
	offBase [30]uint32
	offBits [30]uint8
)

func init() {
	for i := range 29 {
		lenBase[i] = uint16(litEntry0(i))
		lenBits[i] = lenExtra(i)
		for j := 0; j < 1<<lenBits[i] && int(lenBase[i])+j < 256; j++ {
			lenSym[int(lenBase[i])+j] = uint8(i)
		}
	}
	lenSym[255] = 28
	b := uint32(0)
	for i := range 30 {
		e := uint8(0)
		if i >= 4 {
			e = uint8(i/2 - 1)
		}
		offBase[i], offBits[i] = b, e
		for j := b; j < b+1<<e; j++ {
			if j < 256 {
				offSymT[j] = uint8(i)
			} else {
				offSymT[256+j>>7] = uint8(i)
			}
		}
		b += 1 << e
	}
}

func lenExtra(i int) uint8 {
	if i < 8 || i == 28 {
		return 0
	}
	return uint8(i/4 - 1)
}

func litEntry0(i int) int {
	if i == 28 {
		return 255
	}
	b := 0
	for j := range i {
		b += 1 << lenExtra(j)
	}
	return b
}

func offSym(d uint32) uint8 { // d = dist-1
	if d < 256 {
		return offSymT[d]
	}
	return offSymT[256+d>>7]
}

type compressor struct {
	dst     []byte
	bb      uint64
	bn      uint
	tokens  []uint32
	litFreq [288]uint32
	offFreq [32]uint32
	head    [hashSize]int32
	prev    [windowSize]int32
	head3   [1 << 12]int32
	cost    costs
	opt     *optimalState
}

var compressors = sync.Pool{New: func() any {
	return &compressor{tokens: make([]uint32, 0, blockTokens+8)}
}}

// Source gives access to the input of Stream. Read returns the bytes from lo to
// hi, after skip bytes that come before them, and is called from several
// goroutines. Done takes the slice back.
type Source interface {
	Read(lo, hi int) (p []byte, skip int)
	Done(p []byte)
}

type plain []byte

func (p plain) Read(lo, hi int) ([]byte, int) { return p[lo:hi], 0 }
func (p plain) Done([]byte)                   {}

// Stream compresses size bytes of src into one zlib stream. The input is split
// into chunks compressed on up to workers goroutines, each primed with the
// preceding window. emit gets the pieces of the output in order; they are only
// valid during the call.
func Stream(src Source, size int, level Level, workers int, emit func(p []byte, last bool) error) error {
	chunk := maxChunk
	if size < 4<<20 {
		chunk = maxChunk / 2
	}
	n := max(1, (size+chunk/2)/chunk)
	type part struct {
		out   []byte
		adler uint32
		size  int
	}
	parts := make([]part, n)
	sum := uint32(1)
	return par.Ordered(n, workers, func(i int) {
		lo, hi := i*chunk, (i+1)*chunk
		if i == n-1 {
			hi = size
		}
		start := max(0, lo-windowSize)
		data, skip := src.Read(start, hi)
		start = skip + lo - start
		buf := mem.Bytes.Get(hi - lo + (hi-lo)/256 + 1024)[:0] // enough for stored data
		if i == 0 {
			buf = append(buf, 0x78, [...]byte{Store: 0x01, Fast: 0x01, Default: 0x9c, Best: 0xda}[level])
		}
		buf = CompressChunk(buf, data, start, level, i == n-1)
		parts[i] = part{buf, Adler32(1, data[start:]), hi - lo}
		src.Done(data)
	}, func(i int) error {
		p := &parts[i]
		sum = adlerCombine(sum, p.adler, p.size)
		if i == n-1 {
			p.out = binary.BigEndian.AppendUint32(p.out, sum)
		}
		err := emit(p.out, i == n-1)
		mem.Bytes.Put(p.out)
		p.out = nil
		return err
	})
}

// Compress appends a complete zlib stream holding data to dst.
func Compress(dst, data []byte, level Level, workers int) []byte {
	Stream(plain(data), len(data), level, workers, func(p []byte, _ bool) error {
		dst = append(dst, p...)
		return nil
	})
	return dst
}

// CompressChunk appends raw DEFLATE blocks for data[start:] to dst, using
// data[:start] as history. Unless final is set the output ends with an empty
// stored block so that further chunks can follow on a byte boundary. When dst
// is too small it goes to mem.Bytes, so the caller must not use it again.
func CompressChunk(dst, data []byte, start int, level Level, final bool) []byte {
	if level == Store {
		return storeAll(dst, data[start:], final)
	}
	c := compressors.Get().(*compressor)
	c.dst, c.bb, c.bn = dst, 0, 0
	c.tokens = c.tokens[:0]
	clear(c.litFreq[:])
	clear(c.offFreq[:])
	// Keep positions within int32 and the window by rebasing the slice.
	if start > windowSize {
		data = data[start-windowSize:]
		start = windowSize
	}
	for i := range c.head {
		c.head[i] = -windowSize - 1
	}
	switch level {
	case Fast:
		c.greedy(data, start, final)
	case Default:
		c.lazy(data, start, final, 12, 258, 32)
	default:
		c.optimal(data, start, final)
	}
	if !final {
		c.reserve(16)
		c.put(0, 3)
		c.align()
		c.dst = append(c.dst, 0, 0, 0xff, 0xff)
	} else {
		c.reserve(16)
		c.align()
	}
	dst = c.dst
	c.dst = nil
	compressors.Put(c)
	return dst
}

func storeAll(dst, data []byte, final bool) []byte {
	for {
		n := min(len(data), 65535)
		last := final && n == len(data)
		f := byte(0)
		if last {
			f = 1
		}
		dst = append(dst, f, byte(n), byte(n>>8), ^byte(n), ^byte(n>>8))
		dst = append(dst, data[:n]...)
		data = data[n:]
		if len(data) == 0 {
			return dst
		}
	}
}

func (c *compressor) reserve(n int) {
	if cap(c.dst)-len(c.dst) < n+8 {
		grown := mem.Bytes.Get(2*cap(c.dst) + n + 8)[:len(c.dst)]
		copy(grown, c.dst)
		mem.Bytes.Put(c.dst)
		c.dst = grown
	}
}

// put appends up to 32 bits. reserve must have been called.
func (c *compressor) put(v uint32, n uint) {
	c.bb |= uint64(v) << c.bn
	c.bn += n
	for c.bn >= 8 {
		c.dst = append(c.dst, byte(c.bb))
		c.bb >>= 8
		c.bn -= 8
	}
}

func (c *compressor) align() {
	if c.bn > 0 {
		c.dst = append(c.dst, byte(c.bb))
		c.bb, c.bn = 0, 0
	}
}

func hash4(v uint32) uint32 { return v * 0x9E3779B1 >> (32 - hashBits) }
func hash3(v uint32) uint32 { return v << 8 * 0x9E3779B1 >> (32 - 12) }

func load32p(p unsafe.Pointer, i int) uint32 {
	return binary.LittleEndian.Uint32((*[4]byte)(unsafe.Add(p, i))[:])
}

// matchLen returns the length of the common prefix of data[a:] and data[b:],
// b > a, up to limit where b+limit <= len(data).
func matchLen(data []byte, a, b, limit int) int {
	p := unsafe.Pointer(unsafe.SliceData(data))
	n := 0
	for n+8 <= limit {
		if x := load64(p, a+n) ^ load64(p, b+n); x != 0 {
			return n + bits.TrailingZeros64(x)>>3
		}
		n += 8
	}
	for n < limit && data[a+n] == data[b+n] {
		n++
	}
	return n
}

func (c *compressor) greedy(data []byte, i int, final bool) {
	n := len(data)
	p := unsafe.Pointer(unsafe.SliceData(data))
	for j := max(0, i-windowSize); j < i && j+4 <= n; j += 3 {
		c.head[hash4(load32p(p, j))] = int32(j)
	}
	blockStart := i
	limit := n - 12
	tokens := c.tokens[:cap(c.tokens)]
	nt := 0
	misses := 0
	for i <= limit {
		if nt >= blockTokens-1 {
			c.tokens = tokens[:nt]
			c.flush(data[blockStart:i], false)
			blockStart, nt = i, 0
		}
		v := load32p(p, i)
		h := hash4(v)
		cand := int(c.head[h])
		c.head[h] = int32(i)
		if i-cand > windowSize || load32p(p, cand) != v {
			tokens[nt] = uint32(byte(v))
			c.litFreq[byte(v)]++
			nt++
			i++
			misses++
			if misses >= 32 {
				// Incompressible stretch: emit more literals per probe.
				k := min(misses>>5, 8, limit-i+1, blockTokens-nt)
				for ; k > 0; k-- {
					b := *(*byte)(unsafe.Add(p, i))
					tokens[nt] = uint32(b)
					c.litFreq[b]++
					nt++
					i++
				}
			}
			continue
		}
		misses = 0
		l := 4 + matchLen(data, cand+4, i+4, min(maxMatch-4, n-i-4))
		d := uint32(i - cand - 1)
		tokens[nt] = tokMatch | uint32(l-3)<<16 | d
		nt++
		c.litFreq[257+int(lenSym[l-3])]++
		c.offFreq[offSym(d)&31]++
		end := i + l
		if end <= limit {
			c.head[hash4(load32p(p, end-2))] = int32(end - 2)
			c.head[hash4(load32p(p, i+1))] = int32(i + 1)
		}
		i = end
	}
	for ; i < n; i++ {
		if nt >= blockTokens {
			c.tokens = tokens[:nt]
			c.flush(data[blockStart:i], false)
			blockStart, nt = i, 0
		}
		tokens[nt] = uint32(data[i])
		c.litFreq[data[i]]++
		nt++
	}
	c.tokens = tokens[:nt]
	c.flush(data[blockStart:], final)
}

func (c *compressor) insert(p unsafe.Pointer, i int) int {
	h := hash4(load32p(p, i))
	cand := int(c.head[h])
	c.prev[i&windowMask] = int32(cand)
	c.head[h] = int32(i)
	return cand
}

// search walks the hash chain from cand and returns the match with the highest
// gain over plain literals, in cost units, along with that gain.
func (c *compressor) search(data []byte, i, cand, depth, nice int) (best, dist, gain, left int) {
	p := unsafe.Pointer(unsafe.SliceData(data))
	limit := min(maxMatch, len(data)-i)
	low := max(0, i-windowSize)
	first := load32p(p, i)
	longest := 3
	tail := first
	for ; depth > 0 && cand >= low; depth-- {
		if load32p(p, cand+longest-3) == tail && load32p(p, cand) == first {
			l := 4 + matchLen(data, cand+4, i+4, limit-4)
			if l > longest {
				longest = l
				if g := c.cost.gain(data, i, l, i-cand); g > gain {
					best, dist, gain = l, i-cand, g
				}
				if l >= nice || l == limit {
					break
				}
				tail = load32p(p, i+longest-3)
			}
		}
		next := int(c.prev[cand&windowMask])
		if next >= cand {
			break
		}
		cand = next
	}
	return best, dist, gain, depth
}

func (c *compressor) lit(b byte) {
	c.tokens = append(c.tokens, uint32(b))
	c.litFreq[b]++
}

func (c *compressor) lazy(data []byte, i int, final bool, depth, nice, lazyLimit int) {
	n := len(data)
	p := unsafe.Pointer(unsafe.SliceData(data))
	for k := range c.head3 {
		c.head3[k] = -windowSize - 1
	}
	for j := max(0, i-windowSize); j < i && j+4 <= n; j++ {
		c.insert(p, j)
	}
	c.cost.estimate(data[i:min(n, i+blockTokens)])
	split := splitter{}
	blockStart := i
	limit := n - 8
	misses := 0
	// Data that matches is cheap to parse. The time saved goes to deeper
	// searches where a match ends.
	const maxExtra = 128
	credit := 0
	pl, pd, pg := 0, 0, 0 // match pending from the previous position
	for i <= limit {
		if pl == 0 && (len(c.tokens) >= blockTokens-2 || split.shouldEnd(len(c.tokens))) {
			c.flush(data[blockStart:i], false)
			blockStart = i
			split = splitter{}
		}
		cand := c.insert(p, i)
		l, d, g := 0, 0, 0
		if pl < lazyLimit {
			dep := depth
			if pl >= 8 || misses > 512 {
				dep >>= 2
			}
			extra := min(credit, maxExtra)
			var left int
			l, d, g, left = c.search(data, i, cand, dep+extra, nice)
			credit -= max(0, extra-left)
			if l == 0 && pl == 0 {
				v := load32p(p, i)
				h := hash3(v)
				q := int(c.head3[h])
				c.head3[h] = int32(i)
				if i-q <= windowSize && (load32p(p, q)^v)&0xffffff == 0 {
					if g = c.cost.gain(data, i, 3, i-q); g > 0 {
						l, d = 3, i-q
					}
				}
			}
		}
		if pl > 0 {
			if l > 0 && g > pg {
				// The deferred match loses: emit its first byte.
				c.lit(data[i-1])
				split.observe(uint32(data[i-1]))
				pl, pd, pg = l, d, g
				i++
				continue
			}
			c.emitMatch(pl, pd)
			split.observeMatch(pl)
			end := i - 1 + pl
			for j := i + 1; j < min(end, limit+1); j++ {
				c.insert(p, j)
			}
			i = end
			credit += pl / 4
			pl = 0
			misses = 0
			continue
		}
		if l == 0 {
			c.lit(data[i])
			split.observe(uint32(data[i]))
			i++
			misses++
			continue
		}
		if l >= nice {
			c.emitMatch(l, d)
			split.observeMatch(l)
			end := i + l
			for j := i + 1; j < min(end, limit+1); j++ {
				c.insert(p, j)
			}
			i = end
			credit += l / 4
			misses = 0
			continue
		}
		pl, pd, pg = l, d, g
		i++
	}
	if pl > 0 {
		c.emitMatch(pl, pd)
		i = i - 1 + pl
	}
	for ; i < n; i++ {
		if len(c.tokens) >= blockTokens {
			c.flush(data[blockStart:i], false)
			blockStart = i
		}
		c.lit(data[i])
	}
	c.flush(data[blockStart:], final)
}

func (c *compressor) emitMatch(l, d int) {
	c.tokens = append(c.tokens, tokMatch|uint32(l-3)<<16|uint32(d-1))
	c.litFreq[257+int(lenSym[l-3])]++
	c.offFreq[offSym(uint32(d-1))&31]++
}

// splitter decides when symbol statistics have drifted enough to pay for a
// new block header, following the observation scheme used by libdeflate.
type splitter struct {
	total, recent   [10]uint32
	nTotal, nRecent uint32
}

func (s *splitter) observe(lit uint32) {
	s.recent[(lit>>5&6)|(lit&1)]++
	s.nRecent++
}

func (s *splitter) observeMatch(l int) {
	k := 8
	if l >= 9 {
		k = 9
	}
	s.recent[k]++
	s.nRecent++
}

func (s *splitter) shouldEnd(tokens int) bool {
	if s.nRecent < 512 {
		return false
	}
	end := false
	if s.nTotal > 0 && tokens > 5000 {
		delta := uint64(0)
		for i := range s.total {
			e := uint64(s.total[i]) * uint64(s.nRecent)
			a := uint64(s.recent[i]) * uint64(s.nTotal)
			if e > a {
				delta += e - a
			} else {
				delta += a - e
			}
		}
		if delta+uint64(tokens/4096)*uint64(s.nTotal) >= uint64(s.nRecent)*200/512*uint64(s.nTotal) {
			end = true
		}
	}
	for i := range s.total {
		s.total[i] += s.recent[i]
		s.recent[i] = 0
	}
	s.nTotal += s.nRecent
	s.nRecent = 0
	return end
}

// flush writes the pending tokens, which cover raw, as one block using the
// cheapest of the three block types.
func (c *compressor) flush(raw []byte, final bool) {
	f := uint32(0)
	if final {
		f = 1
	}
	c.litFreq[256] = 1
	c.cost.update(&c.litFreq, &c.offFreq)
	var ll [288]uint8
	var ol [32]uint8
	huff.Lengths(c.litFreq[:286], ll[:286], 15)
	huff.Lengths(c.offFreq[:30], ol[:30], 15)
	// Decoders in the wild want two codes in each alphabet.
	padLengths(ll[:])
	padLengths(ol[:])

	nl := 286
	for nl > 257 && ll[nl-1] == 0 {
		nl--
	}
	no := 30
	for no > 1 && ol[no-1] == 0 {
		no--
	}
	// Run-length encode the code lengths.
	var all [320]uint8
	copy(all[:], ll[:nl])
	copy(all[nl:], ol[:no])
	seq := all[:nl+no]
	var rle [320]uint16 // symbol | extra<<8
	var clFreq [19]uint32
	nr := 0
	add := func(sym, extra int) {
		rle[nr] = uint16(sym | extra<<8)
		clFreq[sym]++
		nr++
	}
	for i := 0; i < len(seq); {
		v := seq[i]
		run := 1
		for i+run < len(seq) && seq[i+run] == v {
			run++
		}
		i += run
		if v == 0 {
			for run >= 11 {
				k := min(run, 138)
				add(18, k-11)
				run -= k
			}
			if run >= 3 {
				add(17, run-3)
				run = 0
			}
		} else {
			add(int(v), 0)
			run--
			for run >= 3 {
				k := min(run, 6)
				add(16, k-3)
				run -= k
			}
		}
		for ; run > 0; run-- {
			add(int(v), 0)
		}
	}
	var cl [19]uint8
	var cc [19]uint32
	huff.Lengths(clFreq[:], cl[:], 7)
	padLengths(cl[:])
	huff.Codes(cl[:], cc[:])
	nc := 19
	for nc > 4 && cl[codeOrder[nc-1]] == 0 {
		nc--
	}

	extra := 0
	for i, b := range lenBits {
		extra += int(b) * int(c.litFreq[257+i])
	}
	for i, b := range offBits {
		extra += int(b) * int(c.offFreq[i])
	}
	dyn := 3 + 14 + 3*nc + extra
	for s, fr := range clFreq {
		dyn += int(fr) * int(cl[s])
	}
	dyn += int(clFreq[16])*2 + int(clFreq[17])*3 + int(clFreq[18])*7
	fixed := 3 + extra
	for s, fr := range c.litFreq[:286] {
		dyn += int(fr) * int(ll[s])
		fixed += int(fr) * int(fixedLens[s])
	}
	for s, fr := range c.offFreq[:30] {
		dyn += int(fr) * int(ol[s])
		fixed += int(fr) * 5
	}
	stored := (len(raw)+5*(len(raw)/65535+1))*8 + 10

	best := min(dyn, fixed)
	if stored <= best {
		c.store(raw, final)
	} else {
		c.reserve(best/8 + 32 + 400)
		var lc [288]uint32
		var oc [32]uint32
		if fixed <= dyn {
			c.put(f|1<<1, 3)
			lc, oc = fixedCodes, fixedOffCodes
		} else {
			c.put(f|2<<1, 3)
			c.put(uint32(nl-257)|uint32(no-1)<<5|uint32(nc-4)<<10, 14)
			for _, o := range codeOrder[:nc] {
				c.put(uint32(cl[o]), 3)
			}
			for _, r := range rle[:nr] {
				s := r & 0xff
				c.put(cc[s]>>8, uint(cc[s]&0xff))
				switch s {
				case 16:
					c.put(uint32(r>>8), 2)
				case 17:
					c.put(uint32(r>>8), 3)
				case 18:
					c.put(uint32(r>>8), 7)
				}
			}
			huff.Codes(ll[:], lc[:])
			huff.Codes(ol[:], oc[:])
		}
		c.writeTokens(&lc, &oc)
	}
	c.tokens = c.tokens[:0]
	clear(c.litFreq[:])
	clear(c.offFreq[:])
}

func padLengths(l []uint8) {
	n, last := 0, 0
	for i, v := range l {
		if v != 0 {
			n++
			last = i
		}
	}
	switch n {
	case 0:
		l[0], l[1] = 1, 1
	case 1:
		if last == 0 {
			l[1] = 1
		} else {
			l[0] = 1
		}
		l[last] = 1
	}
}

var (
	fixedLens     [288]uint8
	fixedCodes    [288]uint32
	fixedOffCodes [32]uint32
)

func init() {
	for i := range fixedLens {
		switch {
		case i < 144:
			fixedLens[i] = 8
		case i < 256:
			fixedLens[i] = 9
		case i < 280:
			fixedLens[i] = 7
		default:
			fixedLens[i] = 8
		}
	}
	var o [32]uint8
	for i := range o {
		o[i] = 5
	}
	huff.Codes(fixedLens[:], fixedCodes[:])
	huff.Codes(o[:], fixedOffCodes[:])
}

func (c *compressor) store(raw []byte, final bool) {
	c.reserve(len(raw) + 8*(len(raw)/65535+2))
	for {
		n := min(len(raw), 65535)
		f := uint32(0)
		if final && n == len(raw) {
			f = 1
		}
		c.put(f, 3)
		c.align()
		c.dst = append(c.dst, byte(n), byte(n>>8), ^byte(n), ^byte(n>>8))
		c.dst = append(c.dst, raw[:n]...)
		raw = raw[n:]
		if len(raw) == 0 {
			return
		}
	}
}

func (c *compressor) writeTokens(lc *[288]uint32, oc *[32]uint32) {
	out := c.dst[len(c.dst):cap(c.dst)]
	p := unsafe.Pointer(unsafe.SliceData(out))
	w := 0
	bb, bn := c.bb, c.bn
	// Lengths combined with their extra bits.
	var lt [256]uint64
	for i := range lt {
		s := lenSym[i]
		e := lc[257+int(s)]
		n := e & 0xff
		lt[i] = uint64(e>>8|uint32(i-int(lenBase[s]))<<n)<<8 | uint64(n+uint32(lenBits[s]))
	}
	for _, t := range c.tokens {
		// flush guarantees cap; bn < 8 here.
		if t&tokMatch == 0 {
			e := lc[t&0xff]
			bb |= uint64(e>>8) << (bn & 63)
			bn += uint(e & 0xff)
		} else {
			e := lt[t>>16&0xff]
			bb |= e >> 8 << (bn & 63)
			bn += uint(e & 0xff)
			d := t & 0x7fff
			s := offSym(d) & 31
			o := oc[s]
			n := uint(o & 0xff)
			x := uint64(o>>8) | uint64(d-offBase[s%30])<<n
			bb |= x << (bn & 63)
			bn += n + uint(offBits[s%30])
		}
		*(*[8]byte)(unsafe.Add(p, w)) = le64(bb)
		w += int(bn >> 3)
		bb >>= bn &^ 7 & 63
		bn &= 7
	}
	e := lc[256]
	bb |= uint64(e>>8) << bn
	bn += uint(e & 0xff)
	*(*[8]byte)(unsafe.Add(p, w)) = le64(bb)
	w += int(bn >> 3)
	bb >>= bn &^ 7
	bn &= 7
	c.dst = c.dst[:len(c.dst)+w]
	c.bb, c.bn = bb, bn
}

func le64(v uint64) (b [8]byte) {
	binary.LittleEndian.PutUint64(b[:], v)
	return
}
