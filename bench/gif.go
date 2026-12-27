package main

import (
	"image"
	"image/draw"
	stdgif "image/gif"
	"io"

	"github.com/notnil/img/gif"
)

func init() {
	ours := func(o *gif.Options) func(io.Writer, image.Image) error {
		return func(w io.Writer, m image.Image) error { return gif.Encode(w, m, o) }
	}
	// The standard library always dithers unless told otherwise, and always
	// uses a fixed palette.
	register(codec{format: "gif", lib: "notnil/img", ours: true, decode: gif.Decode, encoders: []encoder{
		{name: "nodither", lossy: true, fn: ours(nil)},
		{name: "dither", lossy: true, fn: ours(&gif.Options{Dither: true})},
	}})
	register(codec{format: "gif", lib: "image/gif", decode: stdgif.Decode, encoders: []encoder{
		{name: "nodither", lossy: true, fn: func(w io.Writer, m image.Image) error {
			return stdgif.Encode(w, m, &stdgif.Options{NumColors: 256, Drawer: draw.Src})
		}},
		{name: "dither", lossy: true, fn: func(w io.Writer, m image.Image) error { return stdgif.Encode(w, m, nil) }},
	}})
}
