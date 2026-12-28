package hevc

// shares are the amounts of the luma residual to try for chroma, in eighths.
var shares = [...]int32{0, 8, 4}

// rebuildExact restores the samples of a block and keeps the luma residual.
func (s *search) rebuildExact(x, y, lg, c int) {
	n := 1 << lg
	pl, src := &s.frame.Planes[c], &s.e.src[c]
	for j := range n {
		a, b := src.Pix[(y+j)*src.Stride+x:][:n], pl.Pix[(y+j)*pl.Stride+x:][:n]
		if c == 0 {
			row := s.luma32[(y+j)&31*32+x&31:][:n]
			for i := range row {
				row[i] = int32(a[i]) - int32(b[i])
			}
		}
		copy(b, a)
	}
}

// codeExact prices a block that keeps every sample.
func (s *search) codeExact(t *txBlock, x, y, lg, c, mode, ctx int) float32 {
	n := 1 << lg
	pl, src := &s.frame.Planes[c], &s.e.src[c]
	res := s.res[:n*n]
	for j := range n {
		a, b := src.Pix[(y+j)*src.Stride+x:][:n], pl.Pix[(y+j)*pl.Stride+x:][:n]
		row := res[j*n:][:n]
		for i := range row {
			row[i] = int32(a[i]) - int32(b[i])
		}
	}
	at := len(s.out.levels)
	*t = txBlock{at: int32(at)}
	bits := float32(0)
	if s.follow {
		// Take away the share of the luma residual that leaves the least.
		luma := s.luma32[y&31*32+x&31:]
		var sums [len(shares)]int32
		for j := range n {
			row, l := res[j*n:][:n], luma[j*32:][:n]
			for i, v := range row {
				for k, a := range shares {
					d := v - a*l[i]>>3
					sums[k] += max(d, -d)
				}
			}
		}
		best := 0
		for k, v := range sums {
			if v < sums[best] {
				best = k
			}
		}
		bits = 1
		if a := shares[best]; a != 0 {
			t.scale = int8(a)
			bits = 5
			for j := range n {
				row, l := res[j*n:][:n], luma[j*32:][:n]
				for i := range row {
					row[i] -= a * l[i] >> 3
				}
			}
		}
	}
	scan := s.scanFor(lg, c, mode)
	if s.implicitRdpcm {
		switch mode {
		case modeHor:
			for j := range n {
				row := res[j*n:][:n]
				for i := n - 1; i > 0; i-- {
					row[i] -= row[i-1]
				}
			}
		case modeVer:
			for i := n*n - 1; i >= n; i-- {
				res[i] -= res[i-n]
			}
		}
	}
	if s.skipRotation && lg == 2 {
		reverse(res)
	}
	count := 0
	for i, o := range orders[scan][lg-2] {
		v := res[int(o)&(n-1)<<lg|int(o)>>lg]
		s.out.levels = append(s.out.levels, int16(v))
		if v != 0 {
			count = i + 1
		}
	}
	s.out.levels = s.out.levels[:at+count]
	t.n = int16(count)
	flag := &s.p.bin[ctx]
	if count == 0 {
		return flag[0] + bits
	}
	saved, rice := s.syn.ctx, s.syn.rice
	s.syn.bits = 0
	s.syn.coefs(s.out.levels[at:], lg, c, mode, false)
	s.syn.ctx, s.syn.rice = saved, rice
	return flag[1] + s.syn.bits + bits
}
