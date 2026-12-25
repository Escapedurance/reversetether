"""生成 Windows 图标（多尺寸 .ico + 256px .png）。

风格：夜色里的光学（Night Optics Liquid Glass），与桌面端/安卓端视觉完全统一：
- 深墨夜色底 (#0B1322 -> #060A13) + 左上冷蓝与右下淡香槟柔光斑
- 顶边白色光学内高光描边 + 居中玻璃微面板
- 清透翡翠绿下行箭头 (#2DD4A8) + 清透冰蓝上行箭头 (#5CC8FF) + 香槟金核心节点 (#E4B863)

用法：python winres/make-icon.py
"""

from pathlib import Path
import math

from PIL import Image, ImageDraw, ImageFilter

S = 1024  # 2x 超采样绘制，缩放后边缘丝滑抗锯齿


def make_radial_glow(size: int, cx: float, cy: float, radius: float, rgb: tuple[int, int, int], max_alpha: int) -> Image.Image:
    """生成平滑径向光斑图层。"""
    # 在 128x128 上算完再双三次放大，速度极快且过渡绝对平滑。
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

    # 箭杆（带圆角端点）
    y0, y1 = sorted([y_start, shaft_end])
    draw.rounded_rectangle([x - r, y0, x + r, y1], radius=r, fill=color)

    # 箭头三角形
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
    # 箭头底边圆角平滑
    draw.ellipse([x - head_w, base_y - r * 0.45, x - head_w + r * 0.9, base_y + r * 0.45], fill=color)
    draw.ellipse([x + head_w - r * 0.9, base_y - r * 0.45, x + head_w, base_y + r * 0.45], fill=color)


def build_icon() -> Image.Image:
    # 1. 深墨夜色渐变底 (#0E192D -> #060A13)
    base = Image.new("RGBA", (S, S), (11, 19, 34, 255))
    bd = ImageDraw.Draw(base)
    for y in range(S):
        t = y / (S - 1)
        r = int(15 + (6 - 15) * t)
        g = int(26 + (10 - 26) * t)
        b = int(46 + (19 - 46) * t)
        bd.line([(0, y), (S, y)], fill=(r, g, b, 255))

    # 2. 光学环境光斑（左上月光钢 + 右上冰蓝 + 右下微香槟）
    base = Image.alpha_composite(base, make_radial_glow(S, 0.22, 0.18, 0.75, (51, 81, 122), 180))
    base = Image.alpha_composite(base, make_radial_glow(S, 0.80, 0.22, 0.60, (92, 200, 255), 85))
    base = Image.alpha_composite(base, make_radial_glow(S, 0.74, 0.84, 0.58, (228, 184, 99), 64))

    # 3. 居中半透明玻璃内框（8% 白色填充）
    inner_layer = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    idraw = ImageDraw.Draw(inner_layer)
    pad = int(S * 0.13)
    idraw.rounded_rectangle(
        [pad, pad, S - pad, S - pad],
        radius=int(S * 0.18),
        fill=(255, 255, 255, 20),
        outline=(255, 255, 255, 42),
        width=int(S * 0.008),
    )
    base = Image.alpha_composite(base, inner_layer)

    # 4. 外圆角裁切
    margin = int(S * 0.03)
    radius = int(S * 0.235)
    mask = Image.new("L", (S, S), 0)
    ImageDraw.Draw(mask).rounded_rectangle([margin, margin, S - margin, S - margin], radius=radius, fill=255)

    icon = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    icon.paste(base, (0, 0), mask)

    # 5. 外圈玻璃顶边高光描边
    rim = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    rdraw = ImageDraw.Draw(rim)
    rdraw.rounded_rectangle(
        [margin + 4, margin + 4, S - margin - 4, S - margin - 4],
        radius=radius - 2,
        outline=(255, 255, 255, 62),
        width=int(S * 0.012),
    )
    icon = Image.alpha_composite(icon, rim)

    # 6. 双向隧道箭头（左：清透翡翠绿下行；右：清透冰蓝上行）+ 柔光晕
    glyph = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    gd = ImageDraw.Draw(glyph)

    emerald = (45, 212, 168, 255)   # #2DD4A8
    ice_blue = (92, 200, 255, 255)  # #5CC8FF
    champagne = (228, 184, 99, 255) # #E4B863

    shaft_w = S * 0.088
    head_w = S * 0.132
    head_h = S * 0.155
    left_x = S * 0.345
    right_x = S * 0.655
    top_y = S * 0.255
    bot_y = S * 0.745

    # 左：下行箭头（翡翠绿）
    draw_rounded_arrow(gd, left_x, top_y, bot_y, shaft_w, head_w, head_h, emerald)
    # 右：上行箭头（清透冰蓝）
    draw_rounded_arrow(gd, right_x, bot_y, top_y, shaft_w, head_w, head_h, ice_blue)

    # 中央香槟金连接核（象征 USB 隧道桥接）
    node_r = S * 0.052
    gd.ellipse(
        [S * 0.5 - node_r, S * 0.5 - node_r, S * 0.5 + node_r, S * 0.5 + node_r],
        fill=champagne,
    )

    # 轻微柔光底层增强光学通透感
    glow = glyph.filter(ImageFilter.GaussianBlur(radius=int(S * 0.028)))
    glow_soft = glow.copy()
    glow_soft.putalpha(glow.getchannel("A").point(lambda a: int(a * 0.45)))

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
