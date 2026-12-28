"""Decode HEIF files with libheif, as bundled with pillow_heif, and print a
hash of the planes of each. Reads paths from standard input."""
import ctypes, glob, hashlib, os, sys

import pillow_heif

libs = os.path.join(os.path.dirname(pillow_heif.__file__), "..", "pillow_heif.libs")
for name in ("libsharpyuv*", "libx265*", "libde265*", "libheif*"):
    for path in glob.glob(os.path.join(libs, name)):
        lib = ctypes.CDLL(path, mode=ctypes.RTLD_GLOBAL)


class Error(ctypes.Structure):
    _fields_ = [("code", ctypes.c_int), ("sub", ctypes.c_int), ("message", ctypes.c_char_p)]


P = ctypes.c_void_p
for name, res, args in (
    ("heif_context_alloc", P, []),
    ("heif_context_free", None, [P]),
    ("heif_context_read_from_file", Error, [P, ctypes.c_char_p, P]),
    ("heif_context_get_primary_image_handle", Error, [P, ctypes.POINTER(P)]),
    ("heif_image_handle_release", None, [P]),
    ("heif_decode_image", Error, [P, ctypes.POINTER(P), ctypes.c_int, ctypes.c_int, P]),
    ("heif_image_get_plane_readonly", P, [P, ctypes.c_int, ctypes.POINTER(ctypes.c_int)]),
    ("heif_image_get_width", ctypes.c_int, [P, ctypes.c_int]),
    ("heif_image_get_height", ctypes.c_int, [P, ctypes.c_int]),
    ("heif_image_get_bits_per_pixel_range", ctypes.c_int, [P, ctypes.c_int]),
    ("heif_image_release", None, [P]),
):
    f = getattr(lib, name)
    f.restype, f.argtypes = res, args


def planes(path):
    ctx = lib.heif_context_alloc()
    try:
        e = lib.heif_context_read_from_file(ctx, path.encode(), None)
        if e.code:
            return "error " + e.message.decode()
        handle, img = P(), P()
        e = lib.heif_context_get_primary_image_handle(ctx, ctypes.byref(handle))
        if e.code:
            return "error " + e.message.decode()
        e = lib.heif_decode_image(handle, ctypes.byref(img), 99, 99, None)
        lib.heif_image_handle_release(handle)
        if e.code:
            return "error " + e.message.decode()
        out = []
        for c in range(3):
            st = ctypes.c_int()
            p = lib.heif_image_get_plane_readonly(img, c, ctypes.byref(st))
            if not p:
                continue
            w, h = lib.heif_image_get_width(img, c), lib.heif_image_get_height(img, c)
            depth = lib.heif_image_get_bits_per_pixel_range(img, c)
            n = w * (2 if depth > 8 else 1)
            b = b"".join(ctypes.string_at(p + y * st.value, n) for y in range(h))
            out.append(f"{w}x{h}/{depth}:{hashlib.sha256(b).hexdigest()[:16]}")
        lib.heif_image_release(img)
        return " ".join(out)
    finally:
        lib.heif_context_free(ctx)


for line in sys.stdin:
    print(planes(line.rstrip("\n")).replace("\n", " "), flush=True)
