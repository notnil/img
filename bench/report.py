"""Turn the results of the benchmark program into Markdown.

    python3 report.py RESULT.json... > ../BENCHMARKS.md

The text in front of the tables comes from report_intro.md.
"""
import json
import os
import statistics
import sys

OURS = "notnil/img"
OURS_RGB = "notnil/img to RGB"
RETURN_RGB = {"deepteams/webp", "gen2brain/h265"}  # decoders of lossy files that do not return YCbCr
FORMATS = ["png", "jpeg", "qoi", "bmp", "tiff", "gif", "webp", "avif", "jxl", "heic"]
NAMES = {"jpeg": "JPEG", "webp": "WebP", "jxl": "JPEG XL"}
MARGIN = 1.03  # smaller differences are noise

rows = []
for name in sys.argv[1:]:
    with open(name) as f:
        rows += json.load(f) or []
images = sorted({r["image"] for r in rows})


def title(fmt):
    return NAMES.get(fmt, fmt.upper())


def pick(**want):
    return [r for r in rows if all(r[k] == v for k, v in want.items())]


def rivals(r):
    """The results that r can be compared with: the same work, by others, without errors."""
    if r["lib"] not in (OURS, OURS_RGB) or r.get("err"):
        return []
    found = [o for o in pick(format=r["format"], op=r["op"], setting=r["setting"], image=r["image"]) if o["lib"] not in (OURS, OURS_RGB) and o["ms"] and not o.get("err")]
    if r["op"] == "decode" and r.get("psnr"):
        found = [o for o in found if (o["lib"] in RETURN_RGB) == (r["lib"] == OURS_RGB)]
    return found


def ordered(values):
    return list(dict.fromkeys(values))


def ms(v):
    return f"{v:.0f}" if v >= 100 else f"{v:.1f}" if v >= 10 else f"{v:.2f}"


def table(head, lines):
    out = ["| " + " | ".join(head) + " |", "|" + "---|" * 2 + "---:|" * (len(head) - 2)]
    return "\n".join(out + ["| " + " | ".join(x) + " |" for x in lines])


def grid(fmt, op, cell, tail=False, lossy=None):
    """One line for each setting and library, one column for each image."""
    part = pick(format=fmt, op=op)
    if lossy is not None:
        part = [r for r in part if bool(r.get("psnr")) == lossy]
    lines = []
    for setting in ordered(r["setting"] for r in part):
        for lib in ordered(r["lib"] for r in part if r["setting"] == setting):
            line = [setting, f"**{lib}**" if lib in (OURS, OURS_RGB) else lib]
            found = {r["image"]: r for r in part if r["setting"] == setting and r["lib"] == lib}
            for i in images:
                r = found.get(i)
                line.append("" if r is None else "fails" if r.get("err") and not r["ms"] else cell(r) + ("*" if r.get("err") else ""))
            if tail:
                r = found.get(images[1])
                line += [f"{r['allocs']}", f"{r['alloc_bytes'] / 1e6:.1f}", f"{r['first_bytes'] / 1e6:.1f}"] if r else ["", "", ""]
            lines.append(line)
    if not lines:
        return ""
    head = ["Setting", "Library"] + [short(i) for i in images] + (["Allocations", "MB allocated", "MB first call"] if tail else [])
    return table(head, lines)


def short(image):
    return image.split("-", 1)[1]


def verdicts():
    """Compare with the best of the others for each measurement."""
    won, lost = {}, []
    for r in rows:
        others = rivals(r)
        if not others:
            continue
        what = f"{title(r['format'])} {r['op']}"
        score = won.setdefault(what, {"speed": [0, 0, []], "size": [0, 0, []]})
        best = min(others, key=lambda o: o["ms"])
        ratio = best["ms"] / r["ms"]
        score["speed"][0] += ratio >= 1
        score["speed"][1] += 1
        score["speed"][2].append(ratio)
        if ratio * MARGIN < 1:
            lost.append((what, r["setting"], short(r["image"]), "time", f"{ms(r['ms'])} ms", f"{ms(best['ms'])} ms", best["lib"]))
        if r["op"] == "encode":
            if r.get("psnr"):
                # Bigger counts as a loss only if the quality is not better.
                for o in others:
                    if o["size"] * MARGIN < r["size"] and o["psnr"] >= r["psnr"] - 0.05:
                        lost.append((what, r["setting"], short(r["image"]), "size", f"{r['size'] / 1000:.1f} kB, {r['psnr']:.2f} dB", f"{o['size'] / 1000:.1f} kB, {o['psnr']:.2f} dB", o["lib"]))
                        break
                else:
                    o = max(others, key=lambda o: o["psnr"] if o["size"] <= r["size"] * 1.005 else 0)
                    if o["size"] <= r["size"] * 1.005 and o["psnr"] > r["psnr"] + 0.1:
                        lost.append((what, r["setting"], short(r["image"]), "quality", f"{r['size'] / 1000:.1f} kB, {r['psnr']:.2f} dB", f"{o['size'] / 1000:.1f} kB, {o['psnr']:.2f} dB", o["lib"]))
            else:
                o = min(others, key=lambda o: o["size"])
                score["size"][0] += r["size"] <= o["size"]
                score["size"][1] += 1
                score["size"][2].append(o["size"] / r["size"])
                if o["size"] * 1.005 < r["size"]:
                    lost.append((what, r["setting"], short(r["image"]), "size", f"{r['size'] / 1000:.1f} kB", f"{o['size'] / 1000:.1f} kB", o["lib"]))
    return won, lost


def compromises():
    """Collect what is worse by degree: memory, decoded quality, bigger files."""
    memory, first, decoded, bigger = {}, {}, {}, {}
    for r in rows:
        others = rivals(r)
        if not others:
            continue
        what = f"{title(r['format'])} {r['op']}"
        for key, table in ("alloc_bytes", memory), ("first_bytes", first):
            least = min(o[key] for o in others)
            m = table.setdefault(what, [0, 0, []])
            m[1] += 1
            if r[key] > 1.5 * least and r[key] - least > 1e6:
                m[0] += 1
                m[2].append((r[key] - least) / 1e6)
        if not r.get("psnr"):
            continue
        if r["op"] == "decode":
            best = max(others, key=lambda o: o["psnr"])
            d = decoded.setdefault(what, [0, 0, []])
            d[1] += 1
            if best["psnr"] > r["psnr"] + 0.1:
                d[0] += 1
                d[2].append(best["psnr"] - r["psnr"])
        else:
            o = min(others, key=lambda o: o["size"])
            b = bigger.setdefault(what, [0, 0, [], []])
            b[1] += 1
            if o["size"] * MARGIN < r["size"] and o["psnr"] < r["psnr"] - 0.05:
                b[0] += 1
                b[2].append(r["size"] / o["size"])
                b[3].append(r["psnr"] - o["psnr"])
    return memory, first, decoded, bigger


def span(v, form):
    return form.format(min(v)) + " to " + form.format(max(v))


won, lost = verdicts()
with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "report_intro.md")) as f:
    print(f.read().rstrip())

print("\n## Summary\n")
print("Speed is that of this library over the fastest other one for the same setting and image.\n")
lines = []
for what, s in won.items():
    v = s["speed"][2]
    lines.append([what, f"{s['speed'][0]} of {s['speed'][1]}", f"{statistics.median(v):.1f}x", f"{min(v):.2f}x to {max(v):.1f}x"])
out = ["| Operation | Fastest in | Median speed | Range |", "|---|---:|---:|---:|"]
print("\n".join(out + ["| " + " | ".join(x) + " |" for x in lines]))

print("\n## Losses\n")
print("Every case where another library is more than 3% faster, or makes a file that is smaller at the same quality or better. Lossless files count when they are more than 0.5% smaller.\n")
out = ["| Operation | Setting | Image | What | Ours | Best other | Library |", "|---|---|---|---|---:|---:|---|"]
print("\n".join(out + ["| " + " | ".join(x) + " |" for x in lost]))

memory, first, decoded, bigger = compromises()
print("\nMemory: cases where this library allocates more than 1.5 times as much as the leanest other one, and by how much. Repeated calls reuse buffers; the first call has none to reuse.\n")
for name, cases in ("Repeated calls", memory), ("First call", first):
    out = [f"| {name} | Cases | MB more |", "|---|---:|---:|"]
    print("\n".join(out + [f"| {k} | {v[0]} of {v[1]} | {span(v[2], '{:.1f}')} |" for k, v in cases.items() if v[0]]) + "\n")
print("Decoded quality: cases where another decoder gets closer to the original from the same lossy file, by more than 0.1 dB.\n")
out = ["| Operation | Cases | dB closer |", "|---|---:|---:|"]
print("\n".join(out + [f"| {k} | {v[0]} of {v[1]} | {span(v[2], '{:.2f}')} |" for k, v in decoded.items() if v[0]]))
print("\nBigger files: cases where another encoder makes a file more than 3% smaller for the same setting, but at a lower PSNR. Whether that is a loss depends on the use.\n")
out = ["| Operation | Cases | Our size over theirs | Our PSNR above theirs, dB |", "|---|---:|---:|---:|"]
print("\n".join(out + [f"| {k} | {v[0]} of {v[1]} | {span(v[2], '{:.2f}x')} | {span(v[3], '{:.2f}')} |" for k, v in bigger.items() if v[0]]))

for fmt in FORMATS:
    if not pick(format=fmt):
        continue
    print(f"\n## {title(fmt)}\n")
    print("Decode time in ms. Allocations are for the second image.\n")
    print(grid(fmt, "decode", lambda r: ms(r["ms"]), tail=True))
    quality = grid(fmt, "decode", lambda r: f"{r['psnr']:.2f} / {r['ssim']:.4f}", lossy=True)
    if quality:
        print("\nDistance of the decoded picture from the original, PSNR in dB and SSIM.\n")
        print(quality)
    print("\nEncode time in ms.\n")
    print(grid(fmt, "encode", lambda r: ms(r["ms"]), tail=True))
    print("\nEncoded size in kB.\n")
    print(grid(fmt, "encode", lambda r: f"{r['size'] / 1000:.1f}"))
    quality = grid(fmt, "encode", lambda r: f"{r['psnr']:.2f} / {r['ssim']:.4f}", lossy=True)
    if quality:
        print("\nQuality of the encoded picture, PSNR in dB and SSIM.\n")
        print(quality)
if any(r.get("err") and r["ms"] for r in rows):
    print("\n\\* The pixels differ from the source although the setting is lossless. These results are left out of the summary. For BMP it is the alpha of `gui-alpha`: the header of that file does not say that the fourth byte is alpha, and go-bmp reads it as alpha while the others, ours included, take the picture as opaque.")
