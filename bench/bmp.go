package main

import (
	"image"
	"io"

	"github.com/notnil/img/bmp"
	mbmp "github.com/sergeymakinen/go-bmp"
	xbmp "golang.org/x/image/bmp"
)

func init() {
	register(codec{format: "bmp", lib: "notnil/img", ours: true, decode: bmp.Decode, encoders: []encoder{{name: "lossless", fn: bmp.Encode}}})
	register(codec{format: "bmp", lib: "x/image/bmp", decode: xbmp.Decode, encoders: []encoder{{name: "lossless", fn: xbmp.Encode}}})
	register(codec{format: "bmp", lib: "sergeymakinen/go-bmp", decode: mbmp.Decode, encoders: []encoder{
		{name: "lossless", fn: func(w io.Writer, m image.Image) error { return mbmp.Encode(w, m) }}}})
}
