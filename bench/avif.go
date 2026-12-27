package main

import (
	"image"
	"io"

	gavif "github.com/gen2brain/gav1d/avif"
	"github.com/notnil/img/avif"
)

func init() {
	ours := func(o avif.Options) func(io.Writer, image.Image) error {
		return func(w io.Writer, m image.Image) error { return avif.Encode(w, m, &o) }
	}
	register(codec{format: "avif", lib: "notnil/img", ours: true, decode: avif.Decode, encoders: []encoder{
		{name: "q60", lossy: true, fn: ours(avif.Options{Quality: 60})},
		{name: "q80", lossy: true, fn: ours(avif.Options{Quality: 80})},
		{name: "q60 fast", lossy: true, fn: ours(avif.Options{Quality: 60, Effort: 1})},
		{name: "q60 best", lossy: true, fn: ours(avif.Options{Quality: 60, Effort: 3})},
		{name: "lossless", fn: ours(avif.Options{Lossless: true})},
	}})
	gav := func(o gavif.EncodeOptions) func(io.Writer, image.Image) error {
		return func(w io.Writer, m image.Image) error { return gavif.Encode(w, m, o) }
	}
	register(codec{format: "avif", lib: "gen2brain/gav1d", decode: func(r io.Reader) (image.Image, error) {
		return gavif.Decode(r, gavif.Options{ToYCbCr: true})
	}, encoders: []encoder{
		{name: "q60", lossy: true, fn: gav(gavif.EncodeOptions{Quality: 60, Speed: 6})},
		{name: "q80", lossy: true, fn: gav(gavif.EncodeOptions{Quality: 80, Speed: 6})},
	}})
}
