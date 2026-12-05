#!/bin/sh
# router-log-watchdog.sh —— 看住 syslog 转发进程，断了自动拉起
#
# 为什么要它：GL.iNet 的远程日志转发由 `logread -h <ip> -p <port>` 这个进程维持。
# 实测会遇到两种"静默失联"：
#   1) TCP 模式下对端重启/网络抖动，logread 卡在死连接上不重连；
#   2) 路由器重启后转发进程没被拉起（/etc/init.d/log 没能重建它）。
# 表现都是：路由器"日志"页还在滚，日志中心却一条也收不到，而且不会有任何报错。
#
# 用法（加进 cron，每 5 分钟跑一次）：
#   echo '*/5 * * * * /root/router-log-watchdog.sh' >> /etc/crontabs/root
#   /etc/init.d/cron restart
#
# 手动跑一次看结论：
#   sh /root/router-log-watchdog.sh --check

set -u

LOG_IP="$(uci get system.@system[0].log_ip 2>/dev/null || true)"
LOG_PORT="$(uci get system.@system[0].log_port 2>/dev/null || echo 514)"
LOG_PROTO="$(uci get system.@system[0].log_proto 2>/dev/null || echo udp)"

[ -z "$LOG_IP" ] && { echo "未配置 log_ip，跳过"; exit 0; }

# 找转发进程：GL/OpenWrt 上是 logread -h <ip>，也有固件用 syslog-ng / rsyslog
alive() {
  pgrep -f "logread.*$LOG_IP" >/dev/null 2>&1 && return 0
  pgrep -f "logread.*-h" >/dev/null 2>&1 && return 0
  pgrep -x syslog-ng >/dev/null 2>&1 && return 0
  pgrep -x rsyslogd >/dev/null 2>&1 && return 0
  return 1
}

restart_forward() {
  echo "$(date '+%F %T') 转发进程不在，重启 log 服务（目标 ${LOG_IP}:${LOG_PORT}/${LOG_PROTO}）"
  /etc/init.d/log restart >/dev/null 2>&1
  sleep 3
  if alive; then
    echo "$(date '+%F %T') 已恢复"
    logger -t log-watchdog -p daemon.notice "syslog 转发已自动恢复 → ${LOG_IP}:${LOG_PORT}/${LOG_PROTO}"
  else
    echo "$(date '+%F %T') 重启后仍未起来，尝试直接拉起 logread"
    # 兜底：直接起一个 logread 管道转发
    ( logread -f 2>/dev/null | while IFS= read -r l; do
        if [ "$LOG_PROTO" = "tcp" ]; then
          printf '%s\n' "$l" | nc "$LOG_IP" "$LOG_PORT" >/dev/null 2>&1
        else
          printf '%s\n' "$l" >/dev/udp/"$LOG_IP"/"$LOG_PORT" 2>/dev/null
        fi
      done ) &
    logger -t log-watchdog -p daemon.warn "logread 未能恢复，已用兜底管道接管"
  fi
}

if [ "${1:-}" = "--check" ]; then
  echo "目标: ${LOG_IP}:${LOG_PORT}/${LOG_PROTO}"
  echo "日志级别: $(uci get system.@system[0].log_level 2>/dev/null || echo 默认)"
  if alive; then
    echo "转发进程: 在"
    pgrep -af "logread|syslog-ng|rsyslogd" | head -3
  else
    echo "转发进程: 不在（需要重启）"
  fi
  echo "最近 3 条本地日志:"
  logread 2>/dev/null | tail -3 | sed 's/^/  /'
  exit 0
fi

alive || restart_forward
exit 0
