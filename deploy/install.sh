#!/bin/bash
# TangBot 服务器安装脚本（由本地一键部署工具通过 SSH 调用）
# 用法：install.sh <二进制> <vault> <settings|-> <01:00> <group>
set -euo pipefail

BIN="${1:?binary}"
VAULT="${2:?vault}"
SETTINGS="${3:--}"
AT="${4:-01:00}"
GROUP="${5:-main}"
SECRET="/tmp/tangbot.secret.new"
TPL="/tmp/tangbot.service.tmpl"

log(){ printf '  %s\n' "$*"; }

[[ -f "$BIN" ]] || { echo "missing binary"; exit 11; }
if [[ "$VAULT" != "-" && ! -f "$VAULT" ]]; then echo "missing vault"; exit 12; fi
# 口令可选：没有就先空着，第一次在界面导入账号时自动写入
[[ -f "$TPL" ]] || { echo "missing unit template"; exit 14; }

# 1) 专用用户
if ! id -u tangbot >/dev/null 2>&1; then
  useradd --system --home /opt/tangbot --shell /usr/sbin/nologin tangbot
  log "created user tangbot"
fi

# 2) 目录
install -d -m 0755 /opt/tangbot
install -d -m 0700 -o tangbot -g tangbot /opt/tangbot/data
install -d -m 0700 -o tangbot -g tangbot "/opt/tangbot/data/${GROUP}"

# 3) 程序与密文
install -m 0755 "$BIN" /opt/tangbot/tangbot.new
mv -f /opt/tangbot/tangbot.new /opt/tangbot/tangbot

if [[ -f "/opt/tangbot/data/${GROUP}/keys.json" ]]; then
  cp -f "/opt/tangbot/data/${GROUP}/keys.json" "/opt/tangbot/data/${GROUP}/keys.json.bak.$(date +%Y%m%d%H%M%S)" || true
fi
if [[ "$VAULT" != "-" && -f "$VAULT" ]]; then
  install -m 0600 -o tangbot -g tangbot "$VAULT" "/opt/tangbot/data/${GROUP}/keys.json"
fi
if [[ "$SETTINGS" != "-" && -f "$SETTINGS" ]]; then
  install -m 0600 -o tangbot -g tangbot "$SETTINGS" "/opt/tangbot/data/${GROUP}/keys.json.settings.json"
fi
chown -R tangbot:tangbot "/opt/tangbot/data"

# 4) 解锁口令（root 0400，服务通过 systemd credential 读）
install -d -m 0750 -o root -g root /etc/tangbot
if [[ -s "$SECRET" ]]; then
  install -m 0600 -o tangbot -g tangbot "$SECRET" "/opt/tangbot/data/${GROUP}/.secret"
  rm -f "$SECRET"
fi

# 4b) 可选环境变量（Telegram 通知等）
ENVFILE="${6:--}"
if [[ "$ENVFILE" != "-" && -f "$ENVFILE" ]]; then
  install -m 0600 -o root -g root "$ENVFILE" /etc/tangbot/tangbot.env
  rm -f "$ENVFILE"
fi

# 5) unit
sed -e "s|@@GROUP@@|${GROUP}|g" -e "s|@@AT@@|${AT}|g" "$TPL" > /etc/systemd/system/tangbot.service
chmod 0644 /etc/systemd/system/tangbot.service
rm -f "$TPL"

systemctl daemon-reload
systemctl enable tangbot.service >/dev/null 2>&1 || true
systemctl restart tangbot.service

# 6) 等它起来
for i in $(seq 1 15); do
  if systemctl is-active --quiet tangbot.service; then
    log "tangbot.service is active"
    break
  fi
  sleep 1
done
systemctl is-active tangbot.service
