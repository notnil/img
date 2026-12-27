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
	register(codec{format: "webp", lib: "notnil/img", ours: true, decode: webp.Decode})
	register(codec{format: "webp", lib: "deepteams/webp", decode: dwebp.Decode})
	register(codec{format: "webp", lib: "gen2brain/vpx", decode: func(r io.Reader) (image.Image, error) { return vwebp.Decode(r) }})
	register(codec{format: "webp", lib: "x/image/webp", decode: xwebp.Decode})
}
