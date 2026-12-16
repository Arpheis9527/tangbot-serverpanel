# -*- coding: utf-8 -*-
"""把收益表渲染成 PNG 截图，方便直接发到群里看。

用法：
  python3 render_table.py 收益记录-组1.xlsx -o /tmp/a.png [--max-rows 60]
"""
import argparse
import os
import sys

import openpyxl
from PIL import Image, ImageDraw, ImageFont

FONT_CANDIDATES = [
    "/usr/share/fonts/truetype/wqy/wqy-zenhei.ttc",
    "/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
    r"C:\Windows\Fonts\msyh.ttc",
    r"C:\Windows\Fonts\simhei.ttf",
]

BG = (255, 255, 255)
HEAD_BG = (32, 43, 58)
HEAD_FG = (255, 255, 255)
TITLE_BG = (16, 24, 36)
TITLE_FG = (255, 255, 255)
ROW_A = (250, 251, 252)
ROW_B = (240, 244, 248)
LINE = (214, 221, 228)
FG = (28, 36, 46)
TOTAL_BG = (233, 242, 233)
TOTAL_FG = (22, 84, 34)
ACCENT = (61, 199, 120)

SCALE = 2  # 2 倍分辨率，发出去更清楚


def pick_font(size):
    for path in FONT_CANDIDATES:
        if os.path.exists(path):
            try:
                return ImageFont.truetype(path, size)
            except Exception:
                continue
    return ImageFont.load_default()


def disp_len(s):
    n = 0
    for ch in str(s):
        n += 2 if ord(ch) > 127 else 1
    return n


def render_table(xlsx, out, max_rows=60, fonts=15, split=0):
    """把 xlsx 渲染成 PNG。split>0 时按每张多少行拆成多张，返回写出的文件列表。"""
    ws = openpyxl.load_workbook(xlsx, data_only=True).active
    rows = [list(r) for r in ws.iter_rows(values_only=True)]
    rows = [r for r in rows if any(c not in (None, "") for c in r)]
    if not rows:
        raise SystemExit("空表")

    filled = [c for c in rows[0] if c not in (None, "")]
    if len(filled) <= 1 and len(rows) > 1:
        title = str(filled[0]) if filled else ""
        body = rows[1:]
    else:
        title = os.path.splitext(os.path.basename(xlsx))[0]
        body = rows
    head = body[0]
    data = body[1:]
    total_row = None
    if data and str(data[-1][0] if data[-1] else "").startswith("合计"):
        total_row = data[-1]
        data = data[:-1]

    chunks = []
    if split and split > 0 and len(data) > split:
        for i in range(0, len(data), split):
            part = data[i:i + split]
            if i + split >= len(data) and total_row is not None:
                part = part + [total_row]
            chunks.append(part)
    else:
        chunks = [data + ([total_row] if total_row is not None else [])]

    def fmt(v):
        if isinstance(v, float):
            return f"{v:.2f}"
        if v is None:
            return ""
        return str(v)

    ncol = max(len(r) for r in body)
    head_cells = [fmt(c) for c in (head + [""] * (ncol - len(head)))]
    money_col = []
    for i in range(ncol):
        name = str(head[i]) if i < len(head) else ""
        money_col.append(not any(k in name for k in ("次数", "场次", "序号", "账户地址", "日期")))

    def cell(r, i):
        v = r[i] if i < len(r) else ""
        if isinstance(v, str) and v.startswith("0x") and len(v) == 42:
            return v[:8] + "…" + v[-4:]
        if isinstance(v, float):
            return f"{v:.2f}"
        if isinstance(v, int) and money_col[i]:
            return f"{v:.2f}"
        return fmt(v)

    def pad(r):
        return [cell(r, i) for i in range(ncol)]

    out_files = []
    for ci, chunk in enumerate(chunks):
        part = out if len(chunks) == 1 else out.replace(".png", f"-{ci + 1}.png")
        paint(title, head_cells, [pad(r) for r in chunk], fonts, part,
              subtitle_extra="" if len(chunks) == 1 else f"（{ci + 1}/{len(chunks)}）")
        out_files.append(part)
    return out_files


def paint(title, head_cells, data_cells, fonts, out, subtitle_extra=""):
    f_title = pick_font(fonts * SCALE + 6)
    f_body = pick_font(fonts * SCALE)
    f_head = pick_font(fonts * SCALE)
    ncol = len(head_cells)

    scratch = ImageDraw.Draw(Image.new("RGB", (8, 8)))
    cell_pad_x = 12 * SCALE
    cell_h = int(fonts * SCALE * 2.0)
    cells_all = [head_cells] + data_cells
    col_px = []
    for c in range(ncol):
        widest = 0
        for row in cells_all:
            widest = max(widest, scratch.textlength(row[c], font=f_body))
        col_px.append(int(widest) + cell_pad_x * 2)
    table_w = sum(col_px)
    margin = 18 * SCALE
    title_h = int(fonts * SCALE * 2.6)

    img_w = table_w + margin * 2
    img_h = margin * 2 + title_h + cell_h * (1 + len(data_cells))
    img = Image.new("RGB", (img_w, img_h), BG)
    d = ImageDraw.Draw(img)

    d.rectangle([0, 0, img_w, title_h + margin], fill=TITLE_BG)
    d.text((margin, (title_h + margin - f_title.size) // 2), title or "收益记录", font=f_title, fill=TITLE_FG)

    sub = ""
    for r in reversed(data_cells):
        for c in r:
            s = str(c or "")
            if len(s) == 10 and s[4] == "-" and s[7] == "-":
                sub = s
                break
        if sub:
            break
    sub += subtitle_extra
    if sub:
        sw = d.textlength(sub, font=f_body)
        d.text((img_w - margin - sw, (title_h + margin - f_body.size) // 2), sub, font=f_body, fill=(180, 200, 220))

    y = margin + title_h

    def draw_row(cells, bg, fg, font):
        nonlocal y
        d.rectangle([margin, y, margin + table_w, y + cell_h], fill=bg)
        x = margin
        for i, c in enumerate(cells):
            txt = str(c)
            tw = d.textlength(txt, font=font)
            if i >= 2 and txt.replace(".", "").replace("-", "").isdigit():
                d.text((x + col_px[i] - cell_pad_x - tw, y + (cell_h - font.size) // 2), txt, font=font, fill=fg)
            else:
                d.text((x + cell_pad_x // 2, y + (cell_h - font.size) // 2), txt, font=font, fill=fg)
            x += col_px[i]
        d.line([margin, y + cell_h, margin + table_w, y + cell_h], fill=LINE, width=max(1, SCALE // 2))
        y += cell_h

    draw_row(head_cells, HEAD_BG, HEAD_FG, f_head)
    for i, r in enumerate(data_cells):
        is_total = str(r[0]).startswith("合计")
        if is_total:
            draw_row(r, TOTAL_BG, TOTAL_FG, f_body)
        else:
            draw_row(r, ROW_A if i % 2 == 0 else ROW_B, FG, f_body)

    d.rectangle([margin, margin + title_h, margin + table_w, y], outline=LINE, width=max(1, SCALE // 2))
    # 文件小一点：量化到 256 色，DeBox 对图片大小/尺寸比较挑
    img = img.quantize(colors=256)
    img.save(out, optimize=True)
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("xlsx")
    ap.add_argument("-o", "--out", required=True)
    ap.add_argument("--max-rows", type=int, default=60)
    ap.add_argument("--fonts", type=int, default=15)
    ap.add_argument("--split", type=int, default=0, help="每张几张表行，0 表示不拆")
    args = ap.parse_args()
    files = render_table(args.xlsx, args.out, args.max_rows, args.fonts, args.split)
    for f in files:
        print(f)
    return 0


if __name__ == "__main__":
    sys.exit(main())
