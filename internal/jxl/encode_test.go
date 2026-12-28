package jxl

import (
	"math/rand/v2"
	"slices"
	"testing"
)

func TestTokens(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for i := range 3000 {
		contexts := 1 + r.IntN(40)
		ts := make([]token, r.IntN(2000))
		shape := r.IntN(4)
		for k := range ts {
			c := r.IntN(contexts)
			v := uint32(0)
			switch shape {
			case 0:
				v = r.Uint32() >> r.IntN(32)
			case 1:
				v = uint32(r.ExpFloat64() * float64(c))
			case 2:
				v = uint32(c) * uint32(r.IntN(50)/49)
			case 3:
				v = uint32(r.IntN(2))
			}
			ts[k] = newToken(c, v)
		}
		var w bitWriter
		w.bits(5, 3)
		writeTokens(&w, slices.Clone(ts), contexts)
		w.align()
		err := func() (err error) {
			defer catch(&err)
			b := &bitReader{data: w.buf}
			b.bits(3)
			c := readCode(b, contexts, true)
			s := newSymbols(c, b, 0)
			for k, v := range ts {
				if g := s.read(b, int(v>>32)); g != uint32(v) {
					t.Fatalf("run %d: token %d is %d, want %d", i, k, g, uint32(v))
				}
			}
			s.finish(b)
			return nil
		}()
		if err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
	}
}
