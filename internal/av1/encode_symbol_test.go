package av1

import (
	"math/bits"
	"math/rand/v2"
	"testing"
)

func TestSymbolCoder(t *testing.T) {
	for seed := range uint64(50) {
		run := func(n int, enc *symEncoder, dec *symDecoder) {
			rng := rand.New(rand.NewPCG(seed, 1))
			var c4 [3][4]uint16
			var c13 [16]uint16
			var c2 [2]uint16
			fill(c4[0][:3], 16000)
			c4[1] = [4]uint16{30000, 20000, 100}
			c4[2] = [4]uint16{300, 200, 100}
			for i := range 12 {
				c13[i] = uint16(32000 - i*2500)
			}
			c2[0] = 9000
			for i := range n {
				check := func(got, want int) {
					if got != want {
						t.Fatalf("seed %d symbol %d: got %d, want %d", seed, i, got, want)
					}
				}
				v := rng.IntN(1 << 14)
				switch rng.IntN(7) {
				case 0:
					if enc != nil {
						enc.bool(&c2, v&3 == 0)
					} else {
						check(int(dec.bool(&c2)), b2i(v&3 == 0))
					}
				case 1:
					if enc != nil {
						enc.symbol(c13[:], 12, v%13)
					} else {
						check(dec.symbol(c13[:], 12), v%13)
					}
				case 2:
					if enc != nil {
						enc.bits(v, 14)
					} else {
						check(dec.bits(14), v)
					}
				case 3:
					if enc != nil {
						enc.golomb(v)
					} else {
						check(dec.golomb(), v)
					}
				case 4:
					if enc != nil {
						enc.uniform(v%7, 7)
					} else {
						check(dec.uniform(7), v%7)
					}
				case 5:
					if enc != nil {
						enc.high(&c4[0], 3+v%13)
					} else {
						check(dec.high(&c4[0]), 3+v%13)
					}
				default:
					if enc != nil {
						enc.symbol4(&c4[v%3], v>>4&3)
					} else {
						check(dec.symbol4(&c4[v%3]), v>>4&3)
					}
				}
			}
		}
		n := int(seed*seed) + 1
		var e symEncoder
		e.init()
		run(n, &e, nil)
		var d symDecoder
		d.init(e.finish(), false)
		run(n, nil, &d)
	}
}

// uniform writes one of n values that are equally likely. The encoder itself
// has no use for it.
func (e *symEncoder) uniform(v, n int) {
	l := bits.Len(uint(n))
	m := 1<<l - n
	if v < m {
		e.bits(v, l-1)
	} else {
		e.bits((v+m)>>1, l-1)
		e.bits((v+m)&1, 1)
	}
}
