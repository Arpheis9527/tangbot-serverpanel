#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""每日收尾：跑完了才发群，出问题只发 TG。

判断顺序：
  1. 全组结果.json 里 ok=false        → 真的没打满/没归集 → 只发 TG
  2. ok=true 但有组的表不是今天的     → 表格写入失败（不是没打满）→ 自动触发重写，
                                        发一条说明性 TG，下次 cron 再补发
  3. ok=true 且表都是今天的           → 发群截图，写 done_date

由 cron 每 5 分钟跑一次，靠状态文件去重：
  .report-state.json  done_date   今天已发
                      stale_date  今天已就“写表失败”告警过
                      heal_attempts 今天已自动重写几次
"""
import json
import os
import subprocess
import sys
import time
import urllib.parse
import urllib.request

try:
    import fcntl
except ImportError:  # Windows 上跑不了这个脚本，留个空实现
    fcntl = None

HERE = os.path.dirname(os.path.abspath(__file__))
DATA = "/opt/tangbot/data"
GROUP = "组1"
DAILY = os.path.join(DATA, GROUP, "daily.json")
TOKEN = os.path.join(DATA, GROUP, ".token")
RUN_RESULT = os.path.join(HERE, "全组结果.json")
STATE = os.path.join(HERE, ".report-state.json")
LOCK = os.path.join(HERE, ".report.lock")
DEBOX_ENV = os.path.join(HERE, "debox.env")
TG_ENV = os.path.join(HERE, "tg.env")
API = "http://127.0.0.1:8910"
MAX_HEAL = 2


def acquire_lock():
    """程序内钩子和 cron 会同时触发：谁先拿到锁谁发，另一个直接退出。

    钩子以 tangbot 身份跑、cron 以 root 跑，锁文件可能被对方建成只读，
    所以写打开失败时退一步用只读打开（flock 对只读句柄同样有效）。
    """
    if fcntl is None:
        return True
    fd = None
    for flags in (os.O_CREAT | os.O_RDWR, os.O_RDONLY):
        try:
            fd = os.open(LOCK, flags, 0o666)
            break
        except OSError:
            continue
    if fd is None:
        print("打不开锁文件，按无锁继续")
        return True
    try:
        os.chmod(LOCK, 0o666)
    except OSError:
        pass
    try:
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except OSError:
        os.close(fd)
        print("另一个推送进程正在跑，这次跳过")
        return False
    return fd


def load_env(path):
    out = {}
    try:
        with open(path, encoding="utf-8") as f:
            for line in f:
                line = line.strip().rstrip("\r")
                if not line or line.startswith("#") or "=" not in line:
                    continue
                k, v = line.split("=", 1)
                out[k.strip()] = v.strip()
    except FileNotFoundError:
        pass
    return out


def load_state():
    try:
        with open(STATE, encoding="utf-8") as f:
            return json.load(f)
    except Exception:
        return {}


def save_state(st):
    """钩子以 tangbot 跑、cron 以 root 跑，状态文件必须两边都能写。"""
    try:
        try:
            os.chmod(STATE, 0o666)
        except OSError:
            pass
        with open(STATE, "w", encoding="utf-8") as f:
            json.dump(st, f, ensure_ascii=False, indent=1)
        try:
            os.chmod(STATE, 0o666)
        except OSError:
            pass
    except Exception as e:  # noqa: BLE001
        print("写状态失败:", e)


def send_tg(text):
    env = load_env(TG_ENV)
    token = env.get("TG_BOT_TOKEN") or os.environ.get("TG_BOT_TOKEN", "")
    chat = env.get("TG_CHAT_ID") or os.environ.get("TG_CHAT_ID", "")
    if not token or not chat:
        print("缺 TG 凭证，跳过 TG 通知")
        return False
    data = urllib.parse.urlencode({
        "chat_id": chat,
        "text": text[:3900],
        "disable_web_page_preview": "true",
    }).encode()
    url = f"https://api.telegram.org/bot{token}/sendMessage"
    for _ in range(3):
        try:
            with urllib.request.urlopen(urllib.request.Request(url, data=data), timeout=25) as r:
                j = json.loads(r.read().decode("utf-8"))
                if j.get("ok"):
                    print("TG 已发送")
                    return True
                print("TG 返回失败:", j.get("description"))
                time.sleep(3)
        except Exception as e:  # noqa: BLE001
            print("TG 发送异常:", e)
            time.sleep(3)
    return False


def table_has_today(path, today):
    """表的 A 列（日期）里有没有今天这一行。"""
    try:
        import openpyxl
        wb = openpyxl.load_workbook(path, read_only=True)
        try:
            for row in wb.active.iter_rows(values_only=True):
                if row and row[0] and str(row[0]).strip().startswith(today):
                    return True
        finally:
            wb.close()
    except FileNotFoundError:
        return False
    except Exception as e:  # noqa: BLE001
        print("读表失败 %s: %s" % (path, e))
        return False
    return False


def stale_groups(groups, today):
    bad = []
    for g in groups:
        name = g.get("name") or ""
        if not name:
            continue
        path = os.path.join(HERE, "收益记录-%s.xlsx" % name)
        if not table_has_today(path, today):
            bad.append(name)
    return bad


def heal_tables():
    """让程序再走一次收尾（所有号都打满时只会归集+写表），把表补出来。"""
    try:
        with open(DAILY, encoding="utf-8") as f:
            rec = json.load(f)
        rec["status"] = "failed"
        rec["retries"] = 0
        rec["error"] = "表格写入失败，自动重写"
        with open(DAILY, "w", encoding="utf-8") as f:
            json.dump(rec, f, ensure_ascii=False, indent=1)
    except Exception as e:  # noqa: BLE001
        print("重置每日记录失败:", e)
        return False
    try:
        with open(TOKEN, encoding="utf-8") as f:
            token = f.read().strip()
        req = urllib.request.Request(API + "/api/daily/run", data=b"{}", method="POST",
                                     headers={"X-Token": token, "Content-Type": "application/json"})
        with urllib.request.urlopen(req, timeout=30) as r:
            print("已触发重写:", r.read().decode("utf-8", "ignore")[:120])
        return True
    except Exception as e:  # noqa: BLE001
        print("触发重写失败:", e)
        return False


def handle_stale(bad, today, st, force):
    """表没写出来 ≠ 没打满：单独归一类，自动重写，并且只发一条说明。"""
    print("表格写入失败（不是没打满）：%s 的表里没有今天 %s 的行" % ("、".join(bad), today))
    attempts = st.get("heal_attempts", 0) if st.get("stale_date") == today else 0
    if attempts < MAX_HEAL:
        if heal_tables():
            attempts += 1
            st["stale_date"] = today
            st["heal_attempts"] = attempts
            save_state(st)
            if attempts == 1 and not force:
                send_tg(
                    "TangBot 表格写入失败（不是没打满）\n"
                    "组：%s\n"
                    "已自动触发重写（第 %d/%d 次），写好后会自动补发截图。\n"
                    "如果一直没补发，请查 /opt/tangbot/report.log"
                    % ("、".join(bad), attempts, MAX_HEAL))
            return 0
    if st.get("stale_date") != today or force:
        send_tg(
            "TangBot 表格写入失败，自动重写没成功\n"
            "组：%s\n当天已尝试 %d 次。表里没有今天的数据，为了不发错数，没有往群里发。\n"
            "请查 /opt/tangbot/report.log 和 /opt/tangbot/data/<组>/.allgroups.log"
            % ("、".join(bad), attempts))
        st["stale_date"] = today
        save_state(st)
    else:
        print("已经报过写表失败，等下次检查")
    return 0


def main():
    print('--- 运行标记 %s pid=%d ---' % (time.strftime('%F %T'), os.getpid()))  # 运行标记
    force = "--force" in sys.argv
    today = time.strftime("%Y-%m-%d")
    lock = acquire_lock()
    if lock is False:
        return 0

    try:
        with open(RUN_RESULT, encoding="utf-8") as f:
            res = json.load(f)
    except FileNotFoundError:
        res = None
    except Exception as e:  # noqa: BLE001
        print("读自检结果失败:", e)
        res = None

    if res and str(res.get("date")) == today:
        groups = res.get("groups") or []
        ok = bool(res.get("ok"))
        detail = "；".join(
            f"{g.get('name')} 差 {g.get('missing', 0)} 场/归集{'完成' if g.get('harvested') else '未完成'}"
            for g in groups
        )
        print(f"自检结果：ok={ok} {detail}")
        st = load_state()

        if ok:
            # 自检说通过，还要看表里到底有没有今天的数据：没有就是写表失败
            bad = stale_groups(groups, today)
            if bad:
                return handle_stale(bad, today, st, force)
            if st.get("done_date") == today and not force:
                print("今天已经推送过，跳过")
                return 0
            print("自检通过 + 表格齐全（全部打满 + 归集完成），发截图到群…")
            r = subprocess.run([sys.executable, os.path.join(HERE, "push_debox.py"),
                                "--data-dir", "/opt/tangbot", "--gap", "11",
                                "--images-only"],
                               cwd=HERE)
            if r.returncode == 0:
                st["done_date"] = today
                save_state(st)
                print("推送完成")
            else:
                print("推送失败，下次再试")
                send_tg("TangBot：自检通过但表格推送失败（表格正常，是发送环节出错），"
                        "5 分钟后自动重试；请查 /opt/tangbot/report.log")
            return 0

        # 真的没打满 / 归集没完成 → 不发群，只报 TG
        if st.get("failed_date") == today and not force:
            print("今天已经报过问题，跳过")
            return 0
        text = (
            f"TangBot 自检未通过（{today}）\n{detail}\n"
            f"完成时间：{res.get('finishedAt', '')}\n没有往群里发表格。"
        )
        if send_tg(text):
            st["failed_date"] = today
            save_state(st)
        return 0

    # 没有今天的自检结果时，退回看每日任务状态（兼容老逻辑）
    try:
        with open(DAILY, encoding="utf-8") as f:
            rec = json.load(f)
    except FileNotFoundError:
        print("还没有自检结果和每日记录，跳过")
        return 0
    date = str(rec.get("date", ""))
    status = str(rec.get("status", ""))
    reason = str(rec.get("reason", ""))
    print(f"每日记录：{date} {status} {reason}")
    if date != today:
        print("不是今天的记录，跳过")
        return 0
    st = load_state()
    if status == "failed" and (st.get("failed_date") != today or force):
        if send_tg(f"TangBot 每日任务失败\n日期：{date}\n原因：{rec.get('error') or reason or '未记录'}"):
            st["failed_date"] = today
            save_state(st)
    elif status == "running":
        print("还在跑，等下次检查")
    return 0


if __name__ == "__main__":
    sys.exit(main())
