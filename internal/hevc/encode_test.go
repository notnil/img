package hevc

import (
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/notnil/img/internal/yuv"
)

func testFrame(rng *rand.Rand, w, h, depth, sub int, mono bool) *yuv.Frame {
	f := &yuv.Frame{BitDepth: depth, SubX: sub, SubY: sub, Mono: mono, FullRange: true, Primaries: 1, Transfer: 13, Matrix: 6}
	f = f.New(w, h)
	top := 1<<depth - 1
	for p := range f.Count() {
		pl := &f.Planes[p]
		a, b, c := rng.IntN(top), rng.IntN(9)-4, rng.IntN(9)-4
		noise := rng.IntN(20) + 1
		for y := range pl.H {
			for x := range pl.W {
				v := a + b*x + c*y + rng.IntN(noise)
				if (x/13+y/9)&3 == 0 {
					v += top / 3
				}
				pl.Pix[y*pl.Stride+x] = uint16(clip3(v, 0, top))
			}
		}
	}
	return f
}

// The decoder must arrive at the picture that the encoder has in mind.
func TestEncode(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range 200 {
		depth := 8 + 2*rng.IntN(2)
		kind := rng.IntN(3)
		w, h := 1+rng.IntN(200), 1+rng.IntN(200)
		sub := 1
		if kind == 1 {
			sub = 0
		} else if kind == 0 {
			w, h = (w+1)&^1, (h+1)&^1
		}
		f := testFrame(rng, w, h, depth, sub, kind == 2)
		o := EncodeOptions{QP: rng.IntN(52), Lossless: rng.IntN(4) == 0, Effort: 1 + rng.IntN(3)}
		e, err := newEncoder(f, o)
		if err != nil {
			t.Fatal(err)
		}
		e.search()
		e.deblock(1)
		if e.sao {
			e.chooseOffsets()
		}
		config, data, err := e.write()
		if err != nil {
			t.Fatal(err)
		}
		e.offset(1)
		g, err := Decode(config, data, Options{})
		if err != nil {
			t.Fatalf("case %d %dx%d depth %d kind %d %+v: %v", i, w, h, depth, kind, o, err)
		}
		if g.W != w || g.H != h || g.BitDepth != depth || g.Mono != f.Mono {
			t.Fatalf("case %d: got %dx%d", i, g.W, g.H)
		}
		for p := range f.Count() {
			for y := range f.Planes[p].H {
				a, b := f.Planes[p].Row(y), g.Planes[p].Row(y)
				if !o.Lossless {
					a = e.frame.Planes[p].Row(y)[:len(b)]
				}
				if !slices.Equal(a, b) {
					t.Fatalf("case %d %dx%d depth %d kind %d %+v: plane %d line %d differs", i, w, h, depth, kind, o, p, y)
				}
			}
		}
	}
}
