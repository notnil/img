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

// Streams with repeated parts must survive with copies, and get smaller.
func TestCopies(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	used := 0
	for i := range 300 {
		contexts, width := 1+r.IntN(20), 1+r.IntN(300)
		streams := make([][]token, 1+r.IntN(5))
		widths := make([]int, len(streams))
		for k := range streams {
			widths[k] = width
			var ts []token
			for n := r.IntN(20000); len(ts) < n; {
				if at := len(ts); at > 200 && r.IntN(3) > 0 {
					back := []int{1, width, 1 + r.IntN(at)}[r.IntN(3)]
					for range r.IntN(600) {
						ts = append(ts, ts[len(ts)-min(back, len(ts))])
					}
				}
				for range r.IntN(50) {
					ts = append(ts, newToken(r.IntN(contexts), r.Uint32()>>r.IntN(32)))
				}
			}
			streams[k] = ts
		}
		want := make([][]token, len(streams))
		for k := range want {
			want[k] = slices.Clone(streams[k])
		}
		code := addCopies(streams, widths, contexts, modularConfig, 1+r.IntN(4))
		if code.copies {
			used++
		}
		var w bitWriter
		code.write(&w)
		for _, s := range streams {
			code.stream(&w, s)
		}
		w.align()
		err := func() (err error) {
			defer catch(&err)
			b := &bitReader{data: w.buf}
			c := readCode(b, contexts, true)
			for k, ts := range want {
				s := newSymbols(c, b, width)
				for n, v := range ts {
					if g := s.read(b, int(v>>32)); g != uint32(v) {
						t.Fatalf("run %d: token %d of stream %d is %d, want %d", i, n, k, g, uint32(v))
					}
				}
				s.finish(b)
			}
			return nil
		}()
		if err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
	}
	if used < 200 {
		t.Fatalf("copies in %d of 300 runs", used)
	}
}
