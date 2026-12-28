package main

import (
	"image"
	"io"

	href "github.com/gen2brain/h265/heic"
	"github.com/notnil/img/heic"
)

func init() {
	register(codec{format: "heic", lib: "notnil/img", ours: true, decode: heic.Decode})
	register(codec{format: "heic", lib: "gen2brain/h265", decode: func(r io.Reader) (image.Image, error) { return href.Decode(r) }})
}
