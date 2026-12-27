package main

import (
	"image"
	stdpng "image/png"
	"io"

	"github.com/notnil/img/png"
	wpng "github.com/woozymasta/png"
)

func init() {
	ours := func(l png.Level) func(io.Writer, image.Image) error {
		return func(w io.Writer, m image.Image) error { return png.Encode(w, m, &png.Options{Level: l}) }
	}
	register(codec{format: "png", lib: "notnil/img", ours: true, decode: png.Decode, encoders: []encoder{
		{name: "fast", fn: ours(png.Fast)}, {name: "default", fn: ours(png.Default)}, {name: "best", fn: ours(png.Best)},
	}})
	std := func(l stdpng.CompressionLevel) func(io.Writer, image.Image) error {
		return (&stdpng.Encoder{CompressionLevel: l}).Encode
	}
	register(codec{format: "png", lib: "image/png", decode: stdpng.Decode, encoders: []encoder{
		{name: "fast", fn: std(stdpng.BestSpeed)}, {name: "default", fn: std(stdpng.DefaultCompression)}, {name: "best", fn: std(stdpng.BestCompression)},
	}})
	wz := func(l wpng.CompressionLevel) func(io.Writer, image.Image) error {
		return (&wpng.Encoder{CompressionLevel: l}).Encode
	}
	register(codec{format: "png", lib: "WoozyMasta/png", decode: wpng.Decode, encoders: []encoder{
		{name: "fast", fn: wz(wpng.BestSpeed)}, {name: "default", fn: wz(wpng.DefaultCompression)}, {name: "best", fn: wz(wpng.BestCompression)},
	}})
}
