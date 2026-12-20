"""Puts scout's and Chromium's screenshots side by side, with a third panel
marking the pixels that differ in red: results/compare-<page>.png."""
import os
import sys

from PIL import Image, ImageChops, ImageDraw, ImageFont

HERE = os.path.dirname(os.path.abspath(__file__))
RESULTS = os.environ.get("RESULTS_DIR", os.path.join(HERE, "results"))


def font(size):
    for p in ("/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf",
              "/usr/share/fonts/truetype/liberation/LiberationSans-Bold.ttf"):
        try:
            return ImageFont.truetype(p, size)
        except OSError:
            pass
    return ImageFont.load_default()


def compose(name, label_font):
    a = Image.open(os.path.join(RESULTS, f"shot-{name}-scout.png")).convert("RGB")
    b = Image.open(os.path.join(RESULTS, f"shot-{name}-chrome.png")).convert("RGB")
    w, h = max(a.width, b.width), max(a.height, b.height)
    pa = Image.new("RGB", (w, h), "white")
    pa.paste(a, (0, 0))
    pb = Image.new("RGB", (w, h), "white")
    pb.paste(b, (0, 0))
    mask = ImageChops.difference(pa, pb).convert("L").point(lambda v: 255 if v > 40 else 0)
    changed = mask.histogram()[255] / (w * h) * 100
    faded = Image.blend(pb, Image.new("RGB", (w, h), "white"), 0.75)
    overlay = Image.composite(Image.new("RGB", (w, h), (230, 30, 30)), faded, mask)
    gap, top = 16, 44
    out = Image.new("RGB", (w * 3 + gap * 2, h + top), (40, 44, 52))
    d = ImageDraw.Draw(out)
    panels = [(pa, f"scout  ({a.width}x{a.height})"),
              (pb, f"Chromium  ({b.width}x{b.height})"),
              (overlay, f"differing pixels: {changed:.1f}%")]
    for i, (img, label) in enumerate(panels):
        x = i * (w + gap)
        out.paste(img, (x, top))
        d.text((x + 8, 10), label, fill="white", font=label_font)
    path = os.path.join(RESULTS, f"compare-{name}.png")
    out.save(path, optimize=True)
    print(f"{path}: {changed:.1f}% of pixels differ")


if __name__ == "__main__":
    f = font(22)
    for page in sys.argv[1:] or ["index", "layout"]:
        compose(page, f)
