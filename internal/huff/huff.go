// Package huff builds length-limited Huffman codes.
package huff

import (
	"math/bits"
	"slices"
)

// Lengths computes length-limited Huffman code lengths for freq into lens.
func Lengths(freq []uint32, lens []uint8, limit int) {
	var small [288]uint64
	buf := small[:]
	if len(freq) > len(buf) {
		buf = make([]uint64, len(freq))
	}
	n := 0
	for s, f := range freq {
		lens[s] = 0
		if f != 0 {
			buf[n] = uint64(f)<<16 | uint64(s)
			n++
		}
	}
	switch n {
	case 0:
		return
	case 1:
		lens[buf[0]&0xffff] = 1
		return
	}
	a := buf[:n]
	slices.Sort(a)

	// Moffat and Katajainen's in-place minimum redundancy construction.
	var smallW [288]uint32
	w := smallW[:]
	if n > len(w) {
		w = make([]uint32, n)
	}
	for i, v := range a {
		w[i] = uint32(v >> 16)
	}
	w[0] += w[1]
	root, leaf := 0, 2
	for next := 1; next < n-1; next++ {
		if leaf >= n || w[root] < w[leaf] {
			w[next] = w[root]
			w[root] = uint32(next)
			root++
		} else {
			w[next] = w[leaf]
			leaf++
		}
		if leaf >= n || (root < next && w[root] < w[leaf]) {
			w[next] += w[root]
			w[root] = uint32(next)
			root++
		} else {
			w[next] += w[leaf]
			leaf++
		}
	}
	w[n-2] = 0
	for next := n - 3; next >= 0; next-- {
		w[next] = w[w[next]] + 1
	}
	var count [64]int
	avail, used, depth := 1, 0, 0
	root = n - 2
	for avail > 0 {
		for root >= 0 && int(w[root]) == depth {
			used++
			root--
		}
		if avail > used {
			count[min(depth, 63)] += avail - used
		}
		avail = 2 * used
		depth++
		used = 0
	}
	// Enforce the limit while keeping the Kraft sum at exactly one.
	for i := limit + 1; i < 64; i++ {
		count[limit] += count[i]
		count[i] = 0
	}
	total := 0
	for i := 1; i <= limit; i++ {
		total += count[i] << (limit - i)
	}
	for total > 1<<limit {
		count[limit]--
		for i := limit - 1; i > 0; i-- {
			if count[i] > 0 {
				count[i]--
				count[i+1] += 2
				break
			}
		}
		total--
	}
	i := n
	for l := 1; l <= limit; l++ {
		for c := count[l]; c > 0; c-- {
			i--
			lens[a[i]&0xffff] = uint8(l)
		}
	}
}

// Codes assigns canonical, bit reversed codes. Each entry is code<<8|len.
func Codes(lens []uint8, codes []uint32) {
	var count, next [17]uint32
	for _, l := range lens {
		count[l]++
	}
	count[0] = 0
	c := uint32(0)
	for l := 1; l <= 15; l++ {
		c = (c + count[l-1]) << 1
		next[l] = c
	}
	for s, l := range lens {
		if l == 0 {
			codes[s] = 0
			continue
		}
		r := uint32(bits.Reverse16(uint16(next[l]))) >> (16 - l)
		next[l]++
		codes[s] = r<<8 | uint32(l)
	}
}
