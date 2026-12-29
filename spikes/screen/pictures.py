"""Writes the pictures bench scrolls: a page of text and a column of photos, as BGRX rows."""
import glob
import random
import sys
from PIL import Image, ImageDraw, ImageFont

words = "the server answers each request with the state of its order and a note on what changed since then".split()
random.seed(7)
for w, h in ((1280, 800), (1920, 1080)):
    tall = h * 4
    text = Image.new("RGB", (w, tall), "#fbfbfa")
    draw = ImageDraw.Draw(text)
    body = ImageFont.truetype("/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf", 14)
    mono = ImageFont.truetype("/usr/share/fonts/truetype/dejavu/DejaVuSansMono.ttf", 13)
    y = 24
    while y < tall - 20:
        for x in range(24, w - 200, 420):
            font, color = (mono, "#0b5") if random.random() < 0.3 else (body, "#222")
            draw.text((x, y), " ".join(random.choices(words, k=8))[:50], font=font, fill=color)
        y += 21
    photos = Image.new("RGB", (w, tall))
    y = 0
    for path in sorted(glob.glob("/usr/share/backgrounds/mate/nature/*.jpg")):
        im = Image.open(path).convert("RGB")
        im = im.resize((w, im.height * w // im.width))
        photos.paste(im, (0, y))
        y += im.height
        if y >= tall:
            break
    assert y >= tall, "too few photos"
    for name, im in (("text", text), ("photo", photos)):
        r, g, b = im.split()
        Image.merge("RGBX", (b, g, r, Image.new("L", im.size, 255))).tobytes()
        with open(f"/pics/{name}-{w}.bgrx", "wb") as f:
            f.write(Image.merge("RGBX", (b, g, r, Image.new("L", im.size, 255))).tobytes())
        im.crop((0, 0, w, h)).save(f"/pics/{name}-{w}.png")
