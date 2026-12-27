package main

import (
	"image"
	"io"

	"github.com/notnil/img/tiff"
	xtiff "golang.org/x/image/tiff"
)

func init() {
	ours := func(o *tiff.Options) func(io.Writer, image.Image) error {
		return func(w io.Writer, m image.Image) error { return tiff.Encode(w, m, o) }
	}
	theirs := func(o *xtiff.Options) func(io.Writer, image.Image) error {
		return func(w io.Writer, m image.Image) error { return xtiff.Encode(w, m, o) }
	}
	register(codec{format: "tiff", lib: "notnil/img", ours: true, decode: tiff.Decode, encoders: []encoder{
		{name: "none", fn: ours(nil)},
		{name: "deflate", fn: ours(&tiff.Options{Compression: tiff.Deflate, Predictor: true})},
		{name: "lzw", fn: ours(&tiff.Options{Compression: tiff.LZW, Predictor: true})},
	}})
	// x/image/tiff has no LZW encoder.
	register(codec{format: "tiff", lib: "x/image/tiff", decode: xtiff.Decode, encoders: []encoder{
		{name: "none", fn: theirs(nil)},
		{name: "deflate", fn: theirs(&xtiff.Options{Compression: xtiff.Deflate, Predictor: true})},
	}})
}
