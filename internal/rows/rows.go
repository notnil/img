// Package rows writes uncompressed images.
package rows

import (
	"io"

	"github.com/notnil/img/internal/mem"
	"github.com/notnil/img/internal/par"
)

// Pieces of this size stay in the cache between conversion and writing.
const pieceBytes = 256 << 10

// Smaller images are not worth starting goroutines for.
const parallelBytes = 2 << 20

// Write sends h rows of size bytes to w in order. The function row fills dst,
// which holds old data, with row y; it is called from several goroutines, at
// most workers if that is not zero.
func Write(w io.Writer, h, size, workers int, row func(dst []byte, y int)) error {
	if h*size < parallelBytes {
		workers = 1
	}
	step := max(1, pieceBytes/size)
	n := (h + step - 1) / step
	bufs := make([][]byte, min(n, 2*par.Workers(workers)))
	for i := range bufs {
		bufs[i] = mem.Bytes.Get(min(step, h) * size)
	}
	defer func() {
		for _, p := range bufs {
			mem.Bytes.Put(p)
		}
	}()
	return par.Ordered(n, workers, func(i int) {
		buf := bufs[i%len(bufs)]
		for y := i * step; y < min(h, (i+1)*step); y++ {
			row(buf[:size:size], y)
			buf = buf[size:]
		}
	}, func(i int) error {
		_, err := w.Write(bufs[i%len(bufs)][:(min(h, (i+1)*step)-i*step)*size])
		return err
	})
}
