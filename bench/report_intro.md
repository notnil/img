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
