#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""把收益表以截图/文件的形式推送到 DeBox 群。

用法：
  看图（默认）：DEBOX_API_KEY=xxx python3 push_debox.py --chat-id cc0onr82
  发 xlsx：    DEBOX_API_KEY=xxx python3 push_debox.py --chat-id cc0onr82 --file
  干跑：       python3 push_debox.py --chat-id cc0onr82 --dry-run

做了什么：
  1. 每组一张表，渲染成 PNG 截图（--file 时改成直接发 xlsx）
  2. 复制到 <web-dir>/tables/<随机目录>/，拼出公网 https 链接
  3. 调 DeBox OpenAPI sendMessage：先发一条文字汇总，再逐张发图

前提：
  - DeBox Bot 已加入目标群；App Key 放在环境变量 DEBOX_API_KEY
  - <web-dir> 通过 <base-url> 以 https 对外可访问（DeBox 只接受公网 URL）
  - 发图片要求 Bot 达到 Lv.2，或 Bot 是该群管理员；等级可用 --check 看
"""
import argparse
import glob
import json
import os
import random
import shutil
import subprocess
import tempfile
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

import openpyxl

BASE = "https://open.debox.pro"
SEND_URL = BASE + "/openapi/bot/sendMessage"
ME_URL = BASE + "/openapi/bot/getMe"
HERE = os.path.dirname(os.path.abspath(__file__))
RENDER = os.path.join(HERE, "render_table.py")
ENV_FILE = os.environ.get("TANGBOT_DEBOX_ENV", os.path.join(HERE, "debox.env"))


def load_env_file(path):
    """从 debox.env 读 DEBOX_APP_KEY / DEBOX_GROUP_ID，省得每次手输。"""
    try:
        with open(path, encoding="utf-8") as f:
            for line in f:
                line = line.strip()
                if not line or line.startswith("#") or "=" not in line:
                    continue
                k, v = line.split("=", 1)
                # 有些 env 文件是 Windows 换行，尾部会带 \r，必须去掉
                os.environ.setdefault(k.strip(), v.strip().rstrip("\r\n"))
    except FileNotFoundError:
        pass


def call(url, api_key, body=None, retries=4):
    # 没有 body 也必须是 POST（发成 GET 会 404）
    data = json.dumps(body).encode("utf-8") if body is not None else b"{}"
    for attempt in range(retries):
        req = urllib.request.Request(url, data=data, headers={
            "Content-Type": "application/json",
            "X-API-KEY": api_key,
        })
        try:
            with urllib.request.urlopen(req, timeout=40) as r:
                out = json.loads(r.read().decode("utf-8"))
                retry_after = r.headers.get("Retry-After")
        except urllib.error.HTTPError as e:
            retry_after = e.headers.get("Retry-After") if e.headers else None
            if e.code == 429 and attempt + 1 < retries:
                wait = int(retry_after) if retry_after and str(retry_after).isdigit() else 30
                print(f"  被限流（429），等 {wait}s 再试（第 {attempt + 1}/{retries} 次）")
                time.sleep(wait)
                continue
            print(f"  请求异常：{e}")
            time.sleep(8)
            continue
        except Exception as e:  # noqa: BLE001
            print(f"  请求异常：{e}")
            time.sleep(5)
            continue
        if out.get("ok"):
            return out
        msg = str(out.get("message", ""))
        if ("busy" in msg.lower() or "try again" in msg.lower()
                or "too many" in msg.lower()) and attempt + 1 < retries:
            wait = int(retry_after) if retry_after and str(retry_after).isdigit() else 15
            print(f"  限流，等 {wait}s 再试：{msg}")
            time.sleep(wait)
            continue
        return out
    return {"ok": False, "message": "多次重试仍失败"}


def summary_of(path):
    ws = openpyxl.load_workbook(path, data_only=True).active
    rows = [r for r in ws.iter_rows(values_only=True) if any(c not in (None, "") for c in r)]
    if not rows:
        return None
    title = rows[0][0] if len([c for c in rows[0] if c not in (None, "")]) <= 1 else "总表"
    total = rows[-1]
    return {"group": str(title or "总表"), "date": total[1] if len(total) > 1 else "",
            "champ": total[2] if len(total) > 2 else "", "income": total[3] if len(total) > 3 else ""}


SENT_FILE = os.path.join(os.path.dirname(os.path.abspath(__file__)), ".sent-images.json")


def load_sent():
    """今天已经发成功的图片名，重试时跳过，避免重复发。"""
    try:
        with open(SENT_FILE, encoding="utf-8") as f:
            d = json.load(f)
        if d.get("date") == time.strftime("%Y-%m-%d"):
            return set(d.get("sent") or [])
    except Exception:
        pass
    return set()


def mark_sent(name):
    today = time.strftime("%Y-%m-%d")
    try:
        cur = load_sent()
        cur.add(name)
        try:
            os.chmod(SENT_FILE, 0o666)
        except OSError:
            pass
        with open(SENT_FILE, "w", encoding="utf-8") as f:
            json.dump({"date": today, "sent": sorted(cur)}, f, ensure_ascii=False)
        try:
            os.chmod(SENT_FILE, 0o666)
        except OSError:
            pass
    except Exception as e:  # noqa: BLE001
        print("记录已发图片失败:", e)


def main():
    load_env_file(ENV_FILE)
    ap = argparse.ArgumentParser()
    ap.add_argument("--data-dir", default="/opt/tangbot")
    ap.add_argument("--web-dir", default="/opt/tangbot-download")
    ap.add_argument("--base-url", default="https://example.com/tangbot")
    ap.add_argument("--chat-id", default=os.environ.get("DEBOX_GROUP_ID", ""), help="目标群 gid，例如 cc0onr82")
    ap.add_argument("--api-key", default=os.environ.get("DEBOX_API_KEY") or os.environ.get("DEBOX_APP_KEY", ""))
    ap.add_argument("--file", action="store_true", help="发 xlsx 原文件而不是截图")
    ap.add_argument("--images-only", action="store_true", help="只发截图，不发文字汇总")
    ap.add_argument("--only-total", action="store_true", help="只发收益总表一张图")
    ap.add_argument("--gap", type=float, default=9.0, help="两条消息之间隔几秒（免费额度 5~10 条/分钟）")
    ap.add_argument("--upload", help="本机跑的时候用：把图 scp 到服务器，例如 root@your-server")
    ap.add_argument("--upload-key", default=os.path.expanduser("~/.ssh/id_ed25519"))
    ap.add_argument("--upload-dir", default="/opt/tangbot-download/tables")
    ap.add_argument("--check", action="store_true", help="只看 Bot 信息（等级/地址）")
    ap.add_argument("--dry-run", action="store_true")
    args = ap.parse_args()

    if not args.dry_run and not args.api_key:
        print("缺少 DEBOX_APP_KEY（放在 /opt/tangbot/debox.env 或环境变量里）", file=sys.stderr)
        return 2
    if not args.chat_id:
        print("缺少目标群 gid（--chat-id 或 debox.env 里的 DEBOX_GROUP_ID）", file=sys.stderr)
        return 2

    if args.check:
        me = call(ME_URL, args.api_key)
        r = me.get("result") or {}
        print(f"Bot: {r.get('name')}  等级: {r.get('level')}  地址: {r.get('address')}")
        if isinstance(r.get("level"), int) and r["level"] < 2:
            print("提示：等级 < 2 时发图片会被拦；请把 Bot 设为群管理员，或给 Bot 升级")
        return 0 if me.get("ok") else 1

    groups = sorted(glob.glob(os.path.join(args.data_dir, "收益记录-*.xlsx")))
    total_book = os.path.join(args.data_dir, "收益总表.xlsx")
    files = groups + ([total_book] if os.path.exists(total_book) else [])
    if args.only_total:
        files = [total_book] if os.path.exists(total_book) else []
    if not files:
        print("没找到收益表", file=sys.stderr)
        return 1

    token = time.strftime("%Y%m%d") + "-" + "".join(random.choice("abcdef0123456789") for _ in range(6))
    if args.upload:
        # 本机跑：图和文件先落到本地临时目录，再 scp 到服务器的公网目录
        outdir = os.path.join(tempfile.gettempdir(), "tangbot-tables", token)
    else:
        outdir = os.path.join(args.web_dir, "tables", token)
    os.makedirs(outdir, exist_ok=True)
    if not args.upload:
        os.chmod(outdir, 0o755)
        os.chmod(os.path.join(args.web_dir, "tables"), 0o755)

    lines = []
    for f in groups:
        info = summary_of(f)
        if info:
            lines.append(f"{info['group']}：中盟主 {info['champ']} 次，当日收入 {info['income']} fLGNS")
    tb = summary_of(total_book) if os.path.exists(total_book) else None
    header = "【TangBot 收益】" + time.strftime("%Y-%m-%d %H:%M")
    if tb and str(tb.get("income")):
        lines.append(f"合计：{tb['income']} fLGNS")
    text = header + "\n" + ("\n".join(lines) if lines else "明细见下方截图")

    items = []
    for f in files:
        name = os.path.basename(f)
        if args.file:
            dst = os.path.join(outdir, name)
            shutil.copy2(f, dst)
            os.chmod(dst, 0o644)
            items.append((name, "file", dst))
        else:
            png = os.path.join(outdir, os.path.splitext(name)[0] + ".png")
            # DeBox 对图片体积比较敏感（实测 200KB 以上发不出去）：
            # 先按小字号整张渲染，超过 120KB 再拆成两张
            subprocess.run([sys.executable, RENDER, f, "-o", png, "--fonts", "11"],
                           check=True, stdout=subprocess.DEVNULL)
            if os.path.getsize(png) > 120_000:
                os.remove(png)
                subprocess.run([sys.executable, RENDER, f, "-o", png, "--fonts", "11", "--split", "12"],
                               check=True, stdout=subprocess.DEVNULL)
                made = sorted(glob.glob(os.path.splitext(png)[0] + "-*.png"))
            else:
                made = [png]
            for p in made:
                items.append((name, "image", p))

    print(text)
    for name, kind, path in items:
        url = args.base_url.rstrip("/") + "/tables/" + token + "/" + urllib.parse.quote(os.path.basename(path))
        print(f"  [{kind}] {name} -> {url}")
    if args.dry_run:
        return 0

    # 图是先在本地生成的；如果站点在别的机器上，发送前先推过去
    publish = os.environ.get("PUBLISH_CMD", "").strip()
    if publish and not args.upload:
        print("发布图片到公网站点…")
        subprocess.run(["/bin/sh", "-c", publish], check=False)

    if args.upload:
        remote_dir = args.upload_dir.rstrip("/") + "/" + token
        try:
            subprocess.run(["ssh", "-i", args.upload_key, "-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes",
                            args.upload, f"mkdir -p {remote_dir} && chmod 755 {remote_dir}"], check=True)
            subprocess.run(["scp", "-i", args.upload_key, "-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes",
                            "-q"] + [p for _, _, p in items] + [f"{args.upload}:{remote_dir}/"], check=True)
            subprocess.run(["ssh", "-i", args.upload_key, "-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes",
                            args.upload, f"chmod -R 644 {remote_dir}/*"], check=True)
            print("已上传到服务器")
        except Exception as e:  # noqa: BLE001
            print(f"上传失败：{e}", file=sys.stderr)
            return 1

    if not args.images_only:
        r = call(SEND_URL, args.api_key, {"chat_id": args.chat_id, "chat_type": "group", "content": text})
        print("文字汇总:", r.get("ok"), r.get("message", ""))
        time.sleep(args.gap)
    sent = load_sent()
    for name, kind, path in items:
        if name in sent:
            print(f"{kind} {name}: 今天已经发过，跳过")
            continue
        url = args.base_url.rstrip("/") + "/tables/" + token + "/" + urllib.parse.quote(os.path.basename(path))
        ok = False
        for attempt in range(3):
            r = call(SEND_URL, args.api_key, {
                "chat_id": args.chat_id, "chat_type": "group",
                "content": url, "parse_mode": kind,
            })
            ok = bool(r.get("ok"))
            msg = str(r.get("message", ""))
            if ok:
                print(f"{kind} {name}: 成功")
                mark_sent(name)
                break
            print(f"{kind} {name}: 第 {attempt + 1} 次失败（{msg}）")
            if "level" in msg.lower():
                print("  ↑ 图片发送受等级限制：把 Bot 升级到 Lv.2，或在群里设为管理员")
                break
            time.sleep(8)
        if not ok:
            print(f"  最终没发出去：{url}")
        time.sleep(args.gap)
    return 0


if __name__ == "__main__":
    sys.exit(main())
