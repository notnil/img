// Package input slurps encoded images into memory.
package input

import (
	"bytes"
	"io"
	"sync"
)

var pool = sync.Pool{New: func() any { return new([]byte) }}

// maxPooled bounds the buffers kept for reuse.
const maxPooled = 16 << 20

// ReadAll reads r to the end. The returned slice is only valid until release
// is called. Readers over memory are not copied when their type exposes the
// remaining bytes.
func ReadAll(r io.Reader) (data []byte, release func(), err error) {
	if b, ok := r.(*bytes.Buffer); ok {
		return b.Next(b.Len()), func() {}, nil
	}
	p := pool.Get().(*[]byte)
	buf := (*p)[:0]
	if l, ok := r.(interface{ Len() int }); ok {
		if n := l.Len() + 1; n > cap(buf) {
			buf = make([]byte, 0, n)
		}
	}
	for {
		if len(buf) == cap(buf) {
			grown := make([]byte, len(buf), max(64<<10, 2*cap(buf)))
			copy(grown, buf)
			buf = grown
		}
		n, err := r.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, func() {}, err
		}
	}
	return buf, func() {
		if cap(buf) <= maxPooled {
			*p = buf[:0]
			pool.Put(p)
		}
	}, nil
}
