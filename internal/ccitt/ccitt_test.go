package ccitt

import (
	"bytes"
	"math/rand"
	"testing"
)

func page(w, h int, density float64, seed int64) ([]byte, int) {
	r := rand.New(rand.NewSource(seed))
	stride := (w + 7) / 8
	p := make([]byte, stride*h)
	for y := range h {
		if y > 0 && r.Intn(3) > 0 {
			copy(p[y*stride:(y+1)*stride], p[(y-1)*stride:y*stride])
		}
		for x := range w {
			if r.Float64() < density {
				n := r.Intn(9)
				if r.Intn(20) == 0 {
					n = r.Intn(5000)
				}
				if r.Intn(2) == 0 {
					setBits(p[y*stride:], x, min(x+n, w))
				} else {
					p[y*stride+x/8] ^= 0x80 >> (x & 7)
				}
			}
		}
	}
	return p, stride
}

func TestGroup4(t *testing.T) {
	for i, w := range []int{1, 7, 8, 9, 63, 64, 65, 200, 1728, 6001} {
		for _, d := range []float64{0, 0.001, 0.01, 0.3} {
			p, stride := page(w, 40, d, int64(i))
			enc := EncodeGroup4(nil, p, stride, w)
			got := make([]byte, len(p))
			n, err := Decode(got, stride, w, enc, Group4)
			if err != nil || n != 40 || !bytes.Equal(p, got) {
				t.Fatalf("width %d density %g: row %d: %v", w, d, n, err)
			}
		}
	}
}

func FuzzDecode(f *testing.F) {
	p, stride := page(200, 40, 0.01, 1)
	f.Add(EncodeGroup4(nil, p, stride, 200), uint8(3), uint16(200))
	f.Fuzz(func(t *testing.T, in []byte, mode uint8, width uint16) {
		w := int(width) + 1
		stride := (w + 7) / 8
		Decode(make([]byte, stride*40), stride, w, in, Mode(mode&3))
	})
}
