package webp

import (
	"math/rand/v2"
	"testing"
)

// slowLarge follows the token tree of section 13.2 bit by bit.
func slowLarge(b *boolReader, p *[nProb]uint8) (v int32) {
	one := func(prob uint8) int32 { return int32(b2i(b.bit(prob))) }
	if one(p[6]) == 0 {
		if one(p[7]) == 0 {
			return 5 + one(159)
		}
		v = 7 + 2*one(165)
		return v + one(145)
	}
	cat := one(p[8])
	cat = 2*cat + one(p[9+cat])
	for _, prob := range catProbs[cat] {
		v = 2*v + one(prob)
	}
	return v + 3 + 8<<cat
}

func TestLargeCoefficients(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 2000 {
		data := make([]byte, r.IntN(60))
		for i := range data {
			data[i] = byte(r.Uint32())
		}
		var p [nProb]uint8
		for i := range p {
			p[i] = 1 + uint8(r.IntN(255))
		}
		var a, b boolReader
		a.init(data)
		b.init(data)
		for i := range 40 {
			v, want := a.large(&p), slowLarge(&b, &p)
			if v != want || a.rng != b.rng || a.over() != b.over() || 8*a.p-a.count != 8*b.p-b.count {
				t.Fatalf("number %d: got %d, want %d; %+v %+v", i, v, want, a, b)
			}
		}
	}
}

// Filling a full reader must not change it.
func TestFillTwice(t *testing.T) {
	b := new(boolReader)
	b.init([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18})
	b.fill()
	want := *b
	if b.count != 64 {
		t.Fatalf("%d bits after the first call", b.count)
	}
	b.fill()
	if b.value != want.value || b.p != want.p || b.count != want.count {
		t.Fatalf("got %+v, want %+v", *b, want)
	}
}
