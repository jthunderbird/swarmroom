#!/usr/bin/env python3
"""Writes the web app's icons from assets/swarmroom-icon.png (the one swarmroom logo).

Run from the repository root after the icon changes: python3 scripts/genicons.py (needs Pillow).
- web/public/swarmroom.png: favicon and top bar, 256 px
- web/public/icon-192.png, icon-512.png: installed app (PWA), the picture filling its square
- web/public/icon-maskable-512.png: Android's shaped icons, on the dark background, inside the
  safe circle (80 %)
- web/public/apple-touch-icon.png: iPhone home screen, 180 px on the dark background
The crop matches internal/winres.Fit: the square around what is clearly drawn (alpha above a
quarter), with the cut glow faded over its outer 3 %.
"""
from PIL import Image

BG = (13, 16, 21, 255)  # --bg of the dark theme (#0d1015)


def fit(im):
    a = im.getchannel('A').point(lambda v: 255 if v > 64 else 0)
    x0, y0, x1, y1 = a.getbbox()
    side = max(x1 - x0, y1 - y0)
    ox, oy = x0 - (side - (x1 - x0)) // 2, y0 - (side - (y1 - y0)) // 2
    out = Image.new('RGBA', (side, side))
    out.paste(im.crop((ox, oy, ox + side, oy + side)), (0, 0))
    fade = max(1, side * 3 // 100)
    px = out.load()
    for y in range(side):
        for x in range(side):
            d = min(x, y, side - 1 - x, side - 1 - y)
            if d < fade:
                r, g, b, al = px[x, y]
                px[x, y] = (r, g, b, al * (d + 1) // (fade + 1))
    return out


def on_bg(pic, size, inner):
    out = Image.new('RGBA', (size, size), BG)
    p = pic.resize((inner, inner), Image.LANCZOS)
    out.alpha_composite(p, ((size - inner) // 2, (size - inner) // 2))
    return out


src = fit(Image.open('assets/swarmroom-icon.png').convert('RGBA'))
src.resize((256, 256), Image.LANCZOS).save('web/public/swarmroom.png', optimize=True)
for n in (192, 512):
    src.resize((n, n), Image.LANCZOS).save(f'web/public/icon-{n}.png', optimize=True)
on_bg(src, 512, int(512 * 0.78)).save('web/public/icon-maskable-512.png', optimize=True)
on_bg(src, 180, int(180 * 0.86)).convert('RGB').save('web/public/apple-touch-icon.png', optimize=True)
