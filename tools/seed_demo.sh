#!/bin/bash
# 灌入一批贴近真实的演示日志（供界面截图 / 观感检查）
set -u
PORT=${1:-15514}
python3 - "$PORT" <<'PY'
import socket, sys, time, random
port = int(sys.argv[1])
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)

hosts = [
    ("openwrt-main", "192.168.8.1"),
    ("switch-core", "192.168.8.2"),
    ("ap-living", "192.168.8.11"),
    ("cam-door", "192.168.8.31"),
    ("qnap-nas", "192.168.8.40"),
    ("printer-2f", "192.168.8.55"),
]

samples = [
    (134, "hostapd", "wlan0: STA 3c:cd:5d:11:22:33 IEEE 802.11: authenticated"),
    (134, "dnsmasq[2311]", "DHCPACK(br-lan) 192.168.8.66 3c:cd:5d:11:22:33 iphone"),
    (134, "dnsmasq[2311]", "DHCPDISCOVER(br-lan) 192.168.8.77 aa:bb:cc:dd:ee:ff"),
    (86, "netifd", "Interface 'wan' is now up"),
    (86, "pppd[1888]", "Sent PADT"),
    (30, "crond[771]", "job rsync failed with exit code 23"),
    (30, "backupd", "snapshot vol1 quota exceeded (95%)"),
    (11, "dropbear[9921]", "Bad password attempt for root from 192.168.8.99:51514"),
    (11, "sshd[4412]", "Failed password for invalid user admin from 203.0.113.7 port 55122 ssh2"),
    (12, "hostapd", "wlan1: STA deauthenticated (reason 3)"),
    (12, "kernel", "br-lan: received packet on eth0.2 with own address as source"),
    (13, "kernel", "eth0: link down"),
    (13, "kernel", "eth0: link up, 1000Mbps, full-duplex"),
    (14, "uhttpd[1201]", "Request: GET /cgi-bin/luci/admin/status"),
    (14, "nginx", "192.168.8.66 - - \"GET /api/v1/ping HTTP/1.1\" 200 12"),
    (15, "nvram", "commit: applied 3 changes"),
    (16, "SmartKit", "temperature 47C, fan 1200rpm"),
    (16, "p910nd[889]", "job 42 queued on printer0"),
    (190, "sysupgrade", "image check passed: openwrt-24.10-sysupgrade.bin"),
]

base = time.time() - 5 * 3600
n = 0
for i in range(420):
    h, ip = random.choice(hosts)
    pri, tag, msg = random.choice(samples)
    t = base + i * (5 * 3600 / 420) + random.random() * 20
    lt = time.localtime(t)
    ts = time.strftime("%b %e %H:%M:%S", lt)
    line = "<%d>%s %s %s: %s" % (pri, ts, h, tag, msg)
    s.sendto(line.encode(), ("127.0.0.1", port))
    n += 1
    if n % 60 == 0:
        time.sleep(0.05)
print("seeded", n)
PY

# 再补一条 RFC5424 与中文内容
python3 - "$PORT" <<'PY'
import socket, sys, datetime
port = int(sys.argv[1])
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
now = datetime.datetime.now().astimezone().isoformat(timespec="milliseconds")
s.sendto(("<14>1 %s switch-core ifmgr 7711 LINK - - GigabitEthernet1/0/24 link up 1000M full" % now).encode(), ("127.0.0.1", port))
s.sendto(("<14>%s cam-door onvif: 门禁读卡成功，工号 1024" % datetime.datetime.now().strftime("%b %e %H:%M:%S")).encode(), ("127.0.0.1", port))
print("extra sent")
PY
