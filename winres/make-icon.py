"""生成 Windows 图标（多尺寸 .ico）。

用法：python winres/make-icon.py
输出：winres/icon.ico

只依赖 Pillow。图标要能缩到 16x16 还认得出，所以只用「深色圆角底 + 白色双向箭头」
两个元素，不做细节。
"""

from pathlib import Path

from PIL import Image, ImageDraw

S = 512  # 先按 512 画，再交给 ICO 编码器缩放出各档尺寸


def diagonal_gradient(size: int, top: tuple[int, int, int], bottom: tuple[int, int, int]) -> Image.Image:
    """左上到右下的线性渐变，用逐对角线画线实现（不依赖 numpy）。"""
    img = Image.new("RGB", (size, size))
    d = ImageDraw.Draw(img)
    for i in range(size * 2):
        t = i / (size * 2 - 1)
        color = tuple(int(top[c] + (bottom[c] - top[c]) * t) for c in range(3))
        # 从 (0, i) 到 (i, 0) 这条对角线上的颜色相同
        d.line([(0, i), (i, 0)], fill=color)
    return img


def build_icon() -> Image.Image:
    base = diagonal_gradient(S, (58, 140, 255), (12, 60, 160))

    # 圆角遮罩
    mask = Image.new("L", (S, S), 0)
    ImageDraw.Draw(mask).rounded_rectangle([0, 0, S - 1, S - 1], radius=int(S * 0.22), fill=255)

    icon = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    icon.paste(base, (0, 0), mask)

    d = ImageDraw.Draw(icon)
    white = (255, 255, 255, 255)
    w = int(S * 0.085)          # 竖线宽度
    head = int(S * 0.115)       # 箭头头部半宽
    left_x = int(S * 0.355)
    right_x = int(S * 0.645)
    top = int(S * 0.255)
    bottom = int(S * 0.745)

    # 左：向上箭头
    d.line([(left_x, bottom), (left_x, top + head)], fill=white, width=w)
    d.polygon(
        [(left_x - head, top + head), (left_x + head, top + head), (left_x, top - head * 0.15)],
        fill=white,
    )

    # 右：向下箭头
    d.line([(right_x, top), (right_x, bottom - head)], fill=white, width=w)
    d.polygon(
        [(right_x - head, bottom - head), (right_x + head, bottom - head), (right_x, bottom + head * 0.15)],
        fill=white,
    )

    # 中间一条细连接线，暗示「隧道」
    d.line([(left_x + w * 0.9, S // 2), (right_x - w * 0.9, S // 2)], fill=(255, 255, 255, 110), width=int(S * 0.028))
    return icon


def main() -> None:
    icon = build_icon()

    out = Path(__file__).with_name("icon.ico")
    icon.save(
        out,
        format="ICO",
        sizes=[(16, 16), (24, 24), (32, 32), (48, 48), (64, 64), (128, 128), (256, 256)],
    )
    print(f"wrote {out} ({out.stat().st_size} bytes)")

    # go-winres 的 JSON 模式对 .ico 的支持不稳（会报 image: unknown format），
    # 交给它一张 256x256 的 PNG 自己缩放更省事；单张图不能超过 256。
    png = Path(__file__).with_name("icon.png")
    icon.resize((256, 256), Image.LANCZOS).save(png, format="PNG")
    print(f"wrote {png} ({png.stat().st_size} bytes)")


if __name__ == "__main__":
    main()
