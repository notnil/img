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
- Files from the encoders are decoded with the C libraries to measure their
  quality, so an error in our own decoder cannot hide one in the encoder. PSNR
  is over RGB; SSIM is the mean over luma in windows of 8x8.
- Settings with the same name ask for the same nominal quality, but packages
  understand a quality differently. Judge size and quality together.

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
| AVIF decode | 7 of 10 | 1.1x | 0.74x to 2.0x |
| AVIF encode | 10 of 10 | 2.0x | 1.31x to 5.4x |
| BMP decode | 4 of 4 | 4.6x | 3.43x to 5.7x |
| BMP encode | 4 of 4 | 4.1x | 3.41x to 4.5x |
| GIF decode | 5 of 5 | 2.3x | 1.60x to 4.5x |
| GIF encode | 10 of 10 | 31.7x | 5.75x to 117.4x |
| HEIC decode | 10 of 10 | 3.1x | 2.55x to 5.6x |
| HEIC encode | 10 of 10 | 6.2x | 3.89x to 8.5x |
| JPEG decode | 15 of 15 | 3.1x | 1.35x to 6.5x |
| JPEG encode | 20 of 20 | 2.4x | 1.20x to 3.8x |
| JPEG XL decode | 9 of 10 | 1.7x | 0.88x to 2.5x |
| JPEG XL encode | 20 of 20 | 6.1x | 1.95x to 17.6x |
| PNG decode | 5 of 5 | 2.7x | 2.29x to 2.9x |
| PNG encode | 13 of 15 | 3.3x | 0.76x to 16.2x |
| QOI decode | 5 of 5 | 1.7x | 1.62x to 2.3x |
| QOI encode | 4 of 4 | 15.0x | 5.13x to 37.5x |
| TIFF decode | 20 of 20 | 9.4x | 1.90x to 15.4x |
| TIFF encode | 5 of 10 | 1.2x | 0.17x to 3.6x |
| WebP decode | 11 of 15 | 1.1x | 0.74x to 2.2x |
| WebP encode | 15 of 15 | 3.5x | 1.39x to 12.0x |

## Losses

Every case where another library is more than 3% faster, or makes a file that is smaller at the same quality or better. Lossless files count when they are more than 0.5% smaller.

| Operation | Setting | Image | What | Ours | Best other | Library |
|---|---|---|---|---:|---:|---|
| AVIF decode | q60 | mosaic11mp | time | 180 ms | 133 ms | gen2brain/gav1d |
| AVIF decode | q80 | mosaic11mp | time | 267 ms | 219 ms | gen2brain/gav1d |
| JPEG encode | q90 progressive | gui-alpha | size | 58.7 kB, 46.10 dB | 52.7 kB, 46.16 dB | gen2brain/jpegn |
| JPEG XL encode | lossless | clic | size | 3590.7 kB | 3567.5 kB | gen2brain/jxl |
| JPEG XL encode | lossless | gui-alpha | size | 43.9 kB | 39.7 kB | gen2brain/jxl |
| JPEG XL decode | q90 | screenshot | time | 151 ms | 133 ms | gen2brain/jxl |
| JPEG XL encode | q90 | screenshot | size | 645.6 kB, 43.06 dB | 605.7 kB, 43.06 dB | gen2brain/jxl |
| JPEG XL encode | q90 fast | screenshot | size | 688.0 kB, 42.58 dB | 627.4 kB, 43.60 dB | kovidgoyal/jxl |
| PNG encode | best | gui-alpha | time | 132 ms | 101 ms | WoozyMasta/png |
| PNG encode | fast | kodim23 | size | 613.2 kB | 592.7 kB | WoozyMasta/png |
| PNG encode | best | kodim23 | time | 194 ms | 187 ms | WoozyMasta/png |
| PNG encode | fast | screenshot | size | 1253.6 kB | 1229.1 kB | WoozyMasta/png |
| TIFF encode | none | clic | time | 4.49 ms | 0.98 ms | x/image/tiff |
| TIFF encode | deflate | gui-alpha | size | 125.8 kB | 106.6 kB | x/image/tiff |
| TIFF encode | none | kodim23 | time | 0.64 ms | 0.11 ms | x/image/tiff |
| TIFF encode | none | mosaic11mp | time | 22.9 ms | 4.42 ms | x/image/tiff |
| TIFF encode | none | screenshot | time | 9.23 ms | 2.76 ms | x/image/tiff |
| WebP decode | lossless | screenshot | time | 34.0 ms | 25.2 ms | deepteams/webp |

Memory: cases where this library allocates more than 1.5 times as much as the leanest other one, and by how much.

| Operation | Cases | MB more |
|---|---:|---:|
| AVIF decode | 10 of 10 | 1.9 to 127.4 |
| AVIF encode | 10 of 10 | 8.1 to 235.8 |
| GIF encode | 10 of 10 | 5.7 to 83.1 |
| HEIC encode | 10 of 10 | 3.4 to 88.2 |
| JPEG encode | 5 of 20 | 2.3 to 69.8 |
| JPEG XL encode | 8 of 20 | 29.9 to 890.2 |
| PNG decode | 1 of 5 | 5.6 to 5.6 |
| PNG encode | 6 of 15 | 1.7 to 32.7 |
| TIFF encode | 6 of 10 | 1.2 to 33.4 |
| WebP decode | 2 of 15 | 12.0 to 27.0 |
| WebP encode | 14 of 15 | 1.6 to 1208.2 |

Decoded quality: cases where another decoder gets closer to the original from the same lossy file, by more than 0.1 dB.

| Operation | Cases | dB closer |
|---|---:|---:|
| HEIC decode | 7 of 10 | 0.25 to 2.28 |
| WebP decode | 8 of 10 | 0.17 to 1.30 |

Bigger files: cases where another encoder makes a file more than 3% smaller for the same setting, but at a lower PSNR. Whether that is a loss depends on the use.

| Operation | Cases | Our size over theirs | Our PSNR above theirs, dB |
|---|---:|---:|---:|
| GIF encode | 8 of 10 | 1.18x to 2.85x | 6.89 to 16.87 |
| HEIC encode | 6 of 10 | 1.23x to 1.73x | 0.43 to 2.77 |
| JPEG XL encode | 7 of 10 | 1.04x to 1.21x | 1.10 to 2.22 |
| WebP encode | 2 of 10 | 1.03x to 1.05x | 0.29 to 0.77 |

## PNG

Decode time in ms. Allocations are for the second image.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| source file | **notnil/img** | 4.66 | 33.7 | 159 | 24.3 | 4.84 | 21 | 16.9 |
| source file | image/png | 17.4 | 124 | 604 | 79.4 | 14.4 | 2220 | 11.7 |
| source file | WoozyMasta/png | 13.2 | 90.9 | 465 | 55.7 | 12.5 | 166 | 11.2 |

Encode time in ms.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| fast | **notnil/img** | 6.93 | 31.5 | 103 | 16.9 | 1.67 | 22 | 2.9 |
| fast | image/png | 41.8 | 239 | 1089 | 169 | 35.9 | 24 | 0.9 |
| fast | WoozyMasta/png | 34.6 | 198 | 893 | 119 | 27.1 | 19 | 0.9 |
| default | **notnil/img** | 36.5 | 94.9 | 374 | 45.4 | 5.04 | 25 | 1.9 |
| default | image/png | 52.5 | 428 | 1514 | 207 | 48.1 | 24 | 1.1 |
| default | WoozyMasta/png | 43.0 | 354 | 1236 | 147 | 34.1 | 19 | 1.1 |
| best | **notnil/img** | 194 | 342 | 2169 | 552 | 132 | 32 | 3.7 |
| best | image/png | 262 | 545 | 5050 | 1356 | 137 | 25 | 1.2 |
| best | WoozyMasta/png | 187 | 468 | 4158 | 888 | 101 | 21 | 1.5 |

Encoded size in kB.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| fast | **notnil/img** | 613.2 | 5508.0 | 20365.9 | 1253.6 | 119.8 |
| fast | image/png | 592.7 | 6883.2 | 20351.3 | 1229.6 | 126.9 |
| fast | WoozyMasta/png | 592.7 | 6883.2 | 20351.2 | 1229.1 | 126.9 |
| default | **notnil/img** | 561.1 | 5153.3 | 19190.4 | 1097.7 | 89.4 |
| default | image/png | 591.8 | 5214.4 | 19551.5 | 1205.6 | 109.3 |
| default | WoozyMasta/png | 591.8 | 5214.4 | 19551.3 | 1205.2 | 109.2 |
| best | **notnil/img** | 550.7 | 5098.9 | 18764.1 | 1060.0 | 84.9 |
| best | image/png | 564.4 | 5161.2 | 19054.8 | 1127.4 | 88.2 |
| best | WoozyMasta/png | 564.3 | 5161.2 | 19055.0 | 1127.4 | 88.2 |

## JPEG

Decode time in ms. Allocations are for the second image.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| q75 | **notnil/img** | 1.13 | 4.67 | 19.0 | 5.02 | 1.32 | 69 | 4.8 |
| q75 | image/jpeg | 3.89 | 31.2 | 124 | 52.7 | 12.1 | 8 | 4.2 |
| q75 | gen2brain/jpegn | 1.59 | 14.4 | 62.7 | 32.8 | 7.96 | 6 | 4.7 |
| q90 | **notnil/img** | 1.02 | 5.84 | 21.8 | 5.98 | 1.43 | 68 | 4.8 |
| q90 | image/jpeg | 4.61 | 40.9 | 155 | 57.5 | 12.4 | 6 | 4.2 |
| q90 | gen2brain/jpegn | 2.04 | 21.0 | 80.4 | 36.2 | 7.94 | 7 | 5.1 |
| q90prog | **notnil/img** | 4.80 | 48.4 | 172 | 47.1 | 8.00 | 145 | 15.4 |
| q90prog | image/jpeg | 9.10 | 83.8 | 310 | 107 | 21.4 | 14 | 20.9 |
| q90prog | gen2brain/jpegn | 6.51 | 65.3 | 249 | 89.0 | 16.0 | 12 | 21.7 |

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

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| q75 | **notnil/img** | 0.66 | 5.25 | 22.4 | 7.27 | 3.04 | 10 | 0.0 |
| q75 | image/jpeg | 9.36 | 74.7 | 296 | 95.3 | 46.5 | 7 | 0.0 |
| q75 | gen2brain/jpegn | 1.54 | 15.9 | 62.9 | 23.0 | 7.51 | 1 | 0.2 |
| q90 | **notnil/img** | 0.89 | 8.39 | 31.9 | 8.65 | 3.12 | 11 | 0.1 |
| q90 | image/jpeg | 10.6 | 91.0 | 343 | 101 | 46.7 | 7 | 0.0 |
| q90 | gen2brain/jpegn | 2.05 | 31.6 | 84.2 | 25.7 | 7.80 | 2 | 0.6 |
| q90 optimized | **notnil/img** | 1.80 | 11.9 | 43.3 | 11.3 | 3.57 | 40 | 0.3 |
| q90 optimized | gen2brain/jpegn | 2.64 | 26.0 | 99.5 | 30.1 | 8.46 | 0 | 0.0 |
| q90 progressive | **notnil/img** | 4.42 | 38.6 | 145 | 39.5 | 9.42 | 187 | 13.7 |
| q90 progressive | gen2brain/jpegn | 5.53 | 58.9 | 229 | 58.9 | 11.3 | 5 | 2.1 |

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
| q90 progressive | **notnil/img** | 73.3 | 843.3 | 3105.1 | 724.9 | 58.7 |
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

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| lossless | **notnil/img** | 3.21 | 17.6 | 104 | 12.9 | 1.90 | 4 | 11.1 |
| lossless | xfmoulet/qoi | 5.51 | 37.9 | 169 | 22.1 | 4.46 | 7 | 11.1 |

Encode time in ms.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| lossless | **notnil/img** | 3.97 | 8.06 | 41.9 | 5.49 | 1.13 | 9 | 0.0 |
| lossless | xfmoulet/qoi | 20.4 | 130 | 580 | 206 | 37.8* | 5570569 | 22.3 |

Encoded size in kB.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| lossless | **notnil/img** | 675.3 | 5527.0 | 22063.3 | 1380.0 | 300.5 |
| lossless | xfmoulet/qoi | 675.3 | 5527.0 | 22063.3 | 1379.7 | 296.8* |

## BMP

Decode time in ms. Allocations are for the second image.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| lossless | **notnil/img** | 0.21 | 0.98 | 6.42 | 2.50 | 0.94* | 15 | 11.1 |
| lossless | x/image/bmp | 0.75 | 5.79 | 26.8 | 12.7 | 2.70* | 5 | 11.1 |
| lossless | sergeymakinen/go-bmp | 0.74 | 5.64 | 26.6 | 13.1 | 2.06 | 5 | 11.1 |

Encode time in ms.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| lossless | **notnil/img** | 0.25 | 1.67 | 7.12 | 3.09 | 0.72 | 8 | 0.0 |
| lossless | x/image/bmp | 0.86 | 6.29 | 32.0 | 14.6 | 2.87* | 2 | 0.0 |
| lossless | sergeymakinen/go-bmp | 0.86 | 6.27 | 32.6 | 14.0 | 2.86* | 2 | 0.0 |

Encoded size in kB.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| lossless | **notnil/img** | 1179.7 | 8355.9 | 33423.4 | 16863.9 | 6140.1 |
| lossless | x/image/bmp | 1179.7 | 8355.9 | 33423.4 | 16863.9 | 6140.0* |
| lossless | sergeymakinen/go-bmp | 1179.7 | 8355.9 | 33423.4 | 16863.9 | 6140.0* |

## TIFF

Decode time in ms. Allocations are for the second image.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| deflate | **notnil/img** | 1.46 | 12.7 | 40.8 | 8.12 | 1.80 | 148 | 11.2 |
| deflate | x/image/tiff | 14.8 | 122 | 455 | 70.0 | 13.8 | 5556 | 17.4 |
| lzw | **notnil/img** | 1.39 | 12.6 | 44.4 | 10.0 | 2.41 | 148 | 11.2 |
| lzw | x/image/tiff | 13.9 | 105 | 410 | 115 | 32.2 | 673 | 14.7 |
| none | **notnil/img** | 0.19 | 1.40 | 12.1 | 5.09 | 0.83 | 14 | 11.3 |
| none | x/image/tiff | 1.28 | 10.7 | 65.7 | 28.9 | 1.57 | 22 | 19.5 |
| packbits | **notnil/img** | 0.23 | 1.10 | 8.03 | 2.99 | 3.37 | 147 | 11.1 |
| packbits | x/image/tiff | 2.19 | 17.0 | 70.2 | 35.2 | 42.1 | 2455 | 48.2 |

Encode time in ms.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| none | **notnil/img** | 0.64 | 4.49 | 22.9 | 9.23 | 0.57 | 49 | 8.4 |
| none | x/image/tiff | 0.11 | 0.98 | 4.42 | 2.76 | 0.56 | 22 | 0.0 |
| deflate | **notnil/img** | 23.1 | 91.8 | 366 | 33.2 | 5.05 | 146 | 19.2 |
| deflate | x/image/tiff | 33.3 | 283 | 975 | 104 | 18.3 | 54 | 17.9 |
| lzw | **notnil/img** | 6.07 | 26.5 | 118 | 35.7 | 9.34 | 117 | 26.6 |

Encoded size in kB.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| none | **notnil/img** | 1179.9 | 8356.1 | 33424.1 | 16864.3 | 6140.3 |
| none | x/image/tiff | 1573.1 | 11141.3 | 44564.7 | 22485.3 | 6140.2 |
| deflate | **notnil/img** | 590.3 | 5520.2 | 20050.4 | 1156.0 | 125.8 |
| deflate | x/image/tiff | 832.7 | 8197.7 | 30426.6 | 1317.6 | 106.6 |
| lzw | **notnil/img** | 665.9 | 6362.3 | 23118.2 | 1589.0 | 192.6 |

## GIF

Decode time in ms. Allocations are for the second image.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| q256 | **notnil/img** | 1.75 | 21.1 | 63.7 | 9.93 | 1.66 | 265 | 8.3 |
| q256 | image/gif | 3.97 | 33.7 | 111 | 30.9 | 7.50 | 268 | 5.6 |

Distance of the decoded picture from the original, PSNR in dB and SSIM.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q256 | **notnil/img** | 33.40 / 0.9541 | 39.55 / 0.9914 | 29.97 / 0.9476 | 47.54 / 0.9987 | 61.36 / 1.0000 |
| q256 | image/gif | 33.40 / 0.9541 | 39.55 / 0.9914 | 29.97 / 0.9476 | 47.54 / 0.9987 | 61.36 / 1.0000 |

Encode time in ms.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| nodither | **notnil/img** | 13.8 | 25.5 | 99.7 | 29.8 | 9.78 | 686 | 32.6 |
| nodither | image/gif | 261 | 1857 | 7506 | 3504 | 1064 | 11 | 2.9 |
| dither | **notnil/img** | 48.5 | 99.2 | 328 | 142 | 27.7 | 680 | 33.0 |
| dither | image/gif | 279 | 1934 | 7858 | 3721 | 1028 | 13 | 2.9 |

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

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| lossless | **notnil/img** | 6.96 | 43.9 | 223 | 34.0 | 6.35 | 33 | 15.4 |
| lossless | deepteams/webp | 9.91 | 70.6 | 289 | 25.2 | 6.31 | 30 | 16.7 |
| lossless | gen2brain/vpx | 14.4 | 115 | 439 | 103 | 23.2 | 24 | 15.0 |
| lossless | x/image/webp | 17.7 | 126 | 608 | 90.0 | 21.2 | 595 | 11.6 |
| q75 | **notnil/img** | 2.66 | 37.7 | 138 | 34.1 | 8.07 | 62 | 4.7 |
| q75 | deepteams/webp | 28.5 | 224 | 878 | 398 | 114 | 9 | 13.0 |
| q75 | gen2brain/vpx | 3.20 | 39.9 | 140 | 40.3 | 18.1 | 14 | 8.5 |
| q75 | x/image/webp | 9.18 | 99.4 | 360 | 95.1 | 27.4 | 13 | 4.6 |
| q90 | **notnil/img** | 5.53 | 84.1 | 254 | 47.9 | 8.79 | 60 | 4.7 |
| q90 | deepteams/webp | 31.6 | 259 | 986 | 390 | 104 | 10 | 13.5 |
| q90 | gen2brain/vpx | 5.43 | 82.4 | 258 | 51.5 | 17.8 | 16 | 10.0 |
| q90 | x/image/webp | 13.7 | 153 | 548 | 98.4 | 23.4 | 13 | 5.2 |

Distance of the decoded picture from the original, PSNR in dB and SSIM.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q75 | **notnil/img** | 36.04 / 0.9538 | 33.38 / 0.9250 | 32.45 / 0.9585 | 38.95 / 0.9962 | 46.30 / 0.9976 |
| q75 | deepteams/webp | 36.75 / 0.9543 | 33.46 / 0.9254 | 32.90 / 0.9589 | 39.17 / 0.9957 | 46.47 / 0.9976 |
| q75 | gen2brain/vpx | 29.42 / 0.9480 | 28.22 / 0.8845 | 26.46 / 0.9164 | 25.95 / 0.8806 | 27.61 / 0.7587 |
| q75 | x/image/webp | 29.42 / 0.9480 | 28.22 / 0.8845 | 26.46 / 0.9164 | 25.95 / 0.8806 | 27.61 / 0.7587 |
| q90 | **notnil/img** | 38.65 / 0.9754 | 38.28 / 0.9843 | 35.54 / 0.9819 | 42.77 / 0.9990 | 50.78 / 0.9993 |
| q90 | deepteams/webp | 39.95 / 0.9760 | 38.88 / 0.9848 | 36.33 / 0.9824 | 43.13 / 0.9987 | 50.75 / 0.9993 |
| q90 | gen2brain/vpx | 29.88 / 0.9701 | 29.10 / 0.9431 | 27.02 / 0.9399 | 26.10 / 0.8837 | 27.65 / 0.7604 |
| q90 | x/image/webp | 29.88 / 0.9701 | 29.10 / 0.9431 | 27.02 / 0.9399 | 26.10 / 0.8837 | 27.65 / 0.7604 |

Encode time in ms.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| q75 | **notnil/img** | 12.2 | 104 | 384 | 128 | 51.7 | 22082 | 15.0 |
| q75 | deepteams/webp | 66.9 | 553 | 2212 | 844 | 2047 | 161 | 8.3 |
| q75 | gen2brain/vpx | 38.1 | 372 | 1358 | 405 | 599 | 45 | 26.0 |
| q90 | **notnil/img** | 16.4 | 157 | 510 | 136 | 49.5 | 22107 | 17.3 |
| q90 | deepteams/webp | 76.9 | 777 | 2708 | 897 | 2194 | 178 | 5.8 |
| q90 | gen2brain/vpx | 49.5 | 545 | 1855 | 475 | 593 | 48 | 44.5 |
| q75 fast | **notnil/img** | 11.1 | 95.1 | 374 | 114 | 36.3 | 22081 | 15.0 |
| q75 best | **notnil/img** | 22.1 | 197 | 743 | 253 | 99.2 | 33114 | 15.5 |
| lossless | **notnil/img** | 78.4 | 609 | 2377 | 497 | 88.7 | 59152 | 263.3 |
| lossless | deepteams/webp | 112 | 847 | 4239 | 2661 | 587 | 668 | 194.8 |
| lossless | gen2brain/vpx | 214 | 1309 | 8340 | 2748 | 753 | 0 | 0.0 |
| lossless fast | **notnil/img** | 46.5 | 246 | 1101 | 129 | 28.1 | 20774 | 275.9 |
| lossless best | **notnil/img** | 94.2 | 626 | 10038 | 928 | 141 | 60376 | 266.0 |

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

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| q60 | **notnil/img** | 7.54 | 70.5 | 180 | 42.5 | 8.47 | 717 | 30.3 |
| q60 | gen2brain/gav1d | 7.82 | 75.1 | 133 | 52.1 | 16.7 | 115 | 9.6 |
| q80 | **notnil/img** | 11.6 | 114 | 267 | 52.4 | 9.12 | 754 | 42.5 |
| q80 | gen2brain/gav1d | 11.3 | 115 | 219 | 61.6 | 16.9 | 116 | 10.4 |

Distance of the decoded picture from the original, PSNR in dB and SSIM.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q60 | **notnil/img** | 37.12 / 0.9641 | 33.90 / 0.9263 | 32.51 / 0.9608 | 41.23 / 0.9984 | 48.65 / 0.9991 |
| q60 | gen2brain/gav1d | 37.12 / 0.9641 | 33.90 / 0.9263 | 32.51 / 0.9608 | 41.23 / 0.9984 | 48.65 / 0.9991 |
| q80 | **notnil/img** | 39.09 / 0.9774 | 37.57 / 0.9762 | 35.40 / 0.9806 | 43.02 / 0.9993 | 51.83 / 0.9997 |
| q80 | gen2brain/gav1d | 39.09 / 0.9774 | 37.57 / 0.9762 | 35.40 / 0.9806 | 43.02 / 0.9993 | 51.83 / 0.9997 |

Encode time in ms.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| q60 | **notnil/img** | 77.0 | 708 | 2255 | 611 | 103 | 14498 | 76.4 |
| q60 | gen2brain/gav1d | 146 | 1339 | 2958 | 2077 | 557 | 97 | 14.2 |
| q80 | **notnil/img** | 94.5 | 908 | 2657 | 585 | 102 | 17398 | 103.6 |
| q80 | gen2brain/gav1d | 192 | 1823 | 3894 | 2418 | 541 | 100 | 19.7 |
| q60 fast | **notnil/img** | 33.7 | 246 | 968 | 295 | 66.7 | 14956 | 73.1 |
| q60 best | **notnil/img** | 397 | 4322 | 12656 | 2237 | 372 | 14458 | 86.5 |
| lossless | **notnil/img** | 151 | 1034 | 3166 | 697 | 116 | 23625 | 259.2 |

Encoded size in kB.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q60 | **notnil/img** | 17.9 | 283.2 | 1384.7 | 336.4 | 15.3 |
| q60 | gen2brain/gav1d | 21.5 | 369.3 | 1521.8 | 415.2 | 17.7 |
| q80 | **notnil/img** | 32.5 | 688.5 | 2209.4 | 441.5 | 20.9 |
| q80 | gen2brain/gav1d | 41.6 | 742.1 | 2507.5 | 572.7 | 25.3 |
| q60 fast | **notnil/img** | 19.0 | 286.7 | 1429.6 | 419.1 | 18.6 |
| q60 best | **notnil/img** | 17.5 | 284.3 | 1359.5 | 254.9 | 13.7 |
| lossless | **notnil/img** | 553.8 | 5494.4 | 19704.5 | 2902.4 | 145.5 |

Quality of the encoded picture, PSNR in dB and SSIM.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q60 | **notnil/img** | 37.22 / 0.9565 | 33.75 / 0.9122 | 33.95 / 0.9625 | 41.55 / 0.9964 | 47.64 / 0.9959 |
| q60 | gen2brain/gav1d | 37.50 / 0.9581 | 34.37 / 0.9312 | 34.17 / 0.9632 | 40.12 / 0.9930 | 47.36 / 0.9971 |
| q80 | **notnil/img** | 39.49 / 0.9713 | 37.76 / 0.9784 | 36.10 / 0.9760 | 43.92 / 0.9988 | 50.78 / 0.9990 |
| q80 | gen2brain/gav1d | 39.97 / 0.9745 | 38.15 / 0.9794 | 36.34 / 0.9793 | 43.05 / 0.9977 | 50.66 / 0.9991 |
| q60 fast | **notnil/img** | 37.05 / 0.9552 | 33.67 / 0.9095 | 33.85 / 0.9617 | 40.61 / 0.9939 | 46.83 / 0.9956 |
| q60 best | **notnil/img** | 37.33 / 0.9574 | 33.84 / 0.9136 | 34.04 / 0.9633 | 42.06 / 0.9979 | 48.97 / 0.9982 |

## JPEG XL

Decode time in ms. Allocations are for the second image.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| lossless | **notnil/img** | 18.3 | 107 | 399 | 189 | 68.1 | 2089 | 46.9 |
| lossless | gen2brain/jxl | 45.4 | 249 | 988 | 363 | 143 | 2379 | 108.6 |
| lossless | kovidgoyal/jxl | 46.3 | 241 | 1087 | 362 | 136 | 2379 | 108.6 |
| q90 | **notnil/img** | 12.6 | 67.3 | 289 | 151 | 62.2 | 360 | 51.2 |
| q90 | gen2brain/jxl | 14.6 | 101 | 319 | 133 | 67.8 | 497 | 93.6 |
| q90 | kovidgoyal/jxl | 14.8 | 99.4 | 304 | 136 | 65.6 | 497 | 93.6 |

Distance of the decoded picture from the original, PSNR in dB and SSIM.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q90 | **notnil/img** | 39.55 / 0.9803 | 36.87 / 0.9714 | 35.05 / 0.9807 | 46.69 / 0.9993 | 55.47 / 0.9999 |
| q90 | gen2brain/jxl | 39.55 / 0.9803 | 36.87 / 0.9714 | 35.05 / 0.9807 | 46.69 / 0.9993 | 55.47 / 0.9999 |
| q90 | kovidgoyal/jxl | 39.55 / 0.9803 | 36.87 / 0.9714 | 35.05 / 0.9807 | 46.69 / 0.9993 | 55.47 / 0.9999 |

Encode time in ms.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| q90 | **notnil/img** | 51.3 | 228 | 721 | 295 | 122 | 19025 | 385.5 |
| q90 | gen2brain/jxl | 193 | 1289 | 5034 | 2296 | 607 | 5581222 | 111.6 |
| q90 | kovidgoyal/jxl | 192 | 1291 | 4521 | 2307 | 568 | 5581225 | 111.6 |
| q90 fast | **notnil/img** | 31.7 | 152 | 558 | 237 | 71.8 | 4442 | 324.6 |
| q90 fast | kovidgoyal/jxl | 69.2 | 297 | 1166 | 606 | 167 | 5581690 | 109.3 |
| lossless | **notnil/img** | 168 | 441 | 1313 | 552 | 227 | 37586 | 322.4 |
| lossless | gen2brain/jxl | 938 | 4897 | 19417 | 9723 | 3376 | 5594982 | 277.6 |
| lossless | kovidgoyal/jxl | 937 | 4917 | 19821 | 9845 | 3350 | 5594994 | 277.6 |
| lossless fast | **notnil/img** | 20.4 | 108 | 422 | 151 | 58.1 | 2897 | 208.4 |
| lossless fast | kovidgoyal/jxl | 147 | 645 | 2648 | 1192 | 386 | 5579034 | 196.7 |
| lossless best | **notnil/img** | 1597 | 1133 | 2469 | 1277 | 965 | 65535 | 572.6 |

Encoded size in kB.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q90 | **notnil/img** | 60.3 | 930.9 | 3128.5 | 645.6 | 45.9 |
| q90 | gen2brain/jxl | 56.1 | 768.3 | 2684.6 | 605.7 | 44.3 |
| q90 | kovidgoyal/jxl | 56.1 | 768.3 | 2684.6 | 605.7 | 44.3 |
| q90 fast | **notnil/img** | 61.1 | 906.2 | 3124.0 | 688.0 | 46.4 |
| q90 fast | kovidgoyal/jxl | 60.1 | 843.7 | 2972.8 | 627.4 | 44.2 |
| lossless | **notnil/img** | 383.9 | 3590.7 | 13079.2 | 765.7 | 43.9 |
| lossless | gen2brain/jxl | 405.5 | 3567.5 | 13427.4 | 814.5 | 39.7 |
| lossless | kovidgoyal/jxl | 405.5 | 3567.5 | 13427.4 | 814.5 | 39.7 |
| lossless fast | **notnil/img** | 452.4 | 3846.3 | 15567.2 | 1001.3 | 52.3 |
| lossless fast | kovidgoyal/jxl | 455.5 | 3844.1 | 15695.8 | 1031.6 | 54.1 |
| lossless best | **notnil/img** | 378.9 | 3551.7 | 13031.5 | 649.7 | 41.1 |

Quality of the encoded picture, PSNR in dB and SSIM.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q90 | **notnil/img** | 39.78 / 0.9810 | 38.48 / 0.9857 | 36.77 / 0.9850 | 43.06 / 0.9975 | 53.32 / 0.9992 |
| q90 | gen2brain/jxl | 38.23 / 0.9749 | 36.43 / 0.9712 | 34.90 / 0.9774 | 43.06 / 0.9963 | 51.10 / 0.9987 |
| q90 | kovidgoyal/jxl | 38.23 / 0.9749 | 36.43 / 0.9712 | 34.90 / 0.9774 | 43.06 / 0.9963 | 51.10 / 0.9987 |
| q90 fast | **notnil/img** | 39.74 / 0.9809 | 38.41 / 0.9854 | 36.64 / 0.9847 | 42.58 / 0.9967 | 52.70 / 0.9990 |
| q90 fast | kovidgoyal/jxl | 38.31 / 0.9754 | 37.16 / 0.9770 | 35.55 / 0.9795 | 43.60 / 0.9966 | 50.98 / 0.9987 |

## HEIC

Decode time in ms. Allocations are for the second image.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| q50 | **notnil/img** | 4.31 | 35.4 | 114 | 32.6 | 6.89 | 251 | 14.6 |
| q50 | gen2brain/h265 | 14.8 | 109 | 342 | 103 | 36.6 | 4177 | 28.1 |
| q75 | **notnil/img** | 8.51 | 57.0 | 208 | 35.1 | 6.24 | 236 | 13.7 |
| q75 | gen2brain/h265 | 21.7 | 149 | 566 | 118 | 35.2 | 154 | 28.9 |

Distance of the decoded picture from the original, PSNR in dB and SSIM.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha |
|---|---|---:|---:|---:|---:|---:|
| q50 | **notnil/img** | 38.10 / 0.9710 | 36.26 / 0.9713 | 34.23 / 0.9774 | 41.61 / 0.9988 | 51.55 / 0.9998 |
| q50 | gen2brain/h265 | 38.93 / 0.9710 | 36.36 / 0.9714 | 34.58 / 0.9775 | 41.86 / 0.9988 | 51.20 / 0.9998 |
| q75 | **notnil/img** | 41.59 / 0.9967 | 42.91 / 0.9980 | 37.42 / 0.9977 | 44.43 / 0.9998 | 53.92 / 1.0000 |
| q75 | gen2brain/h265 | 43.86 / 0.9967 | 43.86 / 0.9982 | 38.19 / 0.9979 | 44.87 / 0.9998 | 53.29 / 1.0000 |

Encode time in ms.

| Setting | Library | kodim23 | clic | mosaic11mp | screenshot | gui-alpha | Allocations | MB allocated |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| q50 | **notnil/img** | 63.8 | 681 | 1931 | 365 | 82.7 | 6934 | 42.7 |
| q50 | gen2brain/h265 | 248 | 2913 | 9634 | 2783 | 618 | 6331 | 18.4 |
| q75 | **notnil/img** | 101 | 669 | 2529 | 373 | 88.2 | 7171 | 55.2 |
| q75 | gen2brain/h265 | 478 | 4347 | 14939 | 3159 | 659 | 162 | 32.7 |
| q50 fast | **notnil/img** | 32.3 | 317 | 1062 | 215 | 45.1 | 6901 | 42.1 |
| q50 best | **notnil/img** | 111 | 1452 | 4162 | 840 | 148 | 6930 | 42.9 |
| lossless | **notnil/img** | 115 | 793 | 2973 | 428 | 75.6 | 7465 | 113.9 |
| lossless | gen2brain/h265 | 16.1* | 114* | 468* | 235* | 113* | 154 | 65.3 |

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
