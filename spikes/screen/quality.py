"""quality.py <seen.png> <truth.png>: how close the still text is to what the app drew (PSNR, dB)."""
import math, sys
from PIL import Image, ImageChops, ImageStat
a, b = (Image.open(p).convert("RGB") for p in sys.argv[1:3])
box = (0, 32, min(a.width, b.width), min(a.height, b.height))
st = ImageStat.Stat(ImageChops.difference(a.crop(box), b.crop(box)))
mse = sum(st.sum2) / sum(st.count)
print("exact" if mse == 0 else f"{10 * math.log10(255 * 255 / mse):.1f} dB", a.size)
