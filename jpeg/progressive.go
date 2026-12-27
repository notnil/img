package jpeg

import (
	"runtime"
	"sync"
)

// progScheduler runs the scans of a progressive image concurrently where they
// touch different coefficients.
type progScheduler struct {
	last [4][2]chan struct{} // per component: DC, AC
	wg   sync.WaitGroup
	mu   sync.Mutex
	err  error
}

func (p *progScheduler) add(s *scanInfo, fn func() error) {
	band := 0
	if s.ss > 0 {
		band = 1
	}
	done := make(chan struct{})
	var deps []chan struct{}
	for _, sc := range s.comps {
		if c := p.last[sc.ci][band]; c != nil {
			deps = append(deps, c)
		}
		p.last[sc.ci][band] = done
	}
	run := func() {
		defer close(done)
		for _, c := range deps {
			<-c
		}
		p.mu.Lock()
		failed := p.err != nil
		p.mu.Unlock()
		if err := fn; !failed {
			if e := err(); e != nil {
				p.mu.Lock()
				if p.err == nil {
					p.err = e
				}
				p.mu.Unlock()
			}
		}
	}
	if s.mcus*len(s.blocks) < 2048 || runtime.GOMAXPROCS(0) == 1 {
		run()
		return
	}
	p.wg.Go(run)
}

func (p *progScheduler) wait() error {
	p.wg.Wait()
	return p.err
}

func (d *decoder) progScan(s *scanInfo, segs [][]byte) error {
	mcu := 0
	w := d.mx
	if len(s.comps) == 1 {
		w, _ = s.extent(d)
	}
	for _, seg := range segs {
		r := bitReader{p: seg}
		last := s.mcus
		if s.ri > 0 {
			last = min(last, mcu+s.ri)
		}
		var err error
		if s.ss == 0 {
			err = d.progDC(s, &r, mcu, last, w)
		} else {
			c := s.comps[0].c
			ac := s.comps[0].ac
			eob := 0
			for m := mcu; m < last && err == nil; m++ {
				b := (*[64]int16)(c.coef[(m/w*c.bw+m%w)*64:])
				if s.ah == 0 {
					eob, err = progAC(&r, ac, b, s.ss, s.se, s.al, eob)
				} else {
					eob, err = refineAC(&r, ac, b, s.ss, s.se, s.al, eob)
				}
				if m&63 == 0 && r.overrun() {
					err = errShortData
				}
			}
		}
		if err != nil {
			return err
		}
		if r.overrun() {
			return errShortData
		}
		mcu = last
	}
	return nil
}

func (d *decoder) progDC(s *scanInfo, r *bitReader, mcu, last, w int) error {
	var pred [4]int32
	single := len(s.comps) == 1
	for ; mcu < last; mcu++ {
		mx, my := mcu%w, mcu/w
		for i, sc := range s.comps {
			c := sc.c
			h, v := c.h, c.v
			if single {
				h, v = 1, 1
			}
			for j := range h * v {
				b := &c.coef[((my*v+j/h)*c.bw+mx*h+j%h)*64]
				r.refill()
				if s.ah != 0 {
					if r.bb>>63 != 0 {
						*b |= 1 << s.al
					}
					r.drop(1)
					continue
				}
				sym, ok := r.symbol(sc.dc)
				if !ok {
					return errHuffman
				}
				if sym > 16 {
					return UnsupportedError("excessive DC component")
				}
				if sym > 0 {
					pred[i] += r.extend(int(sym))
				}
				*b = int16(pred[i] << s.al)
			}
		}
		if mcu&63 == 0 && r.overrun() {
			return errShortData
		}
	}
	return nil
}

func progAC(r *bitReader, t *huffTable, b *[64]int16, ss, se int, al uint, eob int) (int, error) {
	if eob > 0 {
		return eob - 1, nil
	}
	for z := ss; z <= se; z++ {
		if r.n < 32 {
			r.refill()
		}
		e := t.lut[r.bb>>(64-lutBits)]
		if e&hFull != 0 {
			r.drop(int(e & 63))
			z += int(e >> 8 & 15)
			if z > se {
				break
			}
			b[unzig[z]&63] = int16(int32(e) >> 16 << al)
			continue
		}
		sym := uint8(e >> 16)
		if e&hSlow != 0 {
			var ok bool
			if sym, ok = r.symbol(t); !ok {
				return 0, errHuffman
			}
		} else {
			r.drop(int(e & 63))
		}
		run, size := int(sym>>4), int(sym&15)
		if size != 0 {
			z += run
			if z > se {
				break
			}
			b[unzig[z]&63] = int16(r.extend(size) << al)
			continue
		}
		if run != 15 {
			n := 1 << run
			if run > 0 {
				n |= int(r.bb >> (64 - run))
				r.drop(run)
			}
			return n - 1, nil
		}
		z += 15
	}
	return 0, nil
}

func refineAC(r *bitReader, t *huffTable, b *[64]int16, ss, se int, al uint, eob int) (int, error) {
	delta := int16(1) << al
	z := ss
	if eob == 0 {
		for ; z <= se; z++ {
			r.refill()
			sym, ok := r.symbol(t)
			if !ok {
				return 0, errHuffman
			}
			run, size := int(sym>>4), sym&15
			v := int16(0)
			switch size {
			case 0:
				if run != 15 {
					eob = 1 << run
					if run > 0 {
						eob |= int(r.bb >> (64 - run))
						r.drop(run)
					}
				}
			case 1:
				v = delta
				if r.bb>>63 == 0 {
					v = -v
				}
				r.drop(1)
			default:
				return 0, FormatError("unexpected Huffman code")
			}
			if eob > 0 {
				break
			}
			z = refineNonZeroes(r, b, z, se, run, delta)
			if z > se {
				if size != 0 {
					return 0, FormatError("too many coefficients")
				}
				break
			}
			if v != 0 {
				b[unzig[z]&63] = v
			}
		}
	}
	if eob > 0 {
		refineNonZeroes(r, b, z, se, -1, delta)
		return eob - 1, nil
	}
	return 0, nil
}

// refineNonZeroes reads a correction bit for every nonzero coefficient until
// it has passed nz zero ones, returning the position of the next zero.
func refineNonZeroes(r *bitReader, b *[64]int16, z, se, nz int, delta int16) int {
	for ; z <= se; z++ {
		c := &b[unzig[z]&63]
		if *c == 0 {
			if nz == 0 {
				break
			}
			nz--
			continue
		}
		if r.n < 1 {
			r.refill()
		}
		if r.bb>>63 != 0 {
			if *c >= 0 {
				*c += delta
			} else {
				*c -= delta
			}
		}
		r.drop(1)
	}
	return z
}
