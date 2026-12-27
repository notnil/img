package flate

const (
	adlerMod  = 65521
	adlerNmax = 5552
)

func adlerScalar(a, b uint32, p []byte) (uint32, uint32) {
	for len(p) > 0 {
		q := p[:min(len(p), adlerNmax)]
		p = p[len(q):]
		for len(q) >= 4 {
			a += uint32(q[0])
			b += a
			a += uint32(q[1])
			b += a
			a += uint32(q[2])
			b += a
			a += uint32(q[3])
			b += a
			q = q[4:]
		}
		for _, x := range q {
			a += uint32(x)
			b += a
		}
		a %= adlerMod
		b %= adlerMod
	}
	return a, b
}

// Adler32 extends the running checksum sum (1 initially) with p.
func Adler32(sum uint32, p []byte) uint32 {
	a, b := adlerBlocks(sum&0xffff, sum>>16, p)
	return b<<16 | a
}

// adlerCombine returns the checksum of a concatenation given the checksums of
// both parts and the length of the second.
func adlerCombine(x, y uint32, n int) uint32 {
	r := uint32(n % adlerMod)
	a1, b1 := x&0xffff, x>>16
	a2, b2 := y&0xffff, y>>16
	a := (a1 + a2 + adlerMod - 1) % adlerMod
	b := uint32((uint64(b1) + uint64(b2) + uint64(r)*uint64(a1+adlerMod-1)) % adlerMod)
	return b<<16 | a
}
