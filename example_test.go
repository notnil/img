package img_test

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"log"

	"github.com/notnil/img/avif"
	"github.com/notnil/img/jpeg"
	_ "github.com/notnil/img/png"
	"github.com/notnil/img/rgb"
	"github.com/notnil/img/webp"
)

func picture() image.Image {
	m := image.NewRGBA(image.Rect(0, 0, 64, 48))
	for y := range 48 {
		for x := range 64 {
			m.SetRGBA(x, y, color.RGBA{uint8(4 * x), uint8(5 * y), 128, 255})
		}
	}
	return m
}

// Importing a package is enough for image.Decode to recognize its format.
func Example() {
	var file bytes.Buffer
	if err := webp.Encode(&file, picture(), nil); err != nil {
		log.Fatal(err)
	}

	m, format, err := image.Decode(&file)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(format, m.Bounds().Size())
	// Output: webp (64,48)
}

// Every package has the same functions, so converting is decoding with one and
// encoding with another.
func Example_convert() {
	var in, out bytes.Buffer
	if err := jpeg.Encode(&in, picture(), &jpeg.Options{Quality: 90}); err != nil {
		log.Fatal(err)
	}

	m, err := jpeg.Decode(&in)
	if err != nil {
		log.Fatal(err)
	}
	if err := avif.Encode(&out, m, &avif.Options{Quality: 60}); err != nil {
		log.Fatal(err)
	}

	config, err := avif.DecodeConfig(&out)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(config.Width, config.Height)
	// Output: 64 48
}

// Photos usually decode to YCbCr with color at half the resolution. Package rgb
// interpolates it.
func Example_smoothColor() {
	var file bytes.Buffer
	if err := jpeg.Encode(&file, picture(), nil); err != nil {
		log.Fatal(err)
	}
	m, err := jpeg.DecodeBytes(file.Bytes())
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%T becomes %T\n", m, rgb.Convert(m))
	// Output: *image.YCbCr becomes *image.RGBA
}
