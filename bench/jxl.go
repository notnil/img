package main

import (
	"image"
	"io"

	gjxl "github.com/gen2brain/jxl"
	"github.com/notnil/img/jxl"
)

func init() {
	register(codec{format: "jxl", lib: "notnil/img", ours: true, decode: jxl.Decode})
	gen := func(o gjxl.EncodeOptions) func(io.Writer, image.Image) error {
		return func(w io.Writer, m image.Image) error { return gjxl.Encode(w, m, o) }
	}
	register(codec{format: "jxl", lib: "gen2brain/jxl", decode: func(r io.Reader) (image.Image, error) {
		return gjxl.Decode(r)
	}, encoders: []encoder{
		{name: "q90", lossy: true, fn: gen(gjxl.EncodeOptions{Quality: 90})},
		{name: "lossless", fn: gen(gjxl.EncodeOptions{Lossless: true})},
	}})
}
