package bmff

import (
	"encoding/binary"
	"io"
)

// Picture is a coded still picture to put in a file.
type Picture struct {
	Codec     string // item type, "av01" or "hvc1"
	ConfigBox string // "av1C" or "hvcC"
	Config    []byte
	Data      []byte
	W, H      int
	Pad       [2]int // columns on the right and lines at the bottom to cut off
	Depth     int
	Channels  int

	// Colour description code points.
	Primaries, Transfer, Matrix int
	FullRange                   bool
}

type builder struct{ b []byte }

func (w *builder) u8(v ...int) {
	for _, x := range v {
		w.b = append(w.b, byte(x))
	}
}
func (w *builder) u16(v int)    { w.b = binary.BigEndian.AppendUint16(w.b, uint16(v)) }
func (w *builder) u32(v int)    { w.b = binary.BigEndian.AppendUint32(w.b, uint32(v)) }
func (w *builder) str(s string) { w.b = append(w.b, s...) }

// box writes a box whose content fn adds.
func (w *builder) box(typ string, fn func()) {
	at := len(w.b)
	w.u32(0)
	w.str(typ)
	fn()
	binary.BigEndian.PutUint32(w.b[at:], uint32(len(w.b)-at))
}

func (w *builder) full(typ string, version, flags int, fn func()) {
	w.box(typ, func() {
		w.u32(version<<24 | flags)
		fn()
	})
}

// Write writes a file with one picture and, if alpha is not nil, its opacity.
func Write(out io.Writer, brand string, compatible []string, pic Picture, alpha *Picture) error {
	items := []*Picture{&pic}
	if alpha != nil {
		items = append(items, alpha)
	}
	w := &builder{}
	w.box("ftyp", func() {
		w.str(brand)
		w.u32(0)
		for _, c := range compatible {
			w.str(c)
		}
	})
	var offsets [2]int
	w.full("meta", 0, 0, func() {
		w.full("hdlr", 0, 0, func() {
			w.u32(0)
			w.str("pict")
			w.b = append(w.b, make([]byte, 13)...)
		})
		w.full("pitm", 0, 0, func() { w.u16(1) })
		w.full("iloc", 0, 0, func() {
			w.u8(0x44, 0)
			w.u16(len(items))
			for i, it := range items {
				w.u16(i + 1)
				w.u16(0)
				w.u16(1)
				offsets[i] = len(w.b)
				w.u32(0)
				w.u32(len(it.Data))
			}
		})
		w.full("iinf", 0, 0, func() {
			w.u16(len(items))
			for i, it := range items {
				w.full("infe", 2, 0, func() {
					w.u16(i + 1)
					w.u16(0)
					w.str(it.Codec)
					w.str([2]string{"Color", "Alpha"}[i] + "\x00")
				})
			}
		})
		if alpha != nil {
			w.full("iref", 0, 0, func() {
				w.box("auxl", func() {
					w.u16(2)
					w.u16(1)
					w.u16(1)
				})
			})
		}
		w.box("iprp", func() {
			// Both items share the size, which comes first.
			var assoc [2][]int
			n := 0
			add := func(i, essential int) {
				n++
				assoc[i] = append(assoc[i], essential<<7|n)
			}
			w.box("ipco", func() {
				w.full("ispe", 0, 0, func() { w.u32(pic.W); w.u32(pic.H) })
				add(0, 0)
				assoc[1] = append(assoc[1], 1)
				for i, it := range items {
					w.full("pixi", 0, 0, func() {
						w.u8(it.Channels)
						for range it.Channels {
							w.u8(it.Depth)
						}
					})
					add(i, 0)
					w.box(it.ConfigBox, func() { w.b = append(w.b, it.Config...) })
					add(i, 1)
					if it.Pad != [2]int{} {
						w.box("clap", func() {
							for k, size := range [2]int{it.W, it.H} {
								w.u32(size - it.Pad[k])
								w.u32(1)
							}
							for _, p := range it.Pad {
								w.u32(-p) // from centre to centre, in halves
								w.u32(2)
							}
						})
						add(i, 1)
					}
					if i == 0 {
						w.box("colr", func() {
							w.str("nclx")
							w.u16(it.Primaries)
							w.u16(it.Transfer)
							w.u16(it.Matrix)
							w.u8(b2i(it.FullRange) << 7)
						})
						add(i, 0)
					} else {
						w.full("auxC", 0, 0, func() { w.str("urn:mpeg:mpegB:cicp:systems:auxiliary:alpha\x00") })
						add(i, 1)
					}
				}
			})
			w.full("ipma", 0, 0, func() {
				w.u32(len(items))
				for i := range items {
					w.u16(i + 1)
					w.u8(len(assoc[i]))
					w.u8(assoc[i]...)
				}
			})
		})
	})
	// The opacity comes first, as readers want both to show anything.
	size := 8
	for i := len(items) - 1; i >= 0; i-- {
		binary.BigEndian.PutUint32(w.b[offsets[i]:], uint32(len(w.b)+size))
		size += len(items[i].Data)
	}
	w.u32(size)
	w.str("mdat")
	if _, err := out.Write(w.b); err != nil {
		return err
	}
	for i := len(items) - 1; i >= 0; i-- {
		if _, err := out.Write(items[i].Data); err != nil {
			return err
		}
	}
	return nil
}
