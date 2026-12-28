# img

Fast image encoders and decoders for Go, in pure Go. Ten formats, one API, no
cgo and no dependencies outside the standard library.

**PNG · JPEG · QOI · BMP · TIFF · GIF · WebP · AVIF · JPEG XL · HEIC**

Go programs that need modern image formats, or fast versions of the old ones,
often wrap C libraries. That complicates builds, cross compiling and deployment.
This library removes the need for them:

- **Every format decodes and encodes.** That includes AVIF, JPEG XL and HEIC,
  lossy and lossless.
- **It is fast.** It beats the fastest pure Go package we know of in 219 of 227
  [benchmark comparisons](BENCHMARKS.md), using AVX2 and all your cores.
- **It fits the standard library.** Everything works with `image.Image`, and
  `image.Decode` recognizes all ten formats.
- **It is tested against the C libraries**, and every decoder is fuzzed.

## Install

```
go get github.com/notnil/img
```

This needs Go 1.27 or later. Build with `GOEXPERIMENT=simd` for
[full speed](#simd).

## Use

### With the standard `image` package

Import the formats you want. They register themselves, so `image.Decode` and
`image.DecodeConfig` find the right decoder:

```go
import (
	"image"

	_ "github.com/notnil/img/avif"
	_ "github.com/notnil/img/heic"
	_ "github.com/notnil/img/jpeg"
	_ "github.com/notnil/img/webp"
)

m, format, err := image.Decode(r)
```

Import these packages instead of `image/png`, `image/jpeg` or `image/gif`, not
next to them. If two decoders register the same format, `image.Decode` uses
whichever comes first.

### One format at a time

Each format is its own package, and all of them have the same functions:
`Decode`, `DecodeBytes`, `DecodeConfig` and `Encode`. This converts a JPEG to
AVIF:

```go
m, err := jpeg.Decode(r)
if err != nil {
	return err
}
return avif.Encode(w, m, &avif.Options{Quality: 60})
```

Pass `nil` for the default options. QOI and BMP have none, so their `Encode`
takes only the writer and the image. For animations and files with several
pages, use `gif.DecodeAll`, `gif.EncodeAll`, `jxl.DecodeAll` and
`tiff.DecodeAll`.

### Smooth color

Photographs usually decode to `*image.YCbCr`, often with color at half the
resolution, because that is what the file holds. To get RGB with the color
interpolated, as browsers do it, use the `rgb` package:

```go
picture := rgb.Convert(m)
```

## Formats

| Package | Decodes | Encodes | Not supported |
|---|---|---|---|
| `png` | everything in the standard | three levels | APNG frames after the first |
| `jpeg` | baseline, extended, progressive | baseline and progressive, optimized tables | arithmetic coding, 12 bits, lossless, truncated progressive files |
| `qoi` | everything | everything | |
| `bmp` | 1 to 32 bits, bit fields, RLE4, RLE8 | 8, 24 and 32 bits | embedded JPEG and PNG |
| `tiff` | strips and tiles, 1 to 32 bits, LZW, Deflate, PackBits, CCITT, JPEG, BigTIFF, pages | uncompressed, LZW, Deflate, PackBits, CCITT Group 4 | floating point, CIELab, LogLuv |
| `gif` | everything, with animation | derived palettes, animation | |
| `webp` | lossy, lossless, alpha | lossy, lossless, alpha | animation beyond the first frame |
| `avif` | all AV1 profiles, 8 to 12 bits, grids, alpha, film grain | lossy, lossless, alpha, 8 and 10 bits | inter prediction, animation beyond the first frame |
| `jxl` | lossy, lossless, animation, patches, splines, noise | lossy, lossless, alpha | JPEG reconstruction, animation when encoding |
| `heic` | main and range extension profiles, 8 to 16 bits, grids, alpha | lossy, lossless, alpha, 8 and 10 bits | inter prediction, overlays, screen content coding |

Embedded ICC profiles are not applied, except in lossy JPEG XL files.

## Speed

Median speed compared with the fastest other pure Go package we know of for the
same format, setting and image. 2x means half the time.

| Format | Decode | Encode |
|---|---:|---:|
| PNG | 2.7x | 3.8x |
| JPEG | 3.0x | 2.3x |
| QOI | 1.8x | 15.3x |
| BMP | 4.1x | 4.0x |
| TIFF | 9.1x | 1.1x |
| GIF | 2.2x | 32.4x |
| WebP | 1.6x | 3.4x |
| AVIF | 1.3x | 2.1x |
| JPEG XL | 1.8x | 5.8x |
| HEIC | 2.7x | 6.1x |

These are results on five images, with 4 virtual CPUs and SIMD on. Scratch
buffers are reused, so repeated calls allocate little beyond the result.

It does not win everywhere. Uncompressed TIFF encoding is slower on opaque
images, WebP decoding is slightly slower in a few cases, and the first call
often allocates more than other packages. [BENCHMARKS.md](BENCHMARKS.md) has
every number, including memory, file size, quality and all the losses.

### SIMD

The hot loops have AVX2 versions, written with Go's experimental
`simd/archsimd` package. Turn them on when you build:

```
GOEXPERIMENT=simd go build ./...
```

Without that setting, or on processors without AVX2, the same code runs in plain
Go. That includes ARM. Pixels and files are identical bit for bit either way,
and they do not depend on the number of goroutines. The build tag `nosimd`
forces plain Go.

## Tests

Decoders and encoders are checked against libpng, libjpeg-turbo, libtiff,
libwebp, dav1d, libavif, libjxl and libheif. The SIMD code is compared with the
plain Go code on random input, and every decoder has a fuzz test.

```
go test ./...
IMG_CORPUS=path/to/codec-corpus go test ./...   # github.com/imazen/codec-corpus
go test -fuzz FuzzDecode ./webp
cd bench && go run ./verify -format webp FILES  # needs pillow, imagecodecs and pillow_heif
```

## Licence

Apache 2.0. Some tables and code come from other projects; see
[THIRD_PARTY](THIRD_PARTY).

HEIC and HEVC are covered by patents that may need a licence in your country.
This library grants none.
