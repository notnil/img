package main

import (
	"image"
	"io"

	gavif "github.com/gen2brain/gav1d/avif"
	"github.com/notnil/img/avif"
)

func init() {
	register(codec{format: "avif", lib: "notnil/img", ours: true, decode: avif.Decode})
	register(codec{format: "avif", lib: "gen2brain/gav1d", decode: func(r io.Reader) (image.Image, error) {
		return gavif.Decode(r, gavif.Options{ToYCbCr: true})
	}})
}
