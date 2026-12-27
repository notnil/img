package av1

import "math"

// costs holds the price of every symbol, already multiplied by lambda, for
// one state of the distributions.
type costs struct {
	bit       float32
	part      [nBlLevels][4][nPartitions]float32
	edge      [2][nBlLevels][4][2]float32 // partitions where only part fits
	kfym      [5][5][nIntraPredModes]float32
	angle     [8][7]float32
	uv        [2][nIntraPredModes][nUvIntraPredModes]float32
	cflSign   [8]float32
	cflAlpha  [6][16]float32
	txsz      [4][3][3]float32
	type7     [2][nIntraPredModes][7]float32
	type5     [3][nIntraPredModes][5]float32
	skip      [3][2]float32
	useFilter [nBsSizes][2]float32
	filter    [5]float32

	txSkip  [nTxSizes][13][2]float32
	eobBin  [7][2][11]float32
	eobHi   [nTxSizes][2][9][2]float32
	eobBase [nTxSizes][2][4][3]float32
	base    [nTxSizes][2][41][4]float32
	high    [4][2][21][13]float32 // levels 3 to 15
	dcSign  [2][3][2]float32
}

// bitCost maps a probability, in units of 1/512, to bits.
var bitCost = func() (t [513]float32) {
	for i := range t {
		t[i] = float32(-math.Log2((float64(i) + 0.4) / 512))
	}
	return
}()

func (*costs) bool(out *[2]float32, cdf *[2]uint16, lambda float32) {
	p := cdf[0] >> 6
	out[0] = bitCost[512-min(p, 512)] * lambda
	out[1] = bitCost[min(p, 512)] * lambda
}

// symbol prices n+1 symbols.
func symbolCosts(out []float32, cdf []uint16, n int, lambda float32) {
	prev := uint16(32768)
	for i := range out[:n+1] {
		v := uint16(0)
		if i < n {
			v = cdf[i]
		}
		out[i] = bitCost[min((prev-v)>>6, 512)] * lambda
		prev = v
	}
}

func (c *costs) update(f *cdfs, lambda float32, sx, sy int) {
	c.bit = lambda
	m := &f.m
	for bl := bl64x64; bl < nBlLevels; bl++ {
		for i := range 4 {
			cdf := &m.partition[bl][i]
			symbolCosts(c.part[bl][i][:], cdf[:], int(partitionTypeCount[bl]), lambda)
			for k := range 2 {
				p := [2]uint16{uint16(partitionP(cdf, k == 1, bl))}
				c.bool(&c.edge[k][bl][i], &p, lambda)
			}
		}
	}
	for i := range f.kfym {
		for j := range f.kfym[i] {
			symbolCosts(c.kfym[i][j][:], f.kfym[i][j][:], nIntraPredModes-1, lambda)
		}
	}
	for i := range c.angle {
		symbolCosts(c.angle[i][:], m.angleDelta[i][:], 6, lambda)
	}
	for i := range c.uv {
		for j := range c.uv[i] {
			symbolCosts(c.uv[i][j][:], m.uvMode[i][j][:], nUvIntraPredModes-2+i, lambda)
		}
	}
	symbolCosts(c.cflSign[:], m.cflSign[:], 7, lambda)
	for i := range c.cflAlpha {
		symbolCosts(c.cflAlpha[i][:], m.cflAlpha[i][:], 15, lambda)
	}
	for i := range c.txsz {
		for j := range c.txsz[i] {
			symbolCosts(c.txsz[i][j][:], m.txsz[i][j][:], min(i+1, 2), lambda)
		}
	}
	for j := range nIntraPredModes {
		for i := range c.type7 {
			symbolCosts(c.type7[i][j][:], m.txtpIntra1[i][j][:], 6, lambda)
		}
		for i := range c.type5 {
			symbolCosts(c.type5[i][j][:], m.txtpIntra2[i][j][:], 4, lambda)
		}
	}
	for i := range c.skip {
		c.bool(&c.skip[i], &m.skip[i], lambda)
	}
	for i := range c.useFilter {
		c.bool(&c.useFilter[i], &m.useFilterIntra[i], lambda)
	}
	symbolCosts(c.filter[:], m.filterIntra[:], 4, lambda)

	k := &f.coef
	for t := range nTxSizes {
		for i := range c.txSkip[t] {
			c.bool(&c.txSkip[t][i], &k.skip[t][i], lambda)
		}
		for ch := range 2 {
			for i := range c.eobHi[t][ch] {
				c.bool(&c.eobHi[t][ch][i], &k.eobHiBit[t][ch][i], lambda)
			}
			for i := range c.eobBase[t][ch] {
				symbolCosts(c.eobBase[t][ch][i][:], k.eobBaseTok[t][ch][i][:], 2, lambda)
			}
			for i := range c.base[t][ch] {
				symbolCosts(c.base[t][ch][i][:], k.baseTok[t][ch][i][:], 3, lambda)
			}
			if t < 4 {
				for i := range c.high[t][ch] {
					var v [4]float32
					symbolCosts(v[:], k.brTok[t][ch][i][:], 3, lambda)
					o := &c.high[t][ch][i]
					sum := float32(0)
					for j := 0; j < 12; j += 3 {
						o[j], o[j+1], o[j+2] = sum+v[0], sum+v[1], sum+v[2]
						sum += v[3]
					}
					o[12] = sum
				}
			}
		}
	}
	for ch := range 2 {
		for size := range c.eobBin {
			symbolCosts(c.eobBin[size][ch][:], eobCDF(k, size, ch), size+4, lambda)
		}
		for i := range c.dcSign[ch] {
			c.bool(&c.dcSign[ch][i], &k.dcSign[ch][i], lambda)
		}
	}
}
