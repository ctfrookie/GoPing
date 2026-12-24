"""Regenerate GoPing PNG and multi-resolution Windows ICO assets with Pillow."""

from pathlib import Path

from PIL import Image, ImageDraw

ROOT = Path(__file__).resolve().parent
SIZE = 1024
SCALE = SIZE / 512


def scaled(value):
    if isinstance(value, tuple):
        return tuple(round(item * SCALE) for item in value)
    return round(value * SCALE)


def mix(start, end, amount):
    return tuple(round(a + (b - a) * amount) for a, b in zip(start, end))


image = Image.new("RGBA", (SIZE, SIZE))
draw = ImageDraw.Draw(image)
top = (98, 106, 239)
middle = (85, 84, 216)
bottom = (117, 69, 187)
for y in range(SIZE):
    position = y / (SIZE - 1)
    if position < 0.55:
        color = mix(top, middle, position / 0.55)
    else:
        color = mix(middle, bottom, (position - 0.55) / 0.45)
    draw.line((0, y, SIZE, y), fill=(*color, 255))

mask = Image.new("L", (SIZE, SIZE))
mask_draw = ImageDraw.Draw(mask)
mask_draw.rounded_rectangle(scaled((16, 16, 496, 496)), radius=scaled(112), fill=255)
image.putalpha(mask)

# Subtle inner border and top light retain depth without reducing small-size clarity.
overlay = Image.new("RGBA", image.size)
od = ImageDraw.Draw(overlay)
od.rounded_rectangle(
    scaled((24, 24, 488, 488)),
    radius=scaled(104),
    outline=(255, 255, 255, 30),
    width=scaled(4),
)
od.ellipse(scaled((-80, -300, 590, 260)), fill=(255, 255, 255, 18))
overlay.putalpha(Image.composite(overlay.getchannel("A"), Image.new("L", image.size), mask))
image = Image.alpha_composite(image, overlay)

radar = Image.new("RGBA", image.size)
rd = ImageDraw.Draw(radar)
for radius, opacity in ((148, 240), (94, 250)):
    rd.ellipse(
        scaled((256 - radius, 268 - radius, 256 + radius, 268 + radius)),
        outline=(255, 255, 255, opacity),
        width=scaled(20),
    )
rd.ellipse(scaled((217, 229, 295, 307)), fill=(255, 255, 255, 255))
rd.ellipse(scaled((311, 107, 407, 203)), fill=(255, 255, 255, 255))
rd.ellipse(scaled((326, 122, 392, 188)), fill=(89, 216, 163, 255))
rd.ellipse(scaled((340, 136, 358, 154)), fill=(255, 255, 255, 86))
image = Image.alpha_composite(image, radar)

image = image.resize((512, 512), Image.Resampling.LANCZOS)
image.save(ROOT / "icon.png", optimize=True)
image.save(
    ROOT / "icon.ico",
    format="ICO",
    sizes=[(16, 16), (24, 24), (32, 32), (48, 48), (64, 64), (128, 128), (256, 256)],
)
print(f"Generated {ROOT / 'icon.png'} and {ROOT / 'icon.ico'}")
