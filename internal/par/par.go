// Package par provides the small set of goroutine helpers shared by the codecs.
package par

import (
	"runtime"
	"sync"
	"sync/atomic"
)

// Workers resolves a user supplied concurrency limit. Zero or negative values
// select GOMAXPROCS.
func Workers(limit int) int {
	if limit > 0 {
		return limit
	}
	return runtime.GOMAXPROCS(0)
}

// Rows splits [0, n) into contiguous spans of at least minSpan items and calls
// fn on each of them, using at most Workers(limit) goroutines. It runs inline
// when a single span is enough.
func Rows(n, minSpan, limit int, fn func(lo, hi int)) {
	if n <= 0 {
		return
	}
	if minSpan < 1 {
		minSpan = 1
	}
	w := min(Workers(limit), n/minSpan)
	if w <= 1 {
		fn(0, n)
		return
	}
	var wg sync.WaitGroup
	for i := 1; i < w; i++ {
		lo, hi := i*n/w, (i+1)*n/w
		wg.Go(func() { fn(lo, hi) })
	}
	fn(0, n/w)
	wg.Wait()
}

// Each calls fn(i) for every i in [0, n), handing indices out dynamically to
// at most Workers(limit) goroutines. Use it when items have uneven cost.
func Each(n, limit int, fn func(i int)) {
	w := min(Workers(limit), n)
	if w <= 1 {
		for i := 0; i < n; i++ {
			fn(i)
		}
		return
	}
	var next atomic.Int64
	run := func() {
		for {
			i := int(next.Add(1)) - 1
			if i >= n {
				return
			}
			fn(i)
		}
	}
	var wg sync.WaitGroup
	for i := 1; i < w; i++ {
		wg.Go(run)
	}
	run()
	wg.Wait()
}
