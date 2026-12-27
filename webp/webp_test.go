package webp

import (
	"bytes"
	"github.com/notnil/img/internal/pix"
	"github.com/notnil/img/internal/testimg"
	"image"
	"math/rand"
	"testing"
)

func randomPixels(r *rand.Rand, n int) []uint32 {
	p := make([]uint32, n)
	for i := range p {
		p[i] = r.Uint32()
	}
	return p
}

func TestSIMD(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for range 200 {
		n := 1 + r.Intn(70)
		a := randomPixels(r, n)
		b := append([]uint32(nil), a...)
		addGreen(a)
		addGreenScalar(b)
		code := r.Uint32()
		addColor(a, code)
		addColorScalar(b, code)
		for i := range a {
			if a[i] != b[i] {
				t.Fatalf("colour transforms differ at %d of %d", i, n)
			}
		}
		for mode := range 16 {
			a := randomPixels(r, 2*n+2)
			b := append([]uint32(nil), a...)
			unpredict(mode, a, n+1, n)
			unpredictScalar(mode, b, n+1, n)
			for i := range a {
				if a[i] != b[i] {
					t.Fatalf("predictor %d differs at %d of %d", mode, i, n)
				}
			}
		}
	}
}

func TestPredictorArithmetic(t *testing.T) {
	clip := func(v int) uint64 { return uint64(min(max(v, 0), 255)) }
	for a := range 256 {
		for b := 0; b < 256; b += 5 {
			for c := range 256 {
				full := clampFull(uint64(a), uint64(b), uint64(c)) & 0xFFFF
				m := (a + b) / 2
				half := clampHalf(uint64(a), uint64(b), uint64(c)) & 0xFFFF
				if full != clip(a+b-c) || half != clip(m+(m-c)/2) {
					t.Fatal(a, b, c)
				}
			}
			if s := absSum(uint64(a)*lanes1, uint64(b)*lanes1); s != 4*uint64(max(a-b, b-a)) {
				t.Fatal(a, b, s)
			}
		}
	}
}

func TestSIMDLossy(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	for i := range 3000 {
		var a, b workspace
		smooth := r.Intn(40) + 1
		for j := range a {
			a[j] = uint8(100 + r.Intn(smooth) + 100*(i&1)*(j&1))
		}
		b = a
		f := filterParam{limit: uint8(r.Intn(140)), ilimit: uint8(1 + r.Intn(63)), hev: uint8(r.Intn(3))}
		strong := r.Intn(2) == 0
		switch i % 6 {
		case 0:
			filterV(a[3:], a[3+8*bps:], bps, f, strong)
			filterVScalar(b[3:], b[3+8*bps:], bps, f, strong)
		case 1:
			filterH(a[3:], a[11:], bps, f, strong)
			filterHScalar(b[3:], b[11:], bps, f, strong)
		case 2:
			filterH(a[3:], a[3+9*bps:], bps, f, strong)
			filterHScalar(b[3:], b[3+9*bps:], bps, f, strong)
		case 3:
			trueMotion(&a, 16)
			trueMotionScalar(&b, 16)
		default:
			var c [stripLen]int16
			for range r.Intn(64) {
				c[r.Intn(64)] = int16(r.Intn(4000) - 2000)
			}
			inverseStrip(&a, origin, &c)
			inverseStripScalar(&b, origin, &c)
		}
		if a != b {
			t.Fatalf("round %d differs", i)
		}
	}
}

func TestLosslessRoundTrip(t *testing.T) {
	for _, s := range [][2]int{{1, 1}, {3, 2}, {17, 40}, {97, 60}, {640, 480}} {
		imgs := testimg.All(s[0], s[1])
		imgs["photo"] = testimg.Photo(s[0], s[1], 1)
		for name, m := range imgs {
			for effort := 1; effort <= 3; effort++ {
				var b, one bytes.Buffer
				if err := Encode(&b, m, &Options{Lossless: true, Effort: effort}); err != nil {
					t.Fatal(err)
				}
				Encode(&one, m, &Options{Lossless: true, Effort: effort, Workers: 1})
				if !bytes.Equal(b.Bytes(), one.Bytes()) {
					t.Errorf("%s %v: output depends on the number of workers", name, s)
				}
				got, err := DecodeBytes(b.Bytes())
				if err != nil {
					t.Fatalf("%s %v effort %d: %v", name, s, effort, err)
				}
				want, stride, _ := pix.NRGBA(m)
				g := got.(*image.NRGBA)
				for y := range s[1] {
					if !bytes.Equal(g.Pix[y*g.Stride:][:4*s[0]], want[y*stride:][:4*s[0]]) {
						t.Fatalf("%s %v effort %d: row %d differs", name, s, effort, y)
					}
				}
			}
		}
	}
}
