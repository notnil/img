package av1

import (
	"math/rand/v2"
	"testing"

	"github.com/notnil/img/internal/yuv"
)

func testFrame(rng *rand.Rand, w, h, depth, sx, sy int, mono bool) *Frame {
	f := &yuv.Frame{BitDepth: depth, SubX: sx, SubY: sy, Mono: mono, FullRange: true, Primaries: 1, Transfer: 13, Matrix: 6}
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
				pl.Pix[y*pl.Stride+x] = uint16(clip(v, 0, top))
			}
		}
	}
	return f
}

func TestEncode(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range 120 {
		w, h := 1+rng.IntN(200), 1+rng.IntN(200)
		depth := []int{8, 10}[rng.IntN(2)]
		sub := rng.IntN(3)
		sx, sy := b2i(sub != 1), b2i(sub != 1)
		f := testFrame(rng, w, h, depth, sx, sy, sub == 2)
		o := EncodeOptions{Q: []int{0, 1, 30, 100, 180, 255}[rng.IntN(6)], Effort: 1 + rng.IntN(3)}
		data, _, err := Encode(f, o)
		if err != nil {
			t.Fatal(err)
		}
		g, _, err := Decode(data, Options{})
		if err != nil {
			t.Fatalf("case %d %dx%d depth %d sub %d %+v: %v", i, w, h, depth, sub, o, err)
		}
		if g.W != w || g.H != h || g.BitDepth != depth || g.Mono != f.Mono {
			t.Fatalf("case %d: got %+v", i, g)
		}
		limit := int64(dqTbl[(depth-8)/2][o.Q][1])
		if o.Q == 0 {
			limit = 0
		}
		sum, n := int64(0), int64(0)
		for p := range f.Count() {
			for y := range f.Planes[p].H {
				a, b := f.Planes[p].Row(y), g.Planes[p].Row(y)
				for x := range a {
					d := int(a[x]) - int(b[x])
					sum += int64(d * d)
					n++
				}
			}
		}
		if sum > n*limit*limit/64 {
			t.Errorf("case %d %dx%d depth %d sub %d %+v: mean error %d over %d", i, w, h, depth, sub, o, sum/n, limit*limit/64)
		}
	}
}
