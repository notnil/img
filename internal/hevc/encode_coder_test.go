package hevc

import (
	"math/rand/v2"
	"testing"
)

func TestCoder(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for range 300 {
		type op struct {
			kind, ctx, n int
			v            uint32
		}
		var ops []op
		var c coder
		c.ctx.init(30)
		start := c.ctx
		c.start()
		skew := rng.IntN(20) + 1
		for range rng.IntN(3000) {
			o := op{kind: rng.IntN(8), ctx: rng.IntN(numContexts), n: 1 + rng.IntN(32), v: 0}
			switch {
			case o.kind == 0:
				o.v = rng.Uint32() >> (32 - o.n)
				if rng.IntN(3) == 0 {
					o.v = 1<<o.n - 1
				}
				c.raw(o.v, o.n)
			case o.kind == 1:
				c.terminate(false)
			default:
				if rng.IntN(skew) == 0 {
					o.v = 1
				}
				c.bin(o.ctx, o.v)
			}
			ops = append(ops, o)
		}
		c.terminate(true)
		var d arith
		d.ctx = start
		d.start(c.out, 0)
		for i, o := range ops {
			switch {
			case o.kind == 0:
				if v := d.bypassBits(o.n); v != o.v {
					t.Fatalf("op %d: got %x, want %x", i, v, o.v)
				}
			case o.kind == 1:
				if d.terminate() {
					t.Fatalf("op %d: early end", i)
				}
			default:
				if v := d.bin(o.ctx); v != o.v {
					t.Fatalf("op %d: got %d, want %d", i, v, o.v)
				}
			}
		}
		if !d.terminate() {
			t.Fatal("no end")
		}
		if c.out[len(c.out)-1] == 0 {
			t.Fatal("last byte is zero")
		}
	}
}
