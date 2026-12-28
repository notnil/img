# img

Image encoders and decoders in pure Go: PNG, JPEG, QOI, BMP, TIFF, GIF, WebP,
AVIF, JPEG XL and HEIC. No cgo, no dependencies outside the standard library.

```
go get github.com/notnil/img
```

Each format is a package of its own with the same functions. The decoders
register themselves with the standard `image` package.

```go
import (
	"github.com/notnil/img/avif"
	"github.com/notnil/img/jpeg"
)

m, err := jpeg.Decode(r) // or jpeg.DecodeBytes(data)
...
err = avif.Encode(w, m, &avif.Options{Quality: 60})
```

## Vector instructions

The hot loops have versions for AVX2 written with the experimental
`simd/archsimd` package of Go. Turn them on when you build:

```
GOEXPERIMENT=simd go build ./...
```

Without that setting, on processors without AVX2 and on other architectures the
same code runs in plain Go. Both builds produce the same pixels and the same
files, bit for bit. The build tag `nosimd` forces plain Go.

Large images are split over goroutines. The output does not depend on how many.

Encoders and decoders keep their scratch buffers in `sync.Pool`s, so repeated
calls allocate little more than the result.

## Colour

Decoders return the kind of image that a file holds. For most photographs that
is `*image.YCbCr`, often with colour at half the resolution. Package `rgb` turns
it into RGB and interpolates the colour, as browsers and the C libraries do:

```go
m, err := heic.Decode(r)
...
picture := rgb.Convert(m)
```

## Formats

| Package | Decoder | Encoder | Not supported |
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

HEIC and HEVC are covered by patents that may need a licence in your country.
This library grants none.

## Speed and compression

[BENCHMARKS.md](BENCHMARKS.md) compares every codec with the fastest Go
packages for the same format, on the same five images, by time, allocations,
file size and quality. It starts with a summary of where this library wins and
where it loses.

## Tests

The encoders and decoders are checked against independent C libraries: libpng,
libjpeg-turbo, libtiff, libwebp, dav1d, libavif, libjxl and libheif. The vector
kernels are compared with their plain Go versions on random input, and every
decoder has a fuzz test.

```
go test ./...
IMG_CORPUS=path/to/codec-corpus go test ./...   # github.com/imazen/codec-corpus
go test -fuzz FuzzDecode ./webp
cd bench && go run ./verify -format webp FILES  # needs pillow, imagecodecs and pillow_heif
```

## Licence

Apache 2.0. Some tables come from other projects; see [THIRD_PARTY](THIRD_PARTY).
