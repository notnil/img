#!/usr/bin/env python3
"""Reference codecs for the benchmarks, backed by the C libraries that ship
with Pillow, imagecodecs and pillow-heif.

    reference.py encode SRC_DIR OUT_DIR [format ...]   make the files decoders are timed on
    reference.py decode FORMAT < file > png            decode with a C library
    reference.py batch FORMAT OUT_DIR < file-list      decode many files
"""
import io
import os
import sys

import numpy as np
from PIL import Image


def pil_bytes(im, fmt, **kw):
    b = io.BytesIO()
    im.save(b, fmt, **kw)
    return b.getvalue()


def encoders(im):
    import imagecodecs as ic
    rgb = im.convert("RGB")
    a = np.asarray(im)

    def heic(q):
        import pillow_heif
        pillow_heif.register_heif_opener()
        return pil_bytes(im, "HEIF", quality=q)

    return {
        "jpeg": {
            "q75": lambda: pil_bytes(rgb, "JPEG", quality=75),
            "q90": lambda: pil_bytes(rgb, "JPEG", quality=90),
            "q90prog": lambda: pil_bytes(rgb, "JPEG", quality=90, progressive=True),
        },
        "qoi": {"lossless": lambda: ic.qoi_encode(a)},
        "bmp": {"lossless": lambda: pil_bytes(im, "BMP")},
        "tiff": {
            "none": lambda: pil_bytes(im, "TIFF"),
            "lzw": lambda: pil_bytes(im, "TIFF", compression="tiff_lzw", tiffinfo={317: 2}),
            "deflate": lambda: pil_bytes(im, "TIFF", compression="tiff_adobe_deflate", tiffinfo={317: 2}),
            "packbits": lambda: pil_bytes(im, "TIFF", compression="packbits"),
        },
        "gif": {"q256": lambda: pil_bytes(rgb.quantize(256, dither=Image.Dither.NONE), "GIF")},
        "webp": {
            "q75": lambda: ic.webp_encode(a, level=75, method=4),
            "q90": lambda: ic.webp_encode(a, level=90, method=4),
            "lossless": lambda: ic.webp_encode(a, lossless=True, method=4, level=75),
        },
        "avif": {
            "q60": lambda: ic.avif_encode(a, level=60, speed=6, pixelformat="yuv420", numthreads=4),
            "q80": lambda: ic.avif_encode(a, level=80, speed=6, pixelformat="yuv420", numthreads=4),
        },
        "jxl": {
            "q90": lambda: ic.jpegxl_encode(a, distance=1.0, effort=7, numthreads=4),
            "lossless": lambda: ic.jpegxl_encode(a, lossless=True, effort=3, numthreads=4),
        },
        "heic": {"q50": lambda: heic(50), "q75": lambda: heic(75)},
    }


def decode(fmt, data):
    import imagecodecs as ic
    if fmt == "heic":
        import pillow_heif
        pillow_heif.register_heif_opener()
    if fmt in ("png", "jpeg", "bmp", "gif", "tiff", "heic"):
        im = Image.open(io.BytesIO(data))
        return im if im.mode in ("RGBA", "L", "I;16") else im.convert("RGBA" if "transparency" in im.info else "RGB")
    a = {"qoi": ic.qoi_decode, "webp": ic.webp_decode, "avif": ic.avif_decode, "jxl": ic.jpegxl_decode}[fmt](data)
    if fmt == "jxl" and a.ndim == 4 or a.ndim == 3 and a.shape[2] > 4:
        a = a[0]  # the first frame of an animation
    if a.dtype.kind == "f":
        a = np.rint(np.clip(a, 0, 1) * 255).astype(np.uint8)
    if a.dtype != np.uint8:
        top = 65535
        if fmt == "avif":  # samples keep the depth of the file
            top = 4095 if data[data.index(b"av1C") + 6] & 0x20 else 1023
        if fmt == "jxl":  # likewise, but the header is harder to read
            top = next(t for t in (1023, 4095, 65535) if a.max() <= t)
        a = np.rint(a * (255 / top)).astype(np.uint8)
    return Image.fromarray(a[..., 0] if a.ndim == 3 and a.shape[2] == 1 else a)


def main():
    if sys.argv[1] == "decode":
        im = decode(sys.argv[2], sys.stdin.buffer.read())
        im.save(sys.stdout.buffer, "PNG", compress_level=1)
        return
    if sys.argv[1] == "batch":
        # Read file names from stdin and write a PNG, or an .err file, for each.
        fmt, out = sys.argv[2], sys.argv[3]
        os.makedirs(out, exist_ok=True)
        for i, f in enumerate(sys.stdin.read().split("\n")):
            if not f:
                continue
            path = os.path.join(out, "%05d" % i)
            try:
                with open(f, "rb") as h:
                    im = decode(fmt, h.read())
                im.save(path + ".png", "PNG", compress_level=1)
            except Exception as e:
                with open(path + ".err", "w") as h:
                    h.write(str(e))
        return
    src, out, only = sys.argv[2], sys.argv[3], sys.argv[4:]
    for f in sorted(os.listdir(src)):
        im = Image.open(os.path.join(src, f))
        im.load()
        for fmt, sets in encoders(im).items():
            if only and fmt not in only:
                continue
            os.makedirs(os.path.join(out, fmt), exist_ok=True)
            for name, fn in sets.items():
                path = os.path.join(out, fmt, os.path.splitext(f)[0] + "." + name)
                if os.path.exists(path):
                    continue
                try:
                    data = fn()
                except Exception as e:
                    print("skip", path, e, file=sys.stderr)
                    continue
                with open(path, "wb") as o:
                    o.write(data)


main()
