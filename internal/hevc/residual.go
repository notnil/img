package hevc

import "math/bits"

// residual describes the block of coefficients being decoded.
type residual struct {
	lg         int
	skip       bool // no transform
	maxX, maxY int  // extent of the coefficients
}

// sigCtx4 are the contexts of a 4x4 block by scan type and position in scan
// order.
var sigCtx4 = func() (t [3][16]uint8) {
	raster := [16]uint8{0, 1, 4, 5, 2, 3, 4, 5, 6, 6, 8, 8, 7, 7, 8, 8}
	for scan := range t {
		for i, pos := range scans[scan][2] {
			t[scan][i] = raster[pos>>2|pos&3]
		}
	}
	return t
}()

var noOffsets [16]uint8

// sigCtxAt are the significance contexts by scan type, flags of the
// neighbouring groups and position in scan order.
var sigCtxAt = func() (t [3][4][16]uint8) {
	for scan := range t {
		for flags := range 4 {
			for i, pos := range scans[scan][2] {
				x, y := int(pos&15), int(pos>>4)
				v := 0
				switch flags {
				case 0:
					v = max(0, 2-(x+y+1)/2)
				case 1:
					v = max(0, 2-y)
				case 2:
					v = max(0, 2-x)
				default:
					v = 2
				}
				t[scan][flags][i] = uint8(v)
			}
		}
	}
	return t
}()

func (d *arith) lastPrefix(base, lg, c int) int {
	offset, shift := 15, lg-2
	if c == 0 {
		offset, shift = 3*(lg-2)+(lg-1)>>2, (lg+1)>>2
	}
	n := 0
	for n < 2*lg-1 && d.bin(base+offset+n>>shift) != 0 {
		n++
	}
	return n
}

func (d *arith) lastSuffix(prefix int) int {
	if prefix < 4 {
		return prefix
	}
	n := prefix>>1 - 1
	return (2+prefix&1)<<n + int(d.bypassBits(n))
}

// remaining reads the part of a level that the flags do not cover. A wide
// range limits the length of the prefix.
func (d *arith) remaining(rice, wide int) int {
	v := d.peek(16)
	n := bits.LeadingZeros16(^uint16(v)) // ones in front
	suffix := rice
	if n > 3 {
		suffix += n - 3
	}
	if all := n + 1 + suffix; all <= 16 {
		v >>= uint(16-all) & 31
		d.skip(all, v)
		low := int(v & (1<<(uint(suffix)&31) - 1))
		if n < 4 {
			return n<<rice + low
		}
		return (1<<(n-3)+2)<<rice + low
	}
	limit := 32
	if wide > 0 {
		limit -= wide
	}
	n = 0
	for n < limit && d.bypass() != 0 {
		n++
	}
	k := n - 3
	switch {
	case n < 4:
		return n<<rice + int(d.bypassBits(rice))
	case wide > 0 && n == limit:
		return (1<<k+2)<<rice + int(d.bypassBits(wide))
	}
	return (1<<k+2)<<rice + int(d.bypassBits(k+rice))
}

// scale turns levels into coefficients.
type scale struct {
	matrix     []uint8 // nil when flat
	mul, round int64
	shift      uint
	lo, hi     int64
}

func (s *scale) level(v, at int) int32 {
	m := s.mul
	if s.matrix != nil {
		m *= int64(s.matrix[at])
	}
	return int32(min(max((int64(v)*m+s.round)>>s.shift, s.lo), s.hi))
}

// quantizer returns the quantization parameter of component c, offset for the
// bit depth.
func (w *worker) quantizer(c int) int {
	if c == 0 {
		return w.lumaQP + 6*(w.depthY-8)
	}
	off := 6 * (w.depthC - 8)
	q := min(max(w.lumaQP+w.seg.qpOffset[c]+w.adj[c], -off), 57)
	return chromaQuantizer(q, w.arrayType()) + off
}

func chromaQuantizer(q, kind int) int {
	switch {
	case kind != 1:
		return min(q, 51)
	case q < 30:
		return q
	case q > 43:
		return q - 6
	}
	return chromaQP[q-30]
}

// readCoefs decodes a block of coefficients into w.coefs, which is zero before.
func (w *worker) readCoefs(lg, c, mode int) bool {
	s, p := w.sps, w.pps
	b := &w.block
	*b = residual{lg: lg}
	if p.transformSkip && !w.bypassed && lg <= p.maxSkip {
		b.skip = w.bin(ctxSkipTx+min(c, 1)) != 0
	}
	depth := s.depthY
	if c > 0 {
		depth = s.depthC
	}
	wide := 0
	var sc scale
	if w.bypassed {
		sc = scale{mul: 1, lo: -1 << 31, hi: 1<<31 - 1}
	} else {
		dynamic := 15
		if s.extended {
			dynamic = max(15, depth+6)
		}
		q := w.quantizer(c)
		sc.shift = uint(depth + lg + 10 - dynamic)
		sc.round = 1 << (sc.shift - 1)
		sc.mul = int64(levelScale[q%6]) << (q / 6)
		sc.lo, sc.hi = -1<<dynamic, 1<<dynamic-1
		if s.lists == nil || b.skip && lg > 2 {
			sc.mul *= 16
		} else {
			sc.matrix = p.lists[lg-2][c]
		}
	}
	if s.extended {
		wide = max(15, depth+6)
	}

	scan := s.scanFor(lg, c, mode)
	px, py := w.lastPrefix(ctxLastX, lg, c), w.lastPrefix(ctxLastY, lg, c)
	lx := w.lastSuffix(px)
	ly := w.lastSuffix(py)
	if scan == scanVer {
		lx, ly = ly, lx
	}

	groups, inner := scans[scan][lg-2], (*[16]uint8)(scans[scan][2])
	last, first := position(scan, lg-2, lx>>2, ly>>2), position(scan, 2, lx&3, ly&3)
	straight := s.implicitRdpcm && (b.skip || w.bypassed) && (mode == modeHor || mode == modeVer)
	hiding := p.signHiding && !w.bypassed && !straight
	flat := s.skipContext && (b.skip || w.bypassed)

	var coded [9][9]uint8 // flags of the groups, with a margin
	sigBase, groupBase, g1Base, g2Base := ctxSig, ctxGroup, ctxGreater1, ctxGreater2
	if c > 0 {
		sigBase, groupBase, g1Base, g2Base = ctxSig+27, ctxGroup+2, ctxGreater1+16, ctxGreater2+4
	}
	stat := 0
	if c == 0 {
		stat = 2
	}
	if b.skip || w.bypassed {
		stat++
	}
	carry := 1 // context of the last greater1 flag, 0 after a set one
	for i := last; i >= 0; i-- {
		gx, gy := int(groups[i]&15), int(groups[i]>>4)
		near := coded[gy][gx+1] | coded[gy+1][gx]<<1
		infer := false
		if i < last && i > 0 {
			ctx := groupBase
			if near != 0 {
				ctx++
			}
			if w.bin(ctx) == 0 {
				continue
			}
			infer = true
		}
		coded[gy][gx] = 1

		// Collect the positions of the levels.
		var at [16]uint8
		n, k := 0, 15
		if i == last {
			at[0], n = uint8(first), 1
			k = first - 1
		}
		base, tab := sigContexts(scan, lg, c, i, int(near), flat)
		n = w.significant(base, tab, k, &at, n)
		if k >= 0 {
			dc := base + int(tab[0])
			if i == 0 && !flat {
				dc = sigBase
			}
			if infer && n == 0 || w.bin(dc) != 0 {
				at[n&15] = 0
				n++
			}
		}
		if n == 0 {
			continue
		}
		n = min(n, 16)

		set := 0
		if i > 0 && c == 0 {
			set = 2
		}
		if i != last && carry == 0 {
			set++
		}
		carry = 1
		var level [16]int32
		big := -1
		escape := n > 8
		for j := range min(n, 8) {
			level[j] = 1
			if w.bin(g1Base+4*set+carry) != 0 {
				level[j] = 2
				carry = 0
				if big < 0 {
					big = j
				} else {
					escape = true
				}
			} else if carry > 0 && carry < 3 {
				carry++
			}
		}
		if big >= 0 && w.bin(g2Base+set) != 0 {
			level[big] = 3
			escape = true
		}
		hidden := hiding && int(at[0])-int(at[n-1]) > 3
		if s.bypassAlign && escape {
			w.rng = 256
			w.val = min(w.val, uint64(256)<<uint(w.more)-1)
		}
		signs := n
		if hidden {
			signs--
		}
		sign := w.bypassBits(signs) << uint(32-signs)
		rice := 0
		if s.riceAdaptation {
			rice = int(w.rice[stat] >> 2)
		}
		fresh := true
		sum := 0
		for j := range n {
			v := int(level[j])
			most := 1
			if j < 8 {
				most = 2
				if j == big {
					most = 3
				}
			} else {
				v = 1
			}
			if v == most {
				r := w.remaining(rice, wide)
				v += r
				if v > 3<<rice && (rice < 4 || s.riceAdaptation) {
					rice++
				}
				if fresh && s.riceAdaptation {
					st := &w.rice[stat]
					if r >= 3<<(*st>>2) {
						*st++
					} else if 2*r < 1<<(*st>>2) && *st > 0 {
						*st--
					}
				}
				fresh = false
			}
			sum += v
			if sign>>31 != 0 {
				v = -v
			}
			sign <<= 1
			if hidden && j == n-1 && sum&1 != 0 {
				v = -v
			}
			pos := inner[at[j]]
			x, y := gx<<2+int(pos&15), gy<<2+int(pos>>4)
			b.maxX, b.maxY = max(b.maxX, x), max(b.maxY, y)
			o := y<<lg + x
			w.coefs[o&1023] = sc.level(v, o)
		}
	}
	return true
}

// scanFor returns the order of the coefficients of a block.
func (s *sps) scanFor(lg, c, mode int) int {
	if lg == 2 || lg == 3 && (c == 0 || s.arrayType() == 3) {
		if mode >= 6 && mode <= 14 {
			return scanVer
		} else if mode >= 22 && mode <= 30 {
			return scanHor
		}
	}
	return scanDiag
}

// position finds (x, y) in a scan.
func position(scan, lg, x, y int) int {
	return int(scanIndex[scan][lg][y<<3|x])
}

var scanIndex = func() (t [3][4][64]uint8) {
	for s := range t {
		for lg := range t[s] {
			for i, pos := range scans[s][lg] {
				t[s][lg][pos>>4<<3|pos&15] = uint8(i)
			}
		}
	}
	return t
}()

func log2(n int) int { return bits.Len(uint(n)) - 1 }

// reconstruct predicts a transform block and adds its residual. scale tells
// how much of the luma residual to add to a chroma block, in eighths.
func (w *worker) reconstruct(x, y, lg, c, mode int, coded bool, scale int) bool {
	n := 1 << lg
	pl := &w.frame.Planes[c]
	depth := w.depthY
	if c > 0 {
		depth = w.depthC
	}
	dst := pl.Pix[y*pl.Stride+x:]
	w.predict(dst, pl.Stride, x, y, lg, c, mode, depth)
	if !coded {
		if scale != 0 {
			res := w.coefs[:n*n]
			w.cross(res, scale)
			addResidual(dst, pl.Stride, res, n, 1<<depth-1)
			clear(res)
		}
		return true
	}
	if !w.readCoefs(lg, c, mode) {
		return false
	}
	w.addCoefs(dst, pl.Stride, lg, c, mode, scale)
	return true
}

// addCoefs transforms the block in w.coefs, which it clears, and adds the
// result to a prediction.
func (w *worker) addCoefs(dst []uint16, stride, lg, c, mode, scale int) {
	n := 1 << lg
	depth := w.depthY
	if c > 0 {
		depth = w.depthC
	}
	keep := c == 0 && w.pps.crossComponent
	b := &w.block
	res := w.coefs[:n*n]
	straight := w.implicitRdpcm && (mode == modeHor || mode == modeVer)
	switch {
	case w.bypassed:
		if w.skipRotation && lg == 2 {
			reverse(res)
		}
		if straight {
			accumulate(res, n, mode == modeVer)
		}
		b.maxX, b.maxY = n-1, n-1
	case b.skip:
		if w.skipRotation && lg == 2 {
			reverse(res)
		}
		shift, up := 20-depth, 5+lg
		if w.extended {
			shift = max(shift, 11)
			up = min(5, shift-2) + lg
		}
		unscaled(res, up, shift)
		if straight {
			accumulate(res, n, mode == modeVer)
		}
		b.maxX, b.maxY = n-1, n-1
	case b.maxX|b.maxY == 0 && !(lg == 2 && c == 0) && !w.extended:
		v := (res[0]*64 + 64) >> 7
		sh := uint(20 - depth)
		v = (v*64 + int32(1)<<(sh-1)) >> sh
		if !keep && scale == 0 {
			res[0] = 0
			addFlat(dst, stride, n, v, 1<<depth-1)
			return
		}
		for i := range res {
			res[i] = v
		}
	case w.extended && depth > 9:
		shift, lo := max(20-depth, 11), int64(-1)<<max(15, depth+6)
		transformWide(res, lg, lg == 2 && c == 0, shift, lo)
	case lg == 2:
		if c == 0 {
			sine4(res, 20-depth)
		} else {
			cosine4(res, 20-depth)
		}
	default:
		if !keep && scale == 0 {
			inverseAdd(dst, stride, res, lg, b.maxX, b.maxY, 20-depth, 1<<depth-1, &w.inputs)
			return
		}
		inverse(res, lg, b.maxX, b.maxY, 20-depth, &w.inputs)
	}
	if keep {
		copy(w.luma[:], res)
	}
	if scale != 0 {
		w.cross(res, scale)
	}
	addResidual(dst, stride, res, n, 1<<depth-1)
	clear(res)
}

// cross adds a share of the luma residual.
func (w *worker) cross(res []int32, scale int) {
	for i, v := range w.luma[:len(res)] {
		res[i] += int32(scale) * (v << w.depthC >> w.depthY) >> 3
	}
}

func reverse(v []int32) {
	for i, j := 0, len(v)-1; i < j; i, j = i+1, j-1 {
		v[i], v[j] = v[j], v[i]
	}
}

func accumulate(res []int32, n int, down bool) {
	for i := range res {
		if down && i >= n {
			res[i] += res[i-n]
		} else if !down && i&(n-1) != 0 {
			res[i] += res[i-1]
		}
	}
}

func unscaled(res []int32, up, shift int) {
	for i, v := range res {
		if v != 0 {
			res[i] = int32((int64(v)<<up + int64(1)<<(shift-1)) >> shift)
		}
	}
}
