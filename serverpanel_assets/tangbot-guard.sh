#!/usr/bin/env bash
# tangbot-guard.sh — TangBot 守护（每 2 分钟由 systemd timer 调用）
# 只检查本实例并进行有限次重启：不触碰其他服务。
set -u
SERVICE="tangbot"
STATE="${STATE:-/run/tangbot-guard}"
TOKEN_FILE="${TOKEN_FILE:-/opt/tangbot/data/main/.token}"
API="${API:-http://127.0.0.1:8977/api/game}"
HEALTH_FAIL_MAX="${HEALTH_FAIL_MAX:-3}"
MEM_GUARD_KB="${MEM_GUARD_KB:-$((280 * 1024))}"
MEM_HIGH_MAX="${MEM_HIGH_MAX:-3}"
RESTART_COOLDOWN="${RESTART_COOLDOWN:-900}"
mkdir -p "$STATE"

log() { logger -t tangbot-guard -- "$*"; }
read_int() { if [ -s "$1" ]; then cat "$1" 2>/dev/null || echo 0; else echo 0; fi; }
write_int() { printf '%s\n' "$2" > "$1"; }
reset() { write_int "$1" 0; }
inc() { local f="$1" n; n=$(read_int "$f"); n=$((n + 1)); write_int "$f" "$n"; echo "$n"; }
now=$(date +%s)

state=$(systemctl is-active "$SERVICE" 2>/dev/null || true)
if [ "$state" != "active" ]; then
  if [ "$(read_int "$STATE/down")" != "1" ]; then
    write_int "$STATE/down" 1
    log "tangbot 非 active（${state:-unknown}）；由 systemd 按 Restart=always 处理，守护不做额外拉起"
  fi
  reset "$STATE/health_fail"
  reset "$STATE/mem_high"
  exit 0
fi
write_int "$STATE/down" 0

pid=$(systemctl show -p MainPID --value "$SERVICE" 2>/dev/null)
mem_kb=$(awk '/^VmRSS:/ {print $2}' "/proc/${pid:-0}/status" 2>/dev/null || true)
[ -n "$mem_kb" ] || mem_kb=0
mem_mb=$((mem_kb / 1024))

code="000"
if [ -s "$TOKEN_FILE" ]; then
  token=$(tr -d '\r\n' < "$TOKEN_FILE" | head -c 512)
  code=$(printf 'header = "X-Token: %s"\n' "$token" | curl -s -o /dev/null -w '%{http_code}' --max-time 8 -K - "$API" 2>/dev/null || true)
  [ -n "$code" ] || code="000"
fi
if [ "$code" = "200" ]; then
  reset "$STATE/health_fail"
else
  n=$(inc "$STATE/health_fail")
  log "健康检查失败 HTTP=${code}（连续 ${n} 次），rss=${mem_mb}MB"
fi

if [ "$mem_kb" -ge "$MEM_GUARD_KB" ]; then
  n=$(inc "$STATE/mem_high")
  log "内存偏高 rss=${mem_mb}MB（连续 ${n} 次）"
else
  reset "$STATE/mem_high"
fi

hf=$(read_int "$STATE/health_fail")
mh=$(read_int "$STATE/mem_high")
reason=""
[ "$hf" -ge "$HEALTH_FAIL_MAX" ] && reason="连续 ${hf} 次健康检查失败"
[ "$mh" -ge "$MEM_HIGH_MAX" ] && reason="${reason:+$reason；}连续 ${mh} 次 rss 高于阈值（当前 ${mem_mb}MB）"
[ -z "$reason" ] && exit 0

last=$(read_int "$STATE/last_restart")
if [ $((now - last)) -lt "$RESTART_COOLDOWN" ]; then
  log "触发条件但处于冷却期：$reason"
  exit 0
fi
write_int "$STATE/last_restart" "$now"
reset "$STATE/health_fail"
reset "$STATE/mem_high"
log "重启 tangbot：$reason"
systemctl restart "$SERVICE" >/dev/null 2>&1 || log "systemctl restart 返回失败"
exit 0
