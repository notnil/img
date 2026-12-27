package main

import (
	"image"
	"io"

	"github.com/notnil/img/qoi"
	xqoi "github.com/xfmoulet/qoi"
)

func init() {
	register(codec{format: "qoi", lib: "notnil/img", ours: true, decode: qoi.Decode, encoders: []encoder{{name: "lossless", fn: qoi.Encode}}})
	register(codec{format: "qoi", lib: "xfmoulet/qoi", decode: xqoi.Decode, encoders: []encoder{
		{name: "lossless", fn: func(w io.Writer, m image.Image) error { return xqoi.Encode(w, m) }}}})
}
