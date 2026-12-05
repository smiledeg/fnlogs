#!/bin/sh
# fnlogs-forward.sh —— 把路由器上「不走 syslog」的日志补进转发管道，并看住转发进程
#
# GL.iNet / OpenWrt 的「日志」页有五个标签，数据源各不相同：
#   系统日志   logd 环形缓冲            → 已经在转发            ✔
#   内核日志   /dev/kmsg，logd 也收      → 已经在转发            ✔
#   崩溃日志   /tmp/log/crash_log       → 本脚本补              ✘
#   云平台日志 gl-cloud                 → 大多走 syslog，本脚本兜底文件 ✘
#   Nginx 日志 /tmp/log/nginx/error.log → 本脚本补              ✘
#
# 补的方式：把文件读出来，用 logger 重新注入本机 syslog，
# 于是顺着已配好的 log_ip 转发到飞牛「日志中心」，不需要新开端口、不装依赖。
#
# 用法：
#   sh fnlogs-forward.sh --probe     # 看这台机器上有哪些源、转发是否正常
#   sh fnlogs-forward.sh --once      # 只同步一轮（调试）
#   sh fnlogs-forward.sh             # 常驻（默认，内部 10 秒轮询）
#
# 开机自启（写进 /etc/rc.local，退出前那一行）：
#   /root/fnlogs-forward.sh >/dev/null 2>&1 &

set -u

STATE=/etc/fnlogs-state
mkdir -p "$STATE" 2>/dev/null

# 文件 → syslog tag → 优先级。tag 决定日志中心里的「类别」：
#   nginx-*  → Nginx 日志；crash → 崩溃日志；cloud → 云平台日志
FILE_SPECS="
/tmp/log/nginx/error.log|nginx-error|daemon.err
/tmp/log/gl-cloud.log|cloud|daemon.info
/var/log/gl-cloud.log|cloud|daemon.info
"

CRASH_LOG=/tmp/log/crash_log
MAX_CRASH_LINES=800

logread_alive() {
  pgrep -f "logread .*-h " >/dev/null 2>&1 && return 0
  pgrep -f "logread .*-r " >/dev/null 2>&1 && return 0
  pgrep -x syslog-ng >/dev/null 2>&1 && return 0
  pgrep -x rsyslogd >/dev/null 2>&1 && return 0
  return 1
}

ensure_logread() {
  logread_alive && return 0
  /etc/init.d/log restart >/dev/null 2>&1
  sleep 3
  if logread_alive; then
    logger -t log-watchdog -p daemon.notice "syslog 转发进程曾退出，已自动重启"
  else
    logger -t log-watchdog -p daemon.warn "syslog 转发进程不在，且自动重启失败"
  fi
}

send_line() { # $1=tag $2=prio $3=line
  logger -t "$1" -p "$2" -- "$3" 2>/dev/null || true
}

# Nginx 的错误日志一行一个级别（[notice]/[error]/...），
# 直接把文件整体标成 err 会让日志中心里全是红色，这里按行还原。
line_prio() { # $1=line $2=默认
  case "$1" in
    *"[emerg]"*|*"[alert]"*|*"[crit]"*) echo "daemon.crit" ;;
    *"[error]"*) echo "daemon.err" ;;
    *"[warn]"*) echo "daemon.warning" ;;
    *"[notice]"*) echo "daemon.notice" ;;
    *"[info]"*) echo "daemon.info" ;;
    *) echo "$2" ;;
  esac
}

sync_file() { # $1=path $2=tag $3=prio
  f=$1
  [ -f "$f" ] || return 0
  key=$(echo "$f" | tr '/' '_')
  off=$(cat "$STATE/off$key" 2>/dev/null || echo 0)
  size=$(wc -c <"$f" 2>/dev/null | tr -d ' ')
  [ -z "$size" ] && return 0
  # 文件被轮转/重建：/tmp 在重启后是空的，此时从头读才是对的
  if [ "$size" -lt "$off" ]; then
    off=0
  fi
  [ "$size" -eq "$off" ] && return 0

  tail -c +$((off + 1)) "$f" 2>/dev/null | while IFS= read -r line; do
    [ -n "$line" ] || continue
    send_line "$2" "$(line_prio "$line" "$3")" "$line"
  done
  echo "$size" >"$STATE/off$key"
}

sync_crash() {
  [ -f "$CRASH_LOG" ] || return 0
  h=$(md5sum "$CRASH_LOG" 2>/dev/null | cut -d' ' -f1)
  [ -z "$h" ] && return 0
  [ "$h" = "$(cat "$STATE/crash.hash" 2>/dev/null)" ] && return 0

  total=$(wc -l <"$CRASH_LOG" 2>/dev/null | tr -d ' ')
  sent=$(cat "$STATE/crash.lines" 2>/dev/null || echo 0)
  [ "$total" -lt "$sent" ] && sent=0

  if [ "$total" -gt "$sent" ]; then
    tail -n +$((sent + 1)) "$CRASH_LOG" 2>/dev/null | head -n "$MAX_CRASH_LINES" |
      while IFS= read -r line; do
        [ -n "$line" ] || continue
        send_line "crash" "daemon.crit" "$line"
      done
    if [ $((total - sent)) -gt "$MAX_CRASH_LINES" ]; then
      send_line "crash" "daemon.crit" "（崩溃日志较长，本次只转发了前 $MAX_CRASH_LINES 行，共 $total 行）"
    fi
  fi
  echo "$total" >"$STATE/crash.lines"
  echo "$h" >"$STATE/crash.hash"
}

probe() {
  echo "主机: $(cat /proc/sys/kernel/hostname 2>/dev/null)"
  echo "转发目标: $(uci get system.@system[0].log_ip 2>/dev/null || echo 未配置):$(uci get system.@system[0].log_port 2>/dev/null || echo 514)/$(uci get system.@system[0].log_proto 2>/dev/null || echo udp)"
  echo "日志级别: $(uci get system.@system[0].log_level 2>/dev/null || echo 默认)"
  if logread_alive; then
    echo "转发进程: 在   $(pgrep -af 'logread' | head -1)"
  else
    echo "转发进程: 不在（会自动重启）"
  fi
  echo
  echo "可补的日志源："
  for spec in $FILE_SPECS; do
    f=${spec%%|*}
    rest=${spec#*|}
    tag=${rest%%|*}
    [ -f "$f" ] || continue
    printf '  %-34s %8s bytes  → tag %s\n' "$f" "$(wc -c <"$f" | tr -d ' ')" "$tag"
  done
  if [ -f "$CRASH_LOG" ]; then
    printf '  %-34s %8s bytes  → tag crash\n' "$CRASH_LOG" "$(wc -c <"$CRASH_LOG" | tr -d ' ')"
  else
    echo "  $CRASH_LOG  （暂无，发生崩溃后才会生成）"
  fi
  echo
  echo "syslog 最近 3 条（确认管道本身是通的）："
  logread 2>/dev/null | tail -3 | sed 's/^/  /'
}

once() {
  ensure_logread
  for spec in $FILE_SPECS; do
    f=${spec%%|*}
    rest=${spec#*|}
    tag=${rest%%|*}
    prio=${rest#*|}
    sync_file "$f" "$tag" "$prio"
  done
  sync_crash
}

case "${1:-}" in
  --probe)
    probe
    ;;
  --once)
    once
    ;;
  *)
    # 常驻：单实例
    PIDFILE=/var/run/fnlogs-forward.pid
    if [ -f "$PIDFILE" ] && kill -0 "$(cat "$PIDFILE")" 2>/dev/null; then
      echo "已在运行 (pid $(cat "$PIDFILE"))"
      exit 0
    fi
    echo $$ >"$PIDFILE"
    echo "fnlogs-forward 启动，状态目录 $STATE"
    while :; do
      once
      sleep 10
    done
    ;;
esac
