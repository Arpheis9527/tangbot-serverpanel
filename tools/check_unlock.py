#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""用口令文件里的口令直接调本机 /api/unlock，只回「成功/失败」，不打印口令。

用法：check_unlock.py <端口> <token文件> <口令文件>
这样做和程序启动时读口令文件的行为一致，只是把结果立刻告诉操作窗口。
"""
import json
import sys
import urllib.error
import urllib.request


def main():
    if len(sys.argv) != 4:
        print("用法: check_unlock.py <port> <token-file> <password-file>")
        return 2
    port, token_path, pw_path = sys.argv[1], sys.argv[2], sys.argv[3]
    try:
        token = open(token_path, encoding="utf-8").read().strip()
        pw = open(pw_path, encoding="utf-8").read().strip("\r\n")
    except OSError as e:
        print("读取失败:", e)
        return 2
    body = json.dumps({"password": pw}).encode()
    req = urllib.request.Request(
        f"http://127.0.0.1:{port}/api/unlock", data=body, method="POST",
        headers={"X-Token": token, "Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=30) as r:
            print("解锁成功（GET /api/state 可确认）")
            return 0
    except urllib.error.HTTPError as e:
        try:
            detail = json.loads(e.read().decode()).get("error", "")
        except Exception:
            detail = ""
        print("解锁失败:", detail or f"HTTP {e.code}")
        return 1
    except Exception as e:  # noqa: BLE001
        print("请求失败:", e)
        return 2


if __name__ == "__main__":
    sys.exit(main())
