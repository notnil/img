package main

import (
	"image"
	stdjpeg "image/jpeg"
	"io"

	"github.com/gen2brain/jpegn"
	"github.com/notnil/img/jpeg"
)

func init() {
	ours := func(o jpeg.Options) func(io.Writer, image.Image) error {
		return func(w io.Writer, m image.Image) error { return jpeg.Encode(w, m, &o) }
	}
	register(codec{format: "jpeg", lib: "notnil/img", ours: true, decode: jpeg.Decode, encoders: []encoder{
		{name: "q75", lossy: true, fn: ours(jpeg.Options{Quality: 75})},
		{name: "q90", lossy: true, fn: ours(jpeg.Options{Quality: 90})},
		{name: "q90 optimized", lossy: true, fn: ours(jpeg.Options{Quality: 90, Optimize: true})},
		{name: "q90 progressive", lossy: true, fn: ours(jpeg.Options{Quality: 90, Progressive: true})},
	}})
	std := func(q int) func(io.Writer, image.Image) error {
		return func(w io.Writer, m image.Image) error { return stdjpeg.Encode(w, m, &stdjpeg.Options{Quality: q}) }
	}
	register(codec{format: "jpeg", lib: "image/jpeg", decode: stdjpeg.Decode, encoders: []encoder{
		{name: "q75", lossy: true, fn: std(75)}, {name: "q90", lossy: true, fn: std(90)},
	}})
	jn := func(o jpegn.EncodeOptions) func(io.Writer, image.Image) error {
		o.Subsampling = jpegn.Subsample420
		return func(w io.Writer, m image.Image) error { return jpegn.Encode(w, m, &o) }
	}
	register(codec{format: "jpeg", lib: "gen2brain/jpegn", decode: func(r io.Reader) (image.Image, error) { return jpegn.Decode(r) }, encoders: []encoder{
		{name: "q75", lossy: true, fn: jn(jpegn.EncodeOptions{Quality: 75})},
		{name: "q90", lossy: true, fn: jn(jpegn.EncodeOptions{Quality: 90})},
		{name: "q90 optimized", lossy: true, fn: jn(jpegn.EncodeOptions{Quality: 90, OptimizeCoding: true})},
		{name: "q90 progressive", lossy: true, fn: jn(jpegn.EncodeOptions{Quality: 90, Progressive: true})},
	}})
}
