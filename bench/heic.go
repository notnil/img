package main

import (
	"image"
	"io"

	href "github.com/gen2brain/h265/heic"
	"github.com/notnil/img/heic"
)

func init() {
	ours := func(o heic.Options) func(io.Writer, image.Image) error {
		return func(w io.Writer, m image.Image) error { return heic.Encode(w, m, &o) }
	}
	register(codec{format: "heic", lib: "notnil/img", ours: true, decode: heic.Decode, encoders: []encoder{
		{name: "q50", lossy: true, fn: ours(heic.Options{Quality: 50})},
		{name: "q75", lossy: true, fn: ours(heic.Options{Quality: 75})},
		{name: "q50 fast", lossy: true, fn: ours(heic.Options{Quality: 50, Effort: 1})},
		{name: "q50 best", lossy: true, fn: ours(heic.Options{Quality: 50, Effort: 3})},
		{name: "lossless", fn: ours(heic.Options{Lossless: true})},
	}})
	register(codec{format: "heic", lib: "notnil/img to RGB", ours: true, lossy: true, decode: toRGB(heic.Decode)})
	rival := func(o href.EncodeOptions) func(io.Writer, image.Image) error {
		return func(w io.Writer, m image.Image) error { return href.Encode(w, m, o) }
	}
	register(codec{format: "heic", lib: "gen2brain/h265", decode: func(r io.Reader) (image.Image, error) { return href.Decode(r) }, encoders: []encoder{
		{name: "q50", lossy: true, fn: rival(href.EncodeOptions{Quality: 50})},
		{name: "q75", lossy: true, fn: rival(href.EncodeOptions{Quality: 75})},
		{name: "lossless", fn: rival(href.EncodeOptions{Lossless: true})},
	}})
}
