# Benchmarks

Every codec of this library against the fastest pure Go packages for the same
format that we know of, on the same five images.

- Machine: 4 virtual CPUs of an Intel Xeon (Sapphire Rapids) at 2.1 GHz, 15 GB
  of memory, Linux. Go 1.27.5, amd64, built with `GOEXPERIMENT=simd`.
- All libraries may use all processors. Times are medians over at least three
  runs and half a second. The machine is a shared one, so differences of a few
  per cent mean nothing.
- Images: `kodim23` (768x512 photo), `clic` (2.8 megapixel photo),
  `mosaic11mp` (11 megapixel photo mosaic), `screenshot` (5.6 megapixel desktop)
  and `gui-alpha` (1.5 megapixel interface with transparency).
- Decoders all read the same files, which independent C encoders made: libpng,
  libjpeg-turbo, libtiff, libwebp, libaom, libjxl and x265 among them.
- Decoders of lossy files return either YCbCr with the chroma of the file, or
  RGB with interpolated chroma, which takes more time and memory and is closer
  to the original. Each is compared with its own kind: `notnil/img` returns
  YCbCr, and `notnil/img to RGB` adds the conversion of the `rgb` package.
- Files from the encoders are decoded with the C libraries to measure their
  quality, so an error in our own decoder cannot hide one in the encoder. PSNR
  is over RGB; SSIM is the mean over luma in windows of 8x8.
- Settings with the same name ask for the same nominal quality, but packages
  understand a quality differently. Judge size and quality together.
- Encoders write to memory that is set aside before. For opaque pictures the
  uncompressed TIFF files of x/image hold an alpha channel that ours leave out:
  theirs are copied as they are, ours are a quarter smaller.

Repeat it with

```
cd bench
pip install pillow imagecodecs pillow_heif
GOEXPERIMENT=simd go run . -images DIR -json result.json
python3 report.py result.json > ../BENCHMARKS.md
```

## Summary

Speed is that of this library over the fastest other one for the same setting and image.

| Operation | Fastest in | Median speed | Range |
|---|---:|---:|---:|
| AVIF decode | 9 of 10 | 1.2x | 0.97x to 2.2x |
| AVIF encode | 10 of 10 | 2.0x | 1.69x to 6.3x |
| BMP decode | 4 of 4 | 2.9x | 2.80x to 3.8x |
| BMP encode | 4 of 4 | 5.8x | 3.46x to 7.4x |
| GIF decode | 5 of 5 | 2.2x | 1.51x to 3.8x |
| GIF encode | 10 of 10 | 32.4x | 5.93x to 128.9x |
| HEIC encode | 10 of 10 | 4.8x | 3.01x to 6.9x |
| HEIC decode | 10 of 10 | 2.5x | 2.19x to 4.2x |
| JPEG decode | 15 of 15 | 2.3x | 1.17x to 5.3x |
| JPEG encode | 19 of 20 | 2.1x | 1.00x to 3.3x |
| JPEG XL decode | 10 of 10 | 1.8x | 1.30x to 2.5x |
| JPEG XL encode | 20 of 20 | 5.8x | 1.98x to 15.1x |
| PNG decode | 5 of 5 | 2.7x | 2.44x to 3.7x |
| PNG encode | 14 of 15 | 3.8x | 1.00x to 19.5x |
| QOI decode | 5 of 5 | 1.8x | 1.68x to 2.4x |
| QOI encode | 4 of 4 | 15.3x | 5.22x to 43.7x |
| TIFF decode | 20 of 20 | 7.1x | 2.35x to 12.4x |
| TIFF encode | 5 of 10 | 1.0x | 0.46x to 2.5x |
| WebP decode | 25 of 25 | 1.6x | 1.06x to 9.4x |
| WebP encode | 15 of 15 | 3.5x | 1.20x to 9.1x |

## Losses

Every case where another library is more than 3% faster, or makes a file that is smaller at the same quality or better. Lossless files count when they are more than 0.5% smaller.

| Operation | Setting | Image | What | Ours | Best other | Library |
|---|---|---|---|---:|---:|---|
| AVIF decode | q60 | mosaic11mp | time | 99.7 ms | 96.4 ms | gen2brain/gav1d |
| PNG encode | fast | kodim23 | size | 610.7 kB | 592.7 kB | WoozyMasta/png |
| PNG encode | fast | screenshot | size | 1254.3 kB | 1229.1 kB | WoozyMasta/png |
| TIFF encode | none | clic | time | 1.43 ms | 1.20 ms | x/image/tiff |
| TIFF encode | none | kodim23 | time | 0.20 ms | 0.09 ms | x/image/tiff |
| TIFF encode | none | mosaic11mp | time | 6.95 ms | 5.52 ms | x/image/tiff |
| TIFF encode | none | screenshot | time | 2.75 ms | 2.55 ms | x/image/tiff |

Memory: cases where this library allocates more than 1.5 times as much as the leanest other one, and by how much. Repeated calls reuse buffers; the first call has none to reuse.

| Repeated calls | Cases | MB more |
|---|---:|---:|
| GIF encode | 1 of 10 | 1.1 to 1.1 |
| JPEG encode | 1 of 20 | 2.7 to 2.7 |
| PNG decode | 1 of 5 | 5.7 to 5.7 |
| WebP decode | 2 of 25 | 2.4 to 41.9 |
| WebP encode | 2 of 15 | 3.1 to 3.2 |

| First call | Cases | MB more |
|---|---:|---:|
| AVIF decode | 7 of 10 | 5.0 to 34.0 |
| AVIF encode | 10 of 10 | 6.2 to 90.6 |
| BMP encode | 3 of 4 | 2.1 to 2.1 |
| GIF encode | 10 of 10 | 5.1 to 10.9 |
| HEIC encode | 3 of 10 | 1.6 to 12.8 |
| JPEG decode | 7 of 15 | 1.1 to 24.7 |
| JPEG encode | 4 of 20 | 1.1 to 1.6 |
| JPEG XL encode | 5 of 20 | 30.3 to 196.5 |
| PNG decode | 2 of 5 | 1.4 to 6.4 |
| PNG encode | 15 of 15 | 3.3 to 28.5 |
| TIFF encode | 6 of 10 | 2.1 to 7.0 |
| WebP decode | 7 of 25 | 1.6 to 41.9 |

Decoded quality: cases where another decoder gets closer to the original from the same lossy file, by more than 0.1 dB.

| Operation | Cases | dB closer |
|---|---:|---:|
| HEIC decode | 3 of 10 | 0.10 to 0.25 |
| WebP decode | 2 of 20 | 0.11 to 0.11 |

Bigger files: cases where another encoder makes a file more than 3% smaller for the same setting, but at a lower PSNR. Whether that is a loss depends on the use.

| Operation | Cases | Our size over theirs | Our PSNR above theirs, dB |
|---|---:|---:|---:|
| GIF encode | 8 of 10 | 1.18x to 2.85x | 6.89 to 16.87 |
| HEIC encode | 6 of 10 | 1.23x to 1.73x | 0.43 to 2.77 |
| JPEG XL encode | 5 of 10 | 1.05x to 1.21x | 1.10 to 2.05 |
| WebP encode | 2 of 10 | 1.03x to 1.05x | 0.29 to 0.77 |

## PNG

Decode time in ms. Allocations are for the second image.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated | MB first call |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| source file | **notnil/img** | 4.47 | 34.4 | 126 | 23.4 | 4.80 | 22 | 16.9 | 17.6 |
| source file | image/png | 17.0 | 126 | 617 | 77.4 | 14.2 | 2220 | 11.7 | 11.7 |
| source file | WoozyMasta/png | 13.0 | 93.8 | 470 | 57.0 | 12.8 | 166 | 11.2 | 11.2 |

Encode time in ms.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated | MB first call |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| fast | **notnil/img** | 3.29 | 27.8 | 82.7 | 7.93 | 1.38 | 66 | 0.0 | 8.6 |
| fast | image/png | 41.2 | 240 | 1081 | 167 | 35.7 | 24 | 0.9 | 0.9 |
| fast | WoozyMasta/png | 33.9 | 200 | 872 | 121 | 27.0 | 19 | 0.9 | 0.9 |
| default | **notnil/img** | 23.4 | 93.3 | 362 | 33.6 | 6.62 | 70 | 0.1 | 8.6 |
| default | image/png | 52.3 | 420 | 1492 | 204 | 47.9 | 24 | 1.1 | 1.1 |
| default | WoozyMasta/png | 43.1 | 354 | 1227 | 149 | 34.3 | 19 | 1.1 | 1.1 |
| best | **notnil/img** | 99.1 | 292 | 1863 | 368 | 99.5 | 97 | 2.1 | 19.9 |
| best | image/png | 248 | 541 | 5068 | 1372 | 138 | 25 | 1.2 | 1.2 |
| best | WoozyMasta/png | 176 | 457 | 3851 | 881 | 99.3 | 21 | 1.5 | 1.5 |

Encoded size in kB.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| fast | **notnil/img** | 610.7 | 5235.6 | 20162.8 | 1254.3 | 120.2 |
| fast | image/png | 592.7 | 6883.2 | 20351.3 | 1229.6 | 126.9 |
| fast | WoozyMasta/png | 592.7 | 6883.2 | 20351.2 | 1229.1 | 126.9 |
| default | **notnil/img** | 561.1 | 5153.4 | 19182.1 | 1100.7 | 87.5 |
| default | image/png | 591.8 | 5214.4 | 19551.5 | 1205.6 | 109.3 |
| default | WoozyMasta/png | 591.8 | 5214.4 | 19551.3 | 1205.2 | 109.2 |
| best | **notnil/img** | 551.7 | 5104.1 | 18770.6 | 1061.6 | 85.4 |
| best | image/png | 564.4 | 5161.2 | 19054.8 | 1127.4 | 88.2 |
| best | WoozyMasta/png | 564.3 | 5161.2 | 19055.0 | 1127.4 | 88.2 |

## JPEG

Decode time in ms. Allocations are for the second image.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated | MB first call |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| q75 | **notnil/img** | 0.87 | 4.94 | 13.3 | 5.41 | 1.13 | 68 | 4.6 | 8.9 |
| q75 | image/jpeg | 2.82 | 23.5 | 93.1 | 38.3 | 8.83 | 8 | 4.2 | 4.2 |
| q75 | gen2brain/jpegn | 1.17 | 11.3 | 44.5 | 25.1 | 5.97 | 6 | 4.7 | 4.7 |
| q90 | **notnil/img** | 1.05 | 5.80 | 19.0 | 6.01 | 1.21 | 68 | 4.7 | 12.0 |
| q90 | image/jpeg | 3.37 | 31.6 | 115 | 42.3 | 8.89 | 6 | 4.2 | 4.2 |
| q90 | gen2brain/jpegn | 1.49 | 16.1 | 57.6 | 28.1 | 6.15 | 6 | 5.1 | 5.1 |
| q90prog | **notnil/img** | 4.04 | 40.3 | 130 | 39.8 | 6.07 | 147 | 15.6 | 18.4 |
| q90prog | image/jpeg | 6.43 | 62.4 | 232 | 89.3 | 16.5 | 14 | 20.9 | 20.9 |
| q90prog | gen2brain/jpegn | 4.71 | 52.7 | 197 | 76.1 | 13.4 | 10 | 21.7 | 21.8 |

Distance of the decoded picture from the original, PSNR in dB and SSIM.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q75 | **notnil/img** | 36.37 / 0.9653 | 33.25 / 0.9181 | 31.52 / 0.9596 | 35.69 / 0.9868 | 45.37 / 0.9977 |
| q75 | image/jpeg | 36.37 / 0.9653 | 33.25 / 0.9181 | 31.52 / 0.9596 | 35.68 / 0.9868 | 45.38 / 0.9977 |
| q75 | gen2brain/jpegn | 36.37 / 0.9653 | 33.25 / 0.9181 | 31.52 / 0.9596 | 35.69 / 0.9868 | 45.38 / 0.9977 |
| q90 | **notnil/img** | 38.51 / 0.9783 | 35.79 / 0.9600 | 34.24 / 0.9790 | 40.30 / 0.9955 | 49.45 / 0.9991 |
| q90 | image/jpeg | 38.51 / 0.9783 | 35.79 / 0.9600 | 34.24 / 0.9790 | 40.30 / 0.9955 | 49.45 / 0.9990 |
| q90 | gen2brain/jpegn | 38.51 / 0.9783 | 35.79 / 0.9600 | 34.24 / 0.9790 | 40.30 / 0.9955 | 49.45 / 0.9991 |
| q90prog | **notnil/img** | 38.51 / 0.9783 | 35.79 / 0.9600 | 34.24 / 0.9790 | 40.30 / 0.9955 | 49.45 / 0.9991 |
| q90prog | image/jpeg | 38.51 / 0.9783 | 35.79 / 0.9600 | 34.24 / 0.9790 | 40.30 / 0.9955 | 49.45 / 0.9990 |
| q90prog | gen2brain/jpegn | 38.51 / 0.9783 | 35.79 / 0.9600 | 34.24 / 0.9790 | 40.30 / 0.9955 | 49.45 / 0.9991 |

Encode time in ms.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated | MB first call |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| q75 | **notnil/img** | 0.60 | 4.97 | 19.8 | 6.30 | 2.30 | 24 | 0.0 | 0.7 |
| q75 | image/jpeg | 7.29 | 57.6 | 223 | 77.6 | 33.0 | 7 | 0.0 | 0.0 |
| q75 | gen2brain/jpegn | 1.22 | 14.1 | 52.7 | 21.0 | 5.76 | 1 | 0.2 | 6.7 |
| q90 | **notnil/img** | 0.81 | 7.29 | 26.0 | 8.53 | 2.42 | 24 | 0.0 | 1.2 |
| q90 | image/jpeg | 8.24 | 69.2 | 256 | 80.3 | 33.3 | 7 | 0.0 | 0.0 |
| q90 | gen2brain/jpegn | 1.62 | 19.2 | 68.5 | 23.1 | 5.93 | 0 | 0.0 | 9.4 |
| q90 optimized | **notnil/img** | 1.44 | 10.4 | 36.0 | 11.7 | 3.90 | 53 | 0.0 | 9.6 |
| q90 optimized | gen2brain/jpegn | 2.09 | 21.9 | 79.2 | 26.9 | 6.76 | 2 | 0.9 | 19.9 |
| q90 progressive | **notnil/img** | 3.76 | 32.9 | 111 | 42.8 | 9.46 | 111 | 1.2 | 22.0 |
| q90 progressive | gen2brain/jpegn | 4.23 | 46.8 | 179 | 49.8 | 9.42 | 4 | 1.7 | 18.8 |

Encoded size in kB.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q75 | **notnil/img** | 41.9 | 473.8 | 1915.9 | 593.0 | 58.9 |
| q75 | image/jpeg | 41.8 | 473.8 | 1915.8 | 593.1 | 58.8 |
| q75 | gen2brain/jpegn | 41.9 | 473.8 | 1915.8 | 593.0 | 58.9 |
| q90 | **notnil/img** | 77.3 | 923.5 | 3338.8 | 849.5 | 78.5 |
| q90 | image/jpeg | 77.3 | 923.7 | 3338.7 | 849.3 | 78.5 |
| q90 | gen2brain/jpegn | 77.3 | 923.7 | 3338.8 | 849.6 | 78.0 |
| q90 optimized | **notnil/img** | 75.9 | 907.5 | 3307.2 | 789.1 | 61.4 |
| q90 optimized | gen2brain/jpegn | 75.9 | 907.5 | 3306.9 | 788.9 | 61.2 |
| q90 progressive | **notnil/img** | 73.2 | 841.7 | 3108.5 | 711.3 | 52.9 |
| q90 progressive | gen2brain/jpegn | 73.2 | 841.7 | 3108.5 | 711.2 | 52.7 |

Quality of the encoded picture, PSNR in dB and SSIM.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q75 | **notnil/img** | 37.10 / 0.9654 | 33.33 / 0.9182 | 31.91 / 0.9598 | 35.87 / 0.9867 | 44.04 / 0.9960 |
| q75 | image/jpeg | 37.10 / 0.9653 | 33.33 / 0.9182 | 31.91 / 0.9598 | 35.87 / 0.9867 | 44.04 / 0.9960 |
| q75 | gen2brain/jpegn | 37.10 / 0.9654 | 33.33 / 0.9182 | 31.91 / 0.9598 | 35.87 / 0.9867 | 44.04 / 0.9960 |
| q90 | **notnil/img** | 39.62 / 0.9783 | 35.96 / 0.9602 | 35.04 / 0.9792 | 40.84 / 0.9955 | 46.10 / 0.9976 |
| q90 | image/jpeg | 39.62 / 0.9783 | 35.96 / 0.9602 | 35.03 / 0.9792 | 40.84 / 0.9955 | 46.10 / 0.9976 |
| q90 | gen2brain/jpegn | 39.62 / 0.9783 | 35.96 / 0.9602 | 35.03 / 0.9792 | 40.84 / 0.9955 | 46.16 / 0.9977 |
| q90 optimized | **notnil/img** | 39.62 / 0.9783 | 35.96 / 0.9602 | 35.04 / 0.9792 | 40.84 / 0.9955 | 46.10 / 0.9976 |
| q90 optimized | gen2brain/jpegn | 39.62 / 0.9783 | 35.96 / 0.9602 | 35.03 / 0.9792 | 40.84 / 0.9955 | 46.16 / 0.9977 |
| q90 progressive | **notnil/img** | 39.62 / 0.9783 | 35.96 / 0.9602 | 35.04 / 0.9792 | 40.84 / 0.9955 | 46.10 / 0.9976 |
| q90 progressive | gen2brain/jpegn | 39.62 / 0.9783 | 35.96 / 0.9602 | 35.03 / 0.9792 | 40.84 / 0.9955 | 46.16 / 0.9977 |

## QOI

Decode time in ms. Allocations are for the second image.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated | MB first call |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| lossless | **notnil/img** | 3.22 | 17.9 | 105 | 13.0 | 1.94 | 4 | 11.1 | 11.1 |
| lossless | xfmoulet/qoi | 5.59 | 40.1 | 176 | 22.9 | 4.61 | 7 | 11.1 | 11.1 |

Encode time in ms.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated | MB first call |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| lossless | **notnil/img** | 3.97 | 8.44 | 37.3 | 4.77 | 1.12 | 14 | 0.0 | 18.0 |
| lossless | xfmoulet/qoi | 20.7 | 127 | 577 | 208 | 37.8* | 5570569 | 22.3 | 22.3 |

Encoded size in kB.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| lossless | **notnil/img** | 675.3 | 5527.0 | 22063.3 | 1380.0 | 300.5 |
| lossless | xfmoulet/qoi | 675.3 | 5527.0 | 22063.3 | 1379.7 | 296.8* |

## BMP

Decode time in ms. Allocations are for the second image.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated | MB first call |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| lossless | **notnil/img** | 0.22 | 1.39 | 7.59 | 4.11 | 1.20* | 15 | 11.1 | 11.1 |
| lossless | x/image/bmp | 0.63 | 5.39 | 21.3 | 11.9 | 2.60* | 5 | 11.1 | 11.1 |
| lossless | sergeymakinen/go-bmp | 0.63 | 5.31 | 23.5 | 12.3 | 2.37 | 5 | 11.1 | 11.1 |

Encode time in ms.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated | MB first call |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| lossless | **notnil/img** | 0.17 | 1.08 | 5.38 | 2.19 | 0.56 | 29 | 0.0 | 2.1 |
| lossless | x/image/bmp | 0.60 | 4.70 | 38.8 | 16.2 | 2.41* | 2 | 0.0 | 0.0 |
| lossless | sergeymakinen/go-bmp | 0.62 | 4.86 | 40.1 | 20.2 | 2.42* | 2 | 0.0 | 0.0 |

Encoded size in kB.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| lossless | **notnil/img** | 1179.7 | 8355.9 | 33423.4 | 16863.9 | 6140.1 |
| lossless | x/image/bmp | 1179.7 | 8355.9 | 33423.4 | 16863.9 | 6140.0* |
| lossless | sergeymakinen/go-bmp | 1179.7 | 8355.9 | 33423.4 | 16863.9 | 6140.0* |

## TIFF

Decode time in ms. Allocations are for the second image.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated | MB first call |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| deflate | **notnil/img** | 1.49 | 11.0 | 35.9 | 8.92 | 2.02 | 148 | 11.2 | 11.5 |
| deflate | x/image/tiff | 11.3 | 94.8 | 346 | 60.9 | 12.0 | 5556 | 17.4 | 17.4 |
| lzw | **notnil/img** | 1.58 | 14.9 | 43.3 | 10.5 | 2.06 | 149 | 11.2 | 11.6 |
| lzw | x/image/tiff | 10.7 | 81.4 | 316 | 97.8 | 25.5 | 673 | 14.7 | 14.7 |
| none | **notnil/img** | 0.18 | 2.49 | 10.9 | 6.38 | 0.91 | 14 | 11.2 | 19.5 |
| none | x/image/tiff | 1.08 | 9.41 | 63.0 | 25.1 | 2.13 | 22 | 19.5 | 19.5 |
| packbits | **notnil/img** | 0.25 | 1.73 | 8.77 | 4.81 | 3.82 | 147 | 11.1 | 11.5 |
| packbits | x/image/tiff | 2.06 | 15.4 | 71.8 | 32.6 | 30.7 | 2455 | 48.2 | 48.2 |

Encode time in ms.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated | MB first call |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| none | **notnil/img** | 0.20 | 1.43 | 6.95 | 2.75 | 0.68 | 73 | 0.0 | 2.1 |
| none | x/image/tiff | 0.09 | 1.20 | 5.52 | 2.55 | 0.67 | 22 | 0.0 | 0.0 |
| deflate | **notnil/img** | 24.4 | 96.0 | 389 | 39.5 | 6.82 | 118 | 0.2 | 13.7 |
| deflate | x/image/tiff | 26.2 | 220 | 775 | 86.6 | 16.7 | 54 | 17.9 | 17.9 |
| lzw | **notnil/img** | 5.92 | 24.7 | 87.7 | 27.8 | 9.28 | 63 | 0.3 | 11.8 |

Encoded size in kB.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| none | **notnil/img** | 1179.9 | 8356.1 | 33424.1 | 16864.3 | 6140.3 |
| none | x/image/tiff | 1573.1 | 11141.3 | 44564.7 | 22485.3 | 6140.2 |
| deflate | **notnil/img** | 590.2 | 5524.6 | 20038.6 | 1162.2 | 99.8 |
| deflate | x/image/tiff | 832.7 | 8197.7 | 30426.6 | 1317.6 | 106.6 |
| lzw | **notnil/img** | 665.9 | 6362.3 | 23118.2 | 1589.0 | 192.6 |

## GIF

Decode time in ms. Allocations are for the second image.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated | MB first call |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| q256 | **notnil/img** | 1.78 | 21.8 | 64.4 | 9.79 | 1.63 | 265 | 8.3 | 8.3 |
| q256 | image/gif | 4.00 | 33.0 | 110 | 30.1 | 6.20 | 268 | 5.6 | 5.6 |

Distance of the decoded picture from the original, PSNR in dB and SSIM.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q256 | **notnil/img** | 33.40 / 0.9541 | 39.55 / 0.9914 | 29.97 / 0.9476 | 47.54 / 0.9987 | 61.36 / 1.0000 |
| q256 | image/gif | 33.40 / 0.9541 | 39.55 / 0.9914 | 29.97 / 0.9476 | 47.54 / 0.9987 | 61.36 / 1.0000 |

Encode time in ms.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated | MB first call |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| nodither | **notnil/img** | 13.9 | 21.6 | 86.7 | 27.1 | 8.95 | 648 | 2.3 | 13.0 |
| nodither | image/gif | 271 | 1893 | 7482 | 3492 | 987 | 11 | 2.9 | 2.9 |
| dither | **notnil/img** | 47.2 | 99.4 | 307 | 140 | 26.2 | 652 | 3.9 | 13.6 |
| dither | image/gif | 280 | 1947 | 7920 | 3654 | 1016 | 13 | 2.9 | 2.9 |

Encoded size in kB.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| nodither | **notnil/img** | 175.1 | 2433.0 | 5337.2 | 492.0 | 51.0 |
| nodither | image/gif | 83.0 | 854.5 | 3512.9 | 335.8 | 34.0 |
| dither | **notnil/img** | 232.2 | 2528.3 | 7083.4 | 590.4 | 55.6 |
| dither | image/gif | 187.2 | 1276.2 | 5993.3 | 1140.8 | 123.7 |

Quality of the encoded picture, PSNR in dB and SSIM.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| nodither | **notnil/img** | 36.09 / 0.9536 | 40.45 / 0.9885 | 32.52 / 0.9428 | 50.15 / 0.9990 | 46.44 / 0.9976 |
| nodither | image/gif | 24.12 / 0.8322 | 23.58 / 0.8488 | 25.28 / 0.8753 | 33.60 / 0.9878 | 38.96 / 0.9935 |
| dither | **notnil/img** | 31.55 / 0.8762 | 37.99 / 0.9765 | 29.56 / 0.8642 | 45.62 / 0.9960 | 46.34 / 0.9975 |
| dither | image/gif | 21.31 / 0.5007 | 21.38 / 0.6765 | 22.67 / 0.6652 | 27.53 / 0.6482 | 33.71 / 0.7808 |

## WebP

Decode time in ms. Allocations are for the second image.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated | MB first call |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| lossless | **notnil/img** | 5.18 | 33.3 | 175 | 21.2 | 5.30 | 35 | 14.7 | 22.9 |
| lossless | deepteams/webp | 7.44 | 53.8 | 233 | 22.7 | 5.64 | 29 | 16.3 | 26.6 |
| lossless | gen2brain/vpx | 10.6 | 91.2 | 360 | 89.6 | 17.2 | 24 | 15.0 | 26.4 |
| lossless | x/image/webp | 13.2 | 99.0 | 455 | 79.1 | 16.6 | 595 | 11.6 | 11.6 |
| q75 | **notnil/img** | 2.31 | 24.9 | 89.5 | 24.0 | 8.77 | 65 | 4.7 | 4.7 |
| q75 | **notnil/img to RGB** | 2.30 | 28.5 | 105 | 31.3 | 9.98 | 79 | 15.9 | 15.9 |
| q75 | deepteams/webp | 21.3 | 169 | 657 | 294 | 85.9 | 10 | 13.0 | 15.8 |
| q75 | gen2brain/vpx | 2.79 | 31.3 | 110 | 31.7 | 14.4 | 13 | 8.3 | 13.0 |
| q75 | x/image/webp | 6.74 | 74.0 | 269 | 69.9 | 20.8 | 13 | 4.6 | 4.6 |
| q90 | **notnil/img** | 3.94 | 54.3 | 162 | 32.5 | 8.15 | 64 | 4.7 | 4.7 |
| q90 | **notnil/img to RGB** | 3.99 | 58.0 | 178 | 38.7 | 10.4 | 80 | 15.9 | 15.9 |
| q90 | deepteams/webp | 23.3 | 193 | 743 | 290 | 80.4 | 10 | 13.5 | 16.3 |
| q90 | gen2brain/vpx | 4.30 | 64.6 | 187 | 40.2 | 14.2 | 12 | 9.0 | 13.5 |
| q90 | x/image/webp | 10.1 | 113 | 406 | 74.7 | 17.7 | 13 | 5.2 | 5.2 |

Distance of the decoded picture from the original, PSNR in dB and SSIM.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q75 | **notnil/img** | 36.04 / 0.9538 | 33.38 / 0.9250 | 32.45 / 0.9585 | 38.95 / 0.9962 | 46.30 / 0.9976 |
| q75 | **notnil/img to RGB** | 36.69 / 0.9538 | 33.43 / 0.9252 | 32.88 / 0.9586 | 39.19 / 0.9959 | 46.47 / 0.9976 |
| q75 | deepteams/webp | 36.75 / 0.9543 | 33.46 / 0.9254 | 32.90 / 0.9589 | 39.17 / 0.9957 | 46.47 / 0.9976 |
| q75 | gen2brain/vpx | 29.42 / 0.9480 | 28.22 / 0.8845 | 26.46 / 0.9164 | 25.95 / 0.8806 | 27.61 / 0.7587 |
| q75 | x/image/webp | 29.42 / 0.9480 | 28.22 / 0.8845 | 26.46 / 0.9164 | 25.95 / 0.8806 | 27.61 / 0.7587 |
| q90 | **notnil/img** | 38.65 / 0.9754 | 38.28 / 0.9843 | 35.54 / 0.9819 | 42.77 / 0.9990 | 50.78 / 0.9993 |
| q90 | **notnil/img to RGB** | 39.84 / 0.9754 | 38.81 / 0.9845 | 36.30 / 0.9820 | 43.17 / 0.9987 | 50.64 / 0.9993 |
| q90 | deepteams/webp | 39.95 / 0.9760 | 38.88 / 0.9848 | 36.33 / 0.9824 | 43.13 / 0.9987 | 50.75 / 0.9993 |
| q90 | gen2brain/vpx | 29.88 / 0.9701 | 29.10 / 0.9431 | 27.02 / 0.9399 | 26.10 / 0.8837 | 27.65 / 0.7604 |
| q90 | x/image/webp | 29.88 / 0.9701 | 29.10 / 0.9431 | 27.02 / 0.9399 | 26.10 / 0.8837 | 27.65 / 0.7604 |

Encode time in ms.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated | MB first call |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| q75 | **notnil/img** | 12.1 | 108 | 282 | 93.5 | 49.8 | 103 | 5.1 | 14.8 |
| q75 | deepteams/webp | 53.5 | 460 | 1906 | 712 | 2318 | 193 | 8.1 | 22.5 |
| q75 | gen2brain/vpx | 27.9 | 287 | 1034 | 325 | 430 | 44 | 26.0 | 73.6 |
| q90 | **notnil/img** | 15.1 | 156 | 369 | 96.4 | 49.0 | 147 | 8.0 | 17.1 |
| q90 | deepteams/webp | 62.8 | 570 | 2375 | 800 | 2181 | 208 | 4.7 | 40.5 |
| q90 | gen2brain/vpx | 37.2 | 415 | 1411 | 378 | 446 | 48 | 44.5 | 129.1 |
| q75 fast | **notnil/img** | 11.0 | 70.9 | 341 | 105 | 34.1 | 96 | 5.6 | 14.8 |
| q75 best | **notnil/img** | 23.2 | 219 | 547 | 271 | 75.4 | 148 | 8.1 | 15.0 |
| lossless | **notnil/img** | 55.6 | 554 | 1892 | 493 | 79.4 | 1752 | 27.1 | 73.8 |
| lossless | deepteams/webp | 90.0 | 666 | 3539 | 2108 | 594 | 665 | 194.8 | 307.4 |
| lossless | gen2brain/vpx | 160 | 1048 | 7538 | 2139 | 542 | 389 | 161.2 | 483.5 |
| lossless fast | **notnil/img** | 29.2 | 196 | 790 | 113 | 22.4 | 1050 | 32.2 | 79.5 |
| lossless best | **notnil/img** | 66.5 | 495 | 8826 | 733 | 119 | 2094 | 21.7 | 74.5 |

Encoded size in kB.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q75 | **notnil/img** | 21.7 | 306.3 | 1450.4 | 329.2 | 22.7 |
| q75 | deepteams/webp | 21.7 | 304.1 | 1406.3 | 312.6 | 22.4 |
| q75 | gen2brain/vpx | 26.3 | 421.8 | 1687.5 | 348.7 | 23.3 |
| q90 | **notnil/img** | 46.4 | 752.3 | 2685.4 | 466.6 | 29.3 |
| q90 | deepteams/webp | 47.4 | 879.2 | 2777.3 | 459.4 | 29.5 |
| q90 | gen2brain/vpx | 59.4 | 899.3 | 3109.7 | 487.1 | 30.3 |
| q75 fast | **notnil/img** | 21.8 | 308.0 | 1456.9 | 330.2 | 23.7 |
| q75 best | **notnil/img** | 21.6 | 302.7 | 1447.0 | 328.7 | 22.4 |
| lossless | **notnil/img** | 433.7 | 3855.4 | 14736.1 | 571.5 | 42.5 |
| lossless | deepteams/webp | 452.6 | 3937.2 | 14892.6 | 656.1 | 46.9 |
| lossless | gen2brain/vpx | 448.3 | 3884.0 | 15412.3 | 603.3 | 43.8 |
| lossless fast | **notnil/img** | 434.5 | 3942.4 | 15098.6 | 592.2 | 46.0 |
| lossless best | **notnil/img** | 433.8 | 3855.2 | 14706.6 | 568.0 | 42.9 |

Quality of the encoded picture, PSNR in dB and SSIM.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q75 | **notnil/img** | 36.57 / 0.9511 | 32.92 / 0.8990 | 32.98 / 0.9552 | 38.80 / 0.9964 | 46.29 / 0.9961 |
| q75 | deepteams/webp | 35.90 / 0.9402 | 32.42 / 0.8865 | 32.70 / 0.9510 | 38.03 / 0.9960 | 44.28 / 0.9875 |
| q75 | gen2brain/vpx | 37.21 / 0.9590 | 33.84 / 0.9281 | 33.81 / 0.9634 | 40.28 / 0.9973 | 47.85 / 0.9983 |
| q90 | **notnil/img** | 39.44 / 0.9716 | 37.30 / 0.9751 | 35.89 / 0.9769 | 42.91 / 0.9988 | 50.35 / 0.9991 |
| q90 | deepteams/webp | 39.39 / 0.9687 | 38.32 / 0.9794 | 36.23 / 0.9773 | 42.96 / 0.9987 | 50.00 / 0.9989 |
| q90 | gen2brain/vpx | 39.94 / 0.9775 | 38.17 / 0.9841 | 36.34 / 0.9820 | 43.42 / 0.9990 | 51.09 / 0.9995 |
| q75 fast | **notnil/img** | 36.57 / 0.9514 | 32.93 / 0.8999 | 32.98 / 0.9554 | 38.79 / 0.9964 | 46.30 / 0.9960 |
| q75 best | **notnil/img** | 36.56 / 0.9509 | 32.92 / 0.8989 | 33.00 / 0.9552 | 38.85 / 0.9964 | 46.41 / 0.9964 |

## AVIF

Decode time in ms. Allocations are for the second image.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated | MB first call |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| q60 | **notnil/img** | 4.96 | 45.7 | 99.7 | 33.5 | 5.86 | 171 | 4.9 | 16.0 |
| q60 | gen2brain/gav1d | 5.94 | 55.1 | 96.4 | 39.9 | 12.7 | 115 | 9.6 | 9.6 |
| q80 | **notnil/img** | 8.00 | 76.2 | 147 | 39.7 | 6.44 | 168 | 5.0 | 16.2 |
| q80 | gen2brain/gav1d | 8.46 | 85.0 | 172 | 45.8 | 13.0 | 115 | 10.4 | 10.4 |

Distance of the decoded picture from the original, PSNR in dB and SSIM.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q60 | **notnil/img** | 37.12 / 0.9641 | 33.90 / 0.9263 | 32.51 / 0.9608 | 41.23 / 0.9984 | 48.65 / 0.9991 |
| q60 | gen2brain/gav1d | 37.12 / 0.9641 | 33.90 / 0.9263 | 32.51 / 0.9608 | 41.23 / 0.9984 | 48.65 / 0.9991 |
| q80 | **notnil/img** | 39.09 / 0.9774 | 37.57 / 0.9762 | 35.40 / 0.9806 | 43.02 / 0.9993 | 51.83 / 0.9997 |
| q80 | gen2brain/gav1d | 39.09 / 0.9774 | 37.57 / 0.9762 | 35.40 / 0.9806 | 43.02 / 0.9993 | 51.83 / 0.9997 |

Encode time in ms.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated | MB first call |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| q60 | **notnil/img** | 65.7 | 621 | 1496 | 512 | 71.0 | 2497 | 11.6 | 49.6 |
| q60 | gen2brain/gav1d | 117 | 1052 | 2787 | 1559 | 448 | 97 | 14.2 | 14.2 |
| q80 | **notnil/img** | 75.6 | 687 | 2042 | 466 | 78.2 | 1610 | 6.9 | 55.7 |
| q80 | gen2brain/gav1d | 147 | 1416 | 3503 | 1718 | 430 | 100 | 19.7 | 19.7 |
| q60 fast | **notnil/img** | 26.9 | 178 | 804 | 230 | 43.3 | 2051 | 7.0 | 49.5 |
| q60 best | **notnil/img** | 378 | 3126 | 9009 | 2172 | 298 | 2456 | 6.1 | 50.4 |
| lossless | **notnil/img** | 133 | 728 | 2163 | 557 | 100 | 2964 | 52.6 | 124.5 |

Encoded size in kB.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q60 | **notnil/img** | 17.9 | 283.3 | 1384.7 | 336.4 | 15.3 |
| q60 | gen2brain/gav1d | 21.5 | 369.3 | 1521.8 | 415.2 | 17.7 |
| q80 | **notnil/img** | 32.5 | 688.5 | 2209.4 | 441.5 | 20.9 |
| q80 | gen2brain/gav1d | 41.6 | 742.1 | 2507.5 | 572.7 | 25.3 |
| q60 fast | **notnil/img** | 19.0 | 286.8 | 1429.6 | 419.1 | 18.5 |
| q60 best | **notnil/img** | 17.5 | 284.3 | 1359.5 | 254.9 | 13.7 |
| lossless | **notnil/img** | 553.8 | 5494.4 | 19704.5 | 2902.4 | 145.5 |

Quality of the encoded picture, PSNR in dB and SSIM.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q60 | **notnil/img** | 37.22 / 0.9566 | 33.75 / 0.9120 | 33.95 / 0.9625 | 41.55 / 0.9964 | 47.64 / 0.9959 |
| q60 | gen2brain/gav1d | 37.50 / 0.9581 | 34.37 / 0.9312 | 34.17 / 0.9632 | 40.12 / 0.9930 | 47.36 / 0.9971 |
| q80 | **notnil/img** | 39.50 / 0.9713 | 37.76 / 0.9784 | 36.10 / 0.9760 | 43.92 / 0.9988 | 50.78 / 0.9990 |
| q80 | gen2brain/gav1d | 39.97 / 0.9745 | 38.15 / 0.9794 | 36.34 / 0.9793 | 43.05 / 0.9977 | 50.66 / 0.9991 |
| q60 fast | **notnil/img** | 37.05 / 0.9552 | 33.67 / 0.9095 | 33.85 / 0.9617 | 40.61 / 0.9939 | 46.83 / 0.9956 |
| q60 best | **notnil/img** | 37.34 / 0.9574 | 33.84 / 0.9137 | 34.04 / 0.9633 | 42.06 / 0.9979 | 48.97 / 0.9982 |

## JPEG XL

Decode time in ms. Allocations are for the second image.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated | MB first call |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| lossless | **notnil/img** | 19.8 | 100 | 384 | 197 | 68.5 | 2081 | 13.4 | 48.2 |
| lossless | gen2brain/jxl | 45.8 | 253 | 995 | 367 | 136 | 2379 | 108.6 | 108.6 |
| lossless | kovidgoyal/jxl | 45.3 | 249 | 974 | 440 | 135 | 2379 | 108.6 | 108.6 |
| q90 | **notnil/img** | 10.0 | 58.2 | 201 | 101 | 42.5 | 372 | 12.6 | 56.0 |
| q90 | gen2brain/jxl | 14.8 | 96.6 | 294 | 131 | 62.8 | 497 | 93.6 | 93.6 |
| q90 | kovidgoyal/jxl | 14.9 | 108 | 280 | 142 | 62.7 | 497 | 93.6 | 94.3 |

Distance of the decoded picture from the original, PSNR in dB and SSIM.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q90 | **notnil/img** | 39.55 / 0.9803 | 36.87 / 0.9714 | 35.05 / 0.9807 | 46.69 / 0.9993 | 55.47 / 0.9999 |
| q90 | gen2brain/jxl | 39.55 / 0.9803 | 36.87 / 0.9714 | 35.05 / 0.9807 | 46.69 / 0.9993 | 55.47 / 0.9999 |
| q90 | kovidgoyal/jxl | 39.55 / 0.9803 | 36.87 / 0.9714 | 35.05 / 0.9807 | 46.69 / 0.9993 | 55.47 / 0.9999 |

Encode time in ms.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated | MB first call |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| q90 | **notnil/img** | 54.9 | 226 | 696 | 291 | 123 | 5396 | 64.1 | 198.3 |
| q90 | gen2brain/jxl | 194 | 1307 | 4486 | 2327 | 567 | 5581250 | 111.6 | 111.6 |
| q90 | kovidgoyal/jxl | 192 | 1309 | 4469 | 2309 | 569 | 5581242 | 111.6 | 111.6 |
| q90 fast | **notnil/img** | 34.5 | 145 | 511 | 218 | 69.9 | 3369 | 30.9 | 173.6 |
| q90 fast | kovidgoyal/jxl | 68.3 | 299 | 1148 | 594 | 164 | 5581764 | 109.4 | 109.2 |
| lossless | **notnil/img** | 416 | 569 | 1515 | 644 | 318 | 3827 | 24.3 | 208.9 |
| lossless | gen2brain/jxl | 937 | 4916 | 19526 | 9708 | 3340 | 5594926 | 277.6 | 277.6 |
| lossless | kovidgoyal/jxl | 931 | 4922 | 19313 | 9774 | 3319 | 5594997 | 277.6 | 277.6 |
| lossless fast | **notnil/img** | 21.5 | 110 | 465 | 161 | 67.5 | 1534 | 11.9 | 112.6 |
| lossless fast | kovidgoyal/jxl | 142 | 646 | 2743 | 1211 | 380 | 5579052 | 196.7 | 196.7 |
| lossless best | **notnil/img** | 3043 | 2649 | 4094 | 2335 | 1398 | 9782 | 226.0 | 403.5 |

Encoded size in kB.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q90 | **notnil/img** | 60.1 | 928.4 | 3122.0 | 535.9 | 40.7 |
| q90 | gen2brain/jxl | 56.1 | 768.3 | 2684.6 | 605.7 | 44.3 |
| q90 | kovidgoyal/jxl | 56.1 | 768.3 | 2684.6 | 605.7 | 44.3 |
| q90 fast | **notnil/img** | 61.0 | 905.7 | 3120.8 | 576.3 | 41.0 |
| q90 fast | kovidgoyal/jxl | 60.1 | 843.7 | 2972.8 | 627.4 | 44.2 |
| lossless | **notnil/img** | 381.7 | 3566.1 | 13007.0 | 713.5 | 39.3 |
| lossless | gen2brain/jxl | 405.5 | 3567.5 | 13427.4 | 814.5 | 39.7 |
| lossless | kovidgoyal/jxl | 405.5 | 3567.5 | 13427.4 | 814.5 | 39.7 |
| lossless fast | **notnil/img** | 452.2 | 3835.4 | 15542.9 | 983.4 | 50.2 |
| lossless fast | kovidgoyal/jxl | 455.5 | 3844.1 | 15695.8 | 1031.6 | 54.1 |
| lossless best | **notnil/img** | 374.7 | 3539.6 | 12979.5 | 610.5 | 36.9 |

Quality of the encoded picture, PSNR in dB and SSIM.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q90 | **notnil/img** | 39.78 / 0.9810 | 38.48 / 0.9857 | 36.77 / 0.9850 | 44.95 / 0.9983 | 52.15 / 0.9989 |
| q90 | gen2brain/jxl | 38.23 / 0.9749 | 36.43 / 0.9712 | 34.90 / 0.9774 | 43.06 / 0.9963 | 51.10 / 0.9987 |
| q90 | kovidgoyal/jxl | 38.23 / 0.9749 | 36.43 / 0.9712 | 34.90 / 0.9774 | 43.06 / 0.9963 | 51.10 / 0.9987 |
| q90 fast | **notnil/img** | 39.74 / 0.9809 | 38.41 / 0.9854 | 36.64 / 0.9847 | 43.57 / 0.9961 | 51.37 / 0.9987 |
| q90 fast | kovidgoyal/jxl | 38.31 / 0.9754 | 37.16 / 0.9770 | 35.55 / 0.9795 | 43.60 / 0.9966 | 50.98 / 0.9987 |

## HEIC

Decode time in ms. Allocations are for the second image.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated | MB first call |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| q50 | **notnil/img** | 4.18 | 36.3 | 113 | 34.5 | 5.64 | 236 | 4.3 | 14.7 |
| q50 | **notnil/img to RGB** | 4.43 | 38.4 | 134 | 44.2 | 7.53 | 275 | 19.4 | 25.6 |
| q50 | gen2brain/h265 | 12.2 | 95.5 | 359 | 96.7 | 29.7 | 4180 | 28.1 | 28.1 |
| q75 | **notnil/img** | 8.39 | 59.4 | 216 | 38.3 | 5.44 | 237 | 5.2 | 13.7 |
| q75 | **notnil/img to RGB** | 8.01 | 60.9 | 229 | 44.8 | 7.08 | 277 | 21.5 | 24.9 |
| q75 | gen2brain/h265 | 17.9 | 151 | 567 | 113 | 29.8 | 158 | 28.9 | 28.9 |

Distance of the decoded picture from the original, PSNR in dB and SSIM.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q50 | **notnil/img** | 38.10 / 0.9710 | 36.26 / 0.9713 | 34.23 / 0.9774 | 41.61 / 0.9988 | 51.55 / 0.9998 |
| q50 | **notnil/img to RGB** | 38.86 / 0.9710 | 36.32 / 0.9714 | 34.55 / 0.9775 | 41.85 / 0.9988 | 51.21 / 0.9998 |
| q50 | gen2brain/h265 | 38.93 / 0.9710 | 36.36 / 0.9714 | 34.58 / 0.9775 | 41.86 / 0.9988 | 51.20 / 0.9998 |
| q75 | **notnil/img** | 41.59 / 0.9967 | 42.91 / 0.9980 | 37.42 / 0.9977 | 44.43 / 0.9998 | 53.92 / 1.0000 |
| q75 | **notnil/img to RGB** | 43.62 / 0.9967 | 43.64 / 0.9982 | 38.14 / 0.9980 | 44.83 / 0.9998 | 53.19 / 1.0000 |
| q75 | gen2brain/h265 | 43.86 / 0.9967 | 43.86 / 0.9982 | 38.19 / 0.9979 | 44.87 / 0.9998 | 53.29 / 1.0000 |

Encode time in ms.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated | MB first call |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| q50 | **notnil/img** | 65.8 | 696 | 2031 | 411 | 72.7 | 956 | 4.3 | 31.2 |
| q50 | gen2brain/h265 | 198 | 2339 | 7710 | 2260 | 492 | 6331 | 18.4 | 18.4 |
| q75 | **notnil/img** | 89.5 | 679 | 2659 | 417 | 75.2 | 557 | 2.8 | 37.0 |
| q75 | gen2brain/h265 | 380 | 3421 | 12323 | 2573 | 520 | 162 | 32.7 | 32.7 |
| q50 fast | **notnil/img** | 29.9 | 223 | 1106 | 234 | 31.8 | 824 | 4.3 | 31.0 |
| q50 best | **notnil/img** | 116 | 1267 | 4262 | 833 | 117 | 901 | 6.6 | 31.4 |
| lossless | **notnil/img** | 108 | 913 | 3291 | 416 | 56.4 | 2316 | 11.0 | 68.8 |
| lossless | gen2brain/h265 | 11.2* | 83.0* | 336* | 167* | 72.6* | 154 | 65.3 | 65.3 |

Encoded size in kB.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q50 | **notnil/img** | 29.5 | 703.8 | 2037.0 | 327.0 | 17.0 |
| q50 | gen2brain/h265 | 23.0 | 405.7 | 1660.8 | 417.3 | 20.4 |
| q75 | **notnil/img** | 153.4 | 1811.0 | 5917.4 | 562.6 | 30.8 |
| q75 | gen2brain/h265 | 94.3 | 1356.0 | 4393.6 | 711.0 | 35.2 |
| q50 fast | **notnil/img** | 29.7 | 691.5 | 2032.1 | 359.8 | 16.8 |
| q50 best | **notnil/img** | 29.5 | 701.7 | 2027.8 | 318.9 | 16.9 |
| lossless | **notnil/img** | 489.1 | 4750.5 | 15998.9 | 989.3 | 42.6 |
| lossless | gen2brain/h265 | 593.6* | 4202.5* | 16800.8* | 8633.5* | 4260.3* |

Quality of the encoded picture, PSNR in dB and SSIM.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q50 | **notnil/img** | 38.14 / 0.9694 | 37.02 / 0.9766 | 34.90 / 0.9756 | 42.18 / 0.9989 | 50.41 / 0.9993 |
| q50 | gen2brain/h265 | 36.86 / 0.9597 | 34.25 / 0.9367 | 33.86 / 0.9657 | 40.38 / 0.9964 | 48.03 / 0.9977 |
| q75 | **notnil/img** | 41.54 / 0.9958 | 43.23 / 0.9982 | 37.52 / 0.9976 | 44.46 / 0.9998 | 53.82 / 1.0000 |
| q75 | gen2brain/h265 | 40.56 / 0.9890 | 41.45 / 0.9955 | 37.09 / 0.9927 | 44.07 / 0.9995 | 53.20 / 0.9998 |
| q50 fast | **notnil/img** | 37.98 / 0.9684 | 36.75 / 0.9744 | 34.78 / 0.9748 | 41.50 / 0.9985 | 49.70 / 0.9989 |
| q50 best | **notnil/img** | 38.22 / 0.9697 | 37.07 / 0.9773 | 34.95 / 0.9758 | 42.27 / 0.9989 | 50.49 / 0.9993 |

\* The pixels differ from the source although the setting is lossless. These results are left out of the summary. For BMP it is the alpha of `gui-alpha`: the header of that file does not say that the fourth byte is alpha, and go-bmp reads it as alpha while the others, ours included, take the picture as opaque.
