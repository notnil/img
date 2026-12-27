package yuv

import (
	"bytes"
	"math/rand/v2"
	"testing"
)

// The vector kernels must give what the scalar ones give.
func TestKernels(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for range 2000 {
		n := 1 + rng.IntN(100)
		depth := []int{8, 10, 12}[rng.IntN(3)]
		row := func() []uint16 {
			p := make([]uint16, n)
			for i := range p {
				p[i] = uint16(rng.IntN(1 << depth))
			}
			return p
		}
		src := row()
		a, b := make([]uint8, n), make([]uint8, n)
		mul, add := 255*(1<<14)/(int32(1)<<depth-1), int32(1<<13)-rng.Int32N(1<<16)
		if depth == 8 {
			mul, add = 1<<14, 0
		}
		narrow(a, src, mul, add)
		narrowScalar(b, src, mul, add)
		if !bytes.Equal(a, b) {
			t.Fatalf("narrow differs at depth %d", depth)
		}
		f := &Frame{W: n, H: 1, BitDepth: depth}
		f.FullRange, f.Matrix = rng.IntN(2) == 0, 1
		c := f.converter(false)
		y, u, v := row(), row(), row()
		out, want := make([]uint8, 4*n), make([]uint8, 4*n)
		c.row(out, y, u, v)
		for i := range n {
			c.row(want[4*i:], y[i:i+1], u[i:i+1], v[i:i+1])
		}
		if !bytes.Equal(out, want) {
			t.Fatalf("row differs at depth %d", depth)
		}
	}
}
