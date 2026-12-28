package main

import (
	"image"
	"io"

	gjxl "github.com/gen2brain/jxl"
	kjxl "github.com/kovidgoyal/jxl"
	"github.com/notnil/img/jxl"
)

func init() {
	ours := func(o jxl.Options) func(io.Writer, image.Image) error {
		return func(w io.Writer, m image.Image) error { return jxl.Encode(w, m, &o) }
	}
	register(codec{format: "jxl", lib: "notnil/img", ours: true, decode: jxl.Decode, encoders: []encoder{
		{name: "q90", lossy: true, fn: ours(jxl.Options{Quality: 90})},
		{name: "q90 fast", lossy: true, fn: ours(jxl.Options{Quality: 90, Effort: 1})},
		{name: "lossless", fn: ours(jxl.Options{Lossless: true})},
		{name: "lossless fast", fn: ours(jxl.Options{Lossless: true, Effort: 1})},
		{name: "lossless best", fn: ours(jxl.Options{Lossless: true, Effort: 3})},
	}})
	gen := func(o gjxl.EncodeOptions) func(io.Writer, image.Image) error {
		return func(w io.Writer, m image.Image) error { return gjxl.Encode(w, m, o) }
	}
	register(codec{format: "jxl", lib: "gen2brain/jxl", decode: func(r io.Reader) (image.Image, error) {
		return gjxl.Decode(r)
	}, encoders: []encoder{
		{name: "q90", lossy: true, fn: gen(gjxl.EncodeOptions{Quality: 90})},
		{name: "lossless", fn: gen(gjxl.EncodeOptions{Lossless: true})},
	}})
	kovid := func(o kjxl.EncodeOptions) func(io.Writer, image.Image) error {
		return func(w io.Writer, m image.Image) error { return kjxl.Encode(w, m, o) }
	}
	register(codec{format: "jxl", lib: "kovidgoyal/jxl", decode: func(r io.Reader) (image.Image, error) {
		return kjxl.Decode(r)
	}, encoders: []encoder{
		{name: "q90", lossy: true, fn: kovid(kjxl.EncodeOptions{Quality: 90})},
		{name: "q90 fast", lossy: true, fn: kovid(kjxl.EncodeOptions{Quality: 90, Effort: 1})},
		{name: "lossless", fn: kovid(kjxl.EncodeOptions{Lossless: true})},
		{name: "lossless fast", fn: kovid(kjxl.EncodeOptions{Lossless: true, Effort: 1})},
	}})
}
