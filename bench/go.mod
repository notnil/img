module github.com/notnil/img/bench

go 1.27.5

require (
	github.com/deepteams/webp v1.2.9
	github.com/gen2brain/gav1d v0.4.1
	github.com/gen2brain/h265 v0.3.4
	github.com/gen2brain/jpegn v0.7.2
	github.com/gen2brain/jxl v0.2.3
	github.com/gen2brain/vpx v0.4.1
	github.com/kovidgoyal/jxl v0.0.0-20261221082836-493582abae12
	github.com/notnil/img v0.0.0
	github.com/sergeymakinen/go-bmp v1.0.0
	github.com/woozymasta/png v1.3.0
	github.com/xfmoulet/qoi v0.2.0
	golang.org/x/image v0.49.0
)

require github.com/klauspost/compress v1.20.5 // indirect

replace github.com/notnil/img => ../
