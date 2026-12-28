package main

import (
	"image"
	"io"

	dwebp "github.com/deepteams/webp"
	vwebp "github.com/gen2brain/vpx/webp"
	"github.com/notnil/img/webp"
	xwebp "golang.org/x/image/webp"
)

func init() {
	ours := func(o *webp.Options) func(io.Writer, image.Image) error {
		return func(w io.Writer, m image.Image) error { return webp.Encode(w, m, o) }
	}
	register(codec{format: "webp", lib: "notnil/img", ours: true, decode: webp.Decode, encoders: []encoder{
		{name: "q75", lossy: true, fn: ours(&webp.Options{Quality: 75})},
		{name: "q90", lossy: true, fn: ours(&webp.Options{Quality: 90})},
		{name: "q75 fast", lossy: true, fn: ours(&webp.Options{Quality: 75, Effort: 1})},
		{name: "q75 best", lossy: true, fn: ours(&webp.Options{Quality: 75, Effort: 3})},
		{name: "lossless", fn: ours(&webp.Options{Lossless: true})},
		{name: "lossless fast", fn: ours(&webp.Options{Lossless: true, Effort: 1})},
		{name: "lossless best", fn: ours(&webp.Options{Lossless: true, Effort: 3})},
	}})
	register(codec{format: "webp", lib: "notnil/img to RGB", ours: true, lossy: true, decode: toRGB(webp.Decode)})
	vpx := func(q int) func(io.Writer, image.Image) error {
		return func(w io.Writer, m image.Image) error {
			return vwebp.Encode(w, m, vwebp.EncodeOptions{Quality: q, Method: -1})
		}
	}
	deep := func(o dwebp.EncoderOptions) func(io.Writer, image.Image) error {
		d := dwebp.DefaultOptions()
		d.Lossless, d.Exact, d.Quality, d.Method = o.Lossless, o.Exact, o.Quality, o.Method
		o = *d
		return func(w io.Writer, m image.Image) error { return dwebp.Encode(w, m, &o) }
	}
	register(codec{format: "webp", lib: "deepteams/webp", decode: dwebp.Decode, encoders: []encoder{
		{name: "q75", lossy: true, fn: deep(dwebp.EncoderOptions{Quality: 75, Method: 4})},
		{name: "q90", lossy: true, fn: deep(dwebp.EncoderOptions{Quality: 90, Method: 4})},
		{name: "lossless", fn: deep(dwebp.EncoderOptions{Lossless: true, Exact: true, Quality: 75, Method: 4})},
	}})
	register(codec{format: "webp", lib: "gen2brain/vpx", decode: func(r io.Reader) (image.Image, error) { return vwebp.Decode(r) }, encoders: []encoder{
		{name: "q75", lossy: true, fn: vpx(75)},
		{name: "q90", lossy: true, fn: vpx(90)},
		{name: "lossless", fn: func(w io.Writer, m image.Image) error {
			return vwebp.Encode(w, m, vwebp.EncodeOptions{Lossless: true, Method: -1, Exact: true})
		}},
	}})
	register(codec{format: "webp", lib: "x/image/webp", decode: xwebp.Decode})
}
