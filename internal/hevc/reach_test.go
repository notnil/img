package hevc

import (
	"math/rand/v2"
	"testing"

	"github.com/notnil/img/internal/yuv"
)

// slicedPicture is a picture of 4:2:0 with two slices, the second of which
// starts at the block with raster address second.
func slicedPicture(ctbW, ctbH, second int, across bool) *picture {
	s := &sps{
		w: ctbW * 16, h: ctbH * 16, ctb: 4, ctbW: ctbW, ctbH: ctbH, minCb: 3, minTb: 2,
		depthY: 8, depthC: 8, chroma: 1, subX: 1, subY: 1, sao: true,
	}
	p := &pps{sps: s, acrossTiles: true, tileOf: make([]int32, ctbW*ctbH), toRast: make([]int32, ctbW*ctbH)}
	for i := range p.toRast {
		p.toRast[i] = int32(i)
	}
	shape := yuv.Frame{BitDepth: 8, SubX: 1, SubY: 1}
	pic := &picture{sps: s, pps: p, frame: shape.New(s.w, s.h), params: make([]saoParams, ctbW*ctbH)}
	a, b := &sliceHeader{across: true}, &sliceHeader{across: across, start: second}
	for i := range ctbW * ctbH {
		if i < second {
			pic.slices = append(pic.slices, a)
		} else {
			pic.slices = append(pic.slices, b)
		}
	}
	return pic
}

// TestEdgeOffsetReach compares the edge offset with one sample at a time done
// as the standard words it: a sample stays as it is if either of the two it
// compares with is in a slice out of reach.
func TestEdgeOffsetReach(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	for round := range 200 {
		p := slicedPicture(4, 3, 1+rng.IntN(11), round%4 == 0)
		class := uint8(round % 4)
		for i := range p.params {
			for c := range 3 {
				p.params[i][c] = saoComponent{kind: saoEdge, class: class, offset: [4]int16{5, 3, -2, -6}}
			}
		}
		var want [3][]uint16
		for c := range 3 {
			pl := &p.frame.Planes[c]
			for i := range pl.Pix {
				pl.Pix[i] = uint16(100 + rng.IntN(4))
			}
			lg := 4
			if c > 0 {
				lg = 3
			}
			d := [4][2]int{{1, 0}, {0, 1}, {1, 1}, {-1, 1}}[class]
			for y := range pl.H {
				for x := range pl.W {
					v := pl.Row(y)[x]
					own, sum, ok := y>>lg*p.ctbW+x>>lg, 2, true
					for _, s := range [2]int{-1, 1} {
						nx, ny := x+s*d[0], y+s*d[1]
						if nx < 0 || ny < 0 || nx >= pl.W || ny >= pl.H {
							ok = false
							break
						}
						other := ny>>lg*p.ctbW + nx>>lg
						if a, b := p.slices[own], p.slices[other]; a != b && !p.slices[max(own, other)].across {
							ok = false
							break
						}
						sum += sign(v, pl.Row(ny)[nx])
					}
					if ok {
						v = uint16(int(v) + []int{5, 3, 0, -2, -6}[sum])
					}
					want[c] = append(want[c], v)
				}
			}
		}
		p.offset(1)
		for c := range 3 {
			pl := &p.frame.Planes[c]
			for i, v := range want[c] {
				if got := pl.Row(i / pl.W)[i%pl.W]; got != v {
					t.Fatalf("class %d, plane %d at (%d, %d): %d, want %d", class, c, i%pl.W, i/pl.W, got, v)
				}
			}
		}
	}
}

// TestGatherAboveRight predicts the first block of a slice that starts right
// after the block above: only samples above and to the right exist.
func TestGatherAboveRight(t *testing.T) {
	p := slicedPicture(4, 2, 1, true)
	pl := &p.frame.Planes[0]
	for i := range pl.Pix {
		pl.Pix[i] = 7 // must not show up
	}
	for x := range 16 {
		pl.Row(15)[16+x] = uint16(100 + x)
	}
	w := newWorker(p)
	defer w.release()
	// The block below the first one: left does not exist, above is in the
	// first slice, and above to the right is in the second.
	w.ctbX, w.ctbY = 0, 16
	w.left, w.up, w.upLeft, w.upRight = false, p.sameSlice(4, 0), false, p.sameSlice(4, 1)
	if w.up || !w.upRight {
		t.Fatal("the picture is not set up as described")
	}
	w.gather(pl.Pix[16*pl.Stride:], pl.Stride, 0, 16, 16, 0, 8)
	e := &w.edges
	for i := range 33 {
		if e.left[i] != 100 {
			t.Fatalf("left[%d] is %d", i, e.left[i])
		}
		if want := uint16(100 + max(i-17, 0)); e.top[i] != want {
			t.Fatalf("top[%d] is %d, want %d", i, e.top[i], want)
		}
	}
	// A smaller block inside has nothing to the right either.
	w.gather(pl.Pix[16*pl.Stride:], pl.Stride, 0, 16, 8, 0, 8)
	if e.top[0] != 128 || e.top[16] != 128 || e.left[16] != 128 {
		t.Fatalf("got %d, %d and %d without neighbors", e.top[0], e.top[16], e.left[16])
	}
}

// TestDeepResidual uses residuals that take more than 16 bits, as samples of
// 16 bits need.
func TestDeepResidual(t *testing.T) {
	var b lanesBuf
	for lg := 3; lg <= 5; lg++ {
		n := 1 << lg
		c := make([]int32, n*n)
		c[0], c[1], c[n] = 32767, 32767, 20000
		want := make([]int64, n*n)
		var mid [32 * 32]int64
		for x := range 2 {
			for y := range n {
				v := 64 * int64(c[x])
				if x == 0 {
					v += int64(basis[32/n][y]) * int64(c[n])
				}
				mid[y*n+x] = min(max((v+64)>>7, -32768), 32767)
			}
		}
		most := int64(0)
		for y := range n {
			for x := range n {
				v := 64*mid[y*n] + int64(basis[32/n][x])*mid[y*n+1]
				want[y*n+x] = (v + 8) >> 4
				most = max(most, want[y*n+x])
			}
		}
		if most <= 32767 {
			t.Fatal("the residual fits in 16 bits")
		}
		inverse(c, lg, 1, 1, 4, &b)
		for i, v := range want {
			if int64(c[i]) != v {
				t.Fatalf("size %d, sample %d: %d, want %d", n, i, c[i], v)
			}
		}
	}

	w := new(worker)
	w.picture = &picture{sps: &sps{depthY: 16, depthC: 16}}
	w.luma[0], w.luma[1] = 65535, -65535
	res := make([]int32, 2)
	w.cross(res, 8)
	if res[0] != 65535 || res[1] != -65535 {
		t.Fatalf("cross component prediction gives %d", res)
	}
}
