package av1

import (
	"math/rand/v2"
	"testing"

	"github.com/notnil/img/internal/diff"
)

// The forward transforms must be the inverse of the inverse transforms.
func TestForward(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	var f fwdScratch
	var s txScratch
	for tx := range nRectTxSizes {
		d := &txDims[tx]
		w, h := int(d.w)*4, int(d.h)*4
		for _, typ := range []int{dctDct, adstDct, dctAdst, adstAdst, idtx} {
			if typ != dctDct && d.max > tx16x16 {
				continue
			}
			q := newQuantizer(8, 8)
			scan := scans[tx]
			worst := 0
			for range 20 {
				src, pred := make([]uint16, w*h+32), make([]uint16, w*h+32)
				a, b, c := rng.IntN(200), rng.IntN(5)-2, rng.IntN(5)-2
				for i := range w * h {
					src[i] = uint16(clip(400+a+b*(i%w)+c*(i/w)+rng.IntN(3), 0, 1023))
					pred[i] = 500
				}
				diff.Residual(&f.res, src, w, pred, w, w, h)
				f.forward(tx, typ)
				lv := make([]int32, len(scan))
				for i, p := range scan {
					v := f.co[typ][p] * q.invAC
					if v < 0 {
						lv[i] = int32(v - 0.5)
					} else {
						lv[i] = int32(v + 0.5)
					}
				}
				addTransform(pred, w, q.unquantize(nil, lv, tx, 10), tx, typ, 10, &s)
				for i := range w * h {
					worst = max(worst, abs(int(pred[i])-int(src[i])))
				}
			}
			if worst > 3 {
				t.Errorf("transform %d type %d: round trip is off by %d", tx, typ, worst)
			}
		}
	}
}
