"""生成 Windows 图标（多尺寸 .ico + 256px .png）。

风格：柔粉 · 纯白 · 金属银 · 银丝雕花边框 · 磨砂玻璃 华丽奇幻美学，
与桌面端、网页端、安卓端视觉完全统一：
- 瓷釉柔粉白渐变底 (#FDF6F9 -> #F7E4EE -> #EAEFF9) + 樱花粉/冷银柔光斑
- 纯白磨砂玻璃圆角内匣 + 金属银高光描边 + 四角银丝雕花弧与星菱
- 玫瑰粉下行箭头 (#D66598) + 冷月银紫上行箭头 (#7D8EC4) + 金属银粉晶菱星核

用法：python winres/make-icon.py
"""

from pathlib import Path
import math

from PIL import Image, ImageDraw, ImageFilter

S = 1024  # 2x 超采样绘制，缩放后边缘丝滑抗锯齿


def make_radial_glow(
    size: int,
    cx: float,
    cy: float,
    radius: float,
    rgb: tuple[int, int, int],
    max_alpha: int,
) -> Image.Image:
    """生成平滑径向光斑图层。"""
    small = 128
    img = Image.new("RGBA", (small, small), (0, 0, 0, 0))
    px = img.load()
    scx, scy, sr = cx * small, cy * small, radius * small
    for y in range(small):
        dy = y - scy
        for x in range(small):
            dx = x - scx
            dist = math.hypot(dx, dy) / sr
            if dist < 1.0:
                falloff = (1.0 - dist * dist) ** 2
                px[x, y] = (rgb[0], rgb[1], rgb[2], int(max_alpha * falloff))
    return img.resize((size, size), Image.BICUBIC)


def draw_rounded_arrow(
    draw: ImageDraw.ImageDraw,
    x: float,
    y_start: float,
    y_end: float,
    shaft_w: float,
    head_w: float,
    head_h: float,
    color: tuple[int, int, int, int],
) -> None:
    """绘制圆润厚实的垂直方向箭头（小尺寸 16x16 依旧清晰锐利）。"""
    direction = 1 if y_end > y_start else -1
    shaft_end = y_end - direction * head_h * 0.72
    r = shaft_w / 2

    y0, y1 = sorted([y_start, shaft_end])
    draw.rounded_rectangle([x - r, y0, x + r, y1], radius=r, fill=color)

    tip_y = y_end
    base_y = y_end - direction * head_h
    draw.polygon(
        [
            (x, tip_y),
            (x - head_w, base_y),
            (x + head_w, base_y),
        ],
        fill=color,
    )
    draw.ellipse([x - head_w, base_y - r * 0.45, x - head_w + r * 0.9, base_y + r * 0.45], fill=color)
    draw.ellipse([x + head_w - r * 0.9, base_y - r * 0.45, x + head_w, base_y + r * 0.45], fill=color)


def draw_diamond(draw: ImageDraw.ImageDraw, cx: float, cy: float, rx: float, ry: float, fill: tuple[int, int, int, int]) -> None:
    draw.polygon(
        [(cx, cy - ry), (cx + rx, cy), (cx, cy + ry), (cx - rx, cy)],
        fill=fill,
    )


def build_icon() -> Image.Image:
    # 1. 瓷釉柔粉白 -> 雾粉 -> 冷银微光渐变底
    base = Image.new("RGBA", (S, S), (253, 246, 249, 255))
    bd = ImageDraw.Draw(base)
    for y in range(S):
        t = y / (S - 1)
        r = int(254 + (236 - 254) * t)
        g = int(246 + (238 - 246) * t)
        b = int(250 + (248 - 250) * t)
        bd.line([(0, y), (S, y)], fill=(r, g, b, 255))

    # 2. 樱花粉 + 金属银冷雾 + 玫瑰柔光斑
    base = Image.alpha_composite(base, make_radial_glow(S, 0.20, 0.16, 0.76, (246, 186, 216), 195))
    base = Image.alpha_composite(base, make_radial_glow(S, 0.84, 0.20, 0.66, (200, 212, 234), 175))
    base = Image.alpha_composite(base, make_radial_glow(S, 0.76, 0.86, 0.62, (240, 168, 204), 145))
    base = Image.alpha_composite(base, make_radial_glow(S, 0.46, 0.44, 0.58, (255, 255, 255), 185))

    # 3. 居中纯白磨砂玻璃内匣 + 双层银丝框线与四角菱星
    inner_layer = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    idraw = ImageDraw.Draw(inner_layer)
    pad = int(S * 0.13)
    idraw.rounded_rectangle(
        [pad, pad, S - pad, S - pad],
        radius=int(S * 0.19),
        fill=(255, 255, 255, 208),
        outline=(184, 194, 214, 215),
        width=int(S * 0.011),
    )
    # 细银丝内框
    pad2 = int(S * 0.165)
    idraw.rounded_rectangle(
        [pad2, pad2, S - pad2, S - pad2],
        radius=int(S * 0.155),
        outline=(226, 152, 188, 130),
        width=int(S * 0.006),
    )
    # 四角星菱银丝点缀
    star_off = S * 0.215
    for cx, cy in [
        (star_off, star_off),
        (S - star_off, star_off),
        (star_off, S - star_off),
        (S - star_off, S - star_off),
    ]:
        draw_diamond(idraw, cx, cy, S * 0.018, S * 0.024, (186, 198, 218, 220))
        draw_diamond(idraw, cx, cy, S * 0.009, S * 0.012, (232, 146, 186, 235))
    base = Image.alpha_composite(base, inner_layer)

    # 4. 外圆角裁切
    margin = int(S * 0.03)
    radius = int(S * 0.24)
    mask = Image.new("L", (S, S), 0)
    ImageDraw.Draw(mask).rounded_rectangle([margin, margin, S - margin, S - margin], radius=radius, fill=255)

    icon = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    icon.paste(base, (0, 0), mask)

    # 5. 外圈金属银高光描边
    rim = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    rdraw = ImageDraw.Draw(rim)
    rdraw.rounded_rectangle(
        [margin + 4, margin + 4, S - margin - 4, S - margin - 4],
        radius=radius - 2,
        outline=(192, 202, 220, 210),
        width=int(S * 0.015),
    )
    rdraw.rounded_rectangle(
        [margin + 14, margin + 14, S - margin - 14, S - margin - 14],
        radius=radius - 10,
        outline=(255, 255, 255, 215),
        width=int(S * 0.007),
    )
    icon = Image.alpha_composite(icon, rim)

    # 6. 双向隧道箭头（左：玫瑰粉下行；右：冷月银紫上行）+ 柔粉菱星核
    glyph = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    gd = ImageDraw.Draw(glyph)

    rose_pink = (214, 101, 152, 255)    # #D66598
    silver_iris = (125, 142, 196, 255)  # #7D8EC4
    silver_ring = (196, 206, 224, 255)  # #C4CEE0
    crystal_pink = (232, 132, 178, 255) # #E884B2

    shaft_w = S * 0.088
    head_w = S * 0.132
    head_h = S * 0.155
    left_x = S * 0.345
    right_x = S * 0.655
    top_y = S * 0.255
    bot_y = S * 0.745

    draw_rounded_arrow(gd, left_x, top_y, bot_y, shaft_w, head_w, head_h, rose_pink)
    draw_rounded_arrow(gd, right_x, bot_y, top_y, shaft_w, head_w, head_h, silver_iris)

    # 中央金属银戒托 + 粉晶菱星核
    ring_r = S * 0.068
    gd.ellipse(
        [S * 0.5 - ring_r, S * 0.5 - ring_r, S * 0.5 + ring_r, S * 0.5 + ring_r],
        fill=(255, 255, 255, 245),
        outline=silver_ring,
        width=int(S * 0.014),
    )
    draw_diamond(gd, S * 0.5, S * 0.5, S * 0.042, S * 0.048, crystal_pink)
    draw_diamond(gd, S * 0.5, S * 0.5, S * 0.017, S * 0.020, (255, 255, 255, 245))

    # 柔粉微光底层增强通透感
    glow = glyph.filter(ImageFilter.GaussianBlur(radius=int(S * 0.024)))
    glow_soft = glow.copy()
    glow_soft.putalpha(glow.getchannel("A").point(lambda a: int(a * 0.34)))

    icon = Image.alpha_composite(icon, glow_soft)
    icon = Image.alpha_composite(icon, glyph)
    return icon


def main() -> None:
    icon = build_icon()
    icon_512 = icon.resize((512, 512), Image.LANCZOS)

    out = Path(__file__).with_name("icon.ico")
    icon_512.save(
        out,
        format="ICO",
        sizes=[(16, 16), (24, 24), (32, 32), (48, 48), (64, 64), (128, 128), (256, 256)],
    )
    print(f"wrote {out} ({out.stat().st_size} bytes)")

    png = Path(__file__).with_name("icon.png")
    icon.resize((256, 256), Image.LANCZOS).save(png, format="PNG")
    print(f"wrote {png} ({png.stat().st_size} bytes)")

    preview = Path(__file__).with_name("preview.png")
    icon_512.save(preview, format="PNG")
    print(f"wrote {preview} ({preview.stat().st_size} bytes)")


if __name__ == "__main__":
    main()
