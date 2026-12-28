package rows

import (
	"bytes"
	"errors"
	"testing"
)

func TestWrite(t *testing.T) {
	for _, size := range []int{1, 7, 1000, 300 << 10} {
		for _, h := range []int{1, 5, 3000} {
			if h*size > 1<<26 {
				continue
			}
			for _, workers := range []int{0, 1, 3} {
				var want, got bytes.Buffer
				fill := func(dst []byte, y int) {
					for i := range dst {
						dst[i] = byte(i ^ y*37)
					}
				}
				p := make([]byte, size)
				for y := range h {
					fill(p, y)
					want.Write(p)
				}
				if err := Write(&got, h, size, workers, fill); err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got.Bytes(), want.Bytes()) {
					t.Errorf("%d rows of %d bytes with %d workers differ", h, size, workers)
				}
			}
		}
	}
}

type failing struct{ n int }

func (f *failing) Write(p []byte) (int, error) {
	if f.n--; f.n < 0 {
		return 0, errors.ErrUnsupported
	}
	return len(p), nil
}

func TestWriteError(t *testing.T) {
	err := Write(&failing{3}, 10000, 1000, 0, func([]byte, int) {})
	if err != errors.ErrUnsupported {
		t.Errorf("got %v", err)
	}
}
