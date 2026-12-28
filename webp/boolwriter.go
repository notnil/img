package webp

import (
	"math/bits"

	"github.com/notnil/img/internal/mem"
)

// boolWriter is the arithmetic encoder matching boolReader.
type boolWriter struct {
	rng   uint32 // the range minus one
	value uint32
	run   int // pending 0xFF bytes, which a carry may still change
	nb    int
	buf   []byte
}

// newBoolWriter starts with room for size bytes, which the caller may recycle.
func newBoolWriter(size int) *boolWriter {
	return &boolWriter{rng: 254, nb: -8, buf: mem.Bytes.Get(size)[:0]}
}

func (w *boolWriter) bit(b bool, prob uint8) bool {
	split := w.rng * uint32(prob) >> 8
	if b {
		w.value += split + 1
		w.rng -= split + 1
	} else {
		w.rng = split
	}
	if w.rng < 127 {
		s := bits.LeadingZeros8(uint8(w.rng + 1))
		w.rng = (w.rng+1)<<s - 1
		w.value <<= s
		w.nb += s
		if w.nb > 0 {
			w.flush()
		}
	}
	return b
}

func (w *boolWriter) flush() {
	s := 8 + w.nb
	v := w.value >> s
	w.value -= v << s
	w.nb -= 8
	if v&0xFF == 0xFF {
		w.run++
		return
	}
	carry := v&0x100 != 0
	if carry && len(w.buf) > 0 {
		w.buf[len(w.buf)-1]++
	}
	fill := byte(0xFF)
	if carry {
		fill = 0
	}
	for ; w.run > 0; w.run-- {
		w.buf = append(w.buf, fill)
	}
	w.buf = append(w.buf, byte(v))
}

func (w *boolWriter) uint(v, n int) {
	for n--; n >= 0; n-- {
		w.bit(v>>n&1 == 1, 128)
	}
}

func (w *boolWriter) finish() []byte {
	w.uint(0, 9-w.nb)
	w.nb = 0
	w.flush()
	return w.buf
}
