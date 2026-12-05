# 日志中心 · fnlogs（飞牛 fnOS 原生 fpk）

把这台飞牛 NAS 变成局域网里的 **syslog 服务器 + 日志归档库**：路由器、交换机、AP、摄像头、Linux 主机、Docker 容器的日志统一收进来，长期落盘，按天/按容量自动清理，用浏览器就能检索、看实时流、配告警。

- 下载：见 [Releases](https://github.com/smiledeg/fnlogs/releases)（`fnlogs_<版本>_all.fpk`，x86_64 + arm64 双架构）
- 入口：`http://<NAS>:8622/app/fnlogs/`，或飞牛桌面图标（走统一网关 `/app/fnlogs`）
- 数据：`/vol1/@appdata/fnlogs/logs.db`（SQLite 单文件，含 WAL）

---

## 1. 为什么这么做：同类方案调研与原理

外部设备日志的采集协议事实标准是 **syslog**（UDP/TCP 514，RFC 3164 老格式、RFC 5424 新格式）。市面上做这件事的产品，差别几乎都在"收到之后怎么存、怎么查"。

| 方案 | 采集 | 存储 / 索引 | 资源占用 | 适合谁 |
| --- | --- | --- | --- | --- |
| **群晖 Log Center** | syslog-ng 内核，UDP/TCP/SSL，可选 RFC 3164 / 5424 / 自定义解析规则 | 全部进日志数据库（PostgreSQL），按归档设置轮转 | 中 | 群晖用户，开箱即用 |
| **Graylog** | syslog / GELF / Beats，多种 Input | Elasticsearch/OpenSearch **全字段倒排索引** + MongoDB 存配置 | 高（8–16 GB 起） | 数百台设备、要 Lucene 级全文检索与复杂流水线 |
| **Grafana Loki** | Promtail / Alloy / syslog 适配 | **只索引标签**（host、app、job），正文压缩成 chunk，查询时再扫 | 低（~700 MB 全套） | 云原生、按标签查、能接受"任意字符串搜索慢" |
| **rsyslog / syslog-ng** | 原生 syslog，磁盘队列保证不丢 | 纯文本文件按目录/主机切分，grep 检索 | 极低 | 只要"存下来"，检索交给 grep/awk |
| **Logdy / Dozzle** | stdin / 文件 tail / Docker socket | **不落盘**，只做内存环形缓冲 + WebSocket 推流 | 极低 | 实时 tail、排障，不看历史 |
| **本应用 fnlogs** | syslog UDP/TCP + HTTP + 文件 tail | **SQLite 单文件 + FTS5 trigram 全文索引 + 小时桶聚合** | 低（单进程 10 MB 二进制，常驻内存 ~30 MB） | 家用/小团队 NAS：要长期留存、要能搜、要省资源 |

三条关键结论，直接决定了本项目的设计：

1. **"全量倒排索引"对 NAS 太重**。Graylog 那套在 8 GB 内存的 NAS 上会把机器吃干；而 Loki 式"只索引标签"又搜不了任意字符串（NAS 用户最常见的动作恰恰是搜一个错误码）。
2. **纯文件 + grep 搜不动**。日志到千万行级别，`grep -r` 要几十秒，而且没法按级别/设备结构化过滤。
3. **不落盘的实时查看器不解决问题**。设备半夜掉线，早上要看昨天的日志，Logdy/Dozzle 这类工具帮不上。

所以这里选的是中间路线：**SQLite（单文件、无需常驻服务）+ FTS5 trigram 索引（能搜子串、能搜中文）+ 预聚合小时桶（概览不扫明细）**。代价是写入比纯文本慢一点（实测 2000 条/秒无压力），换来的是"一条 SQL 就能按设备/级别/时间/关键词任意组合过滤"。

### 为什么用 trigram 而不是默认分词

SQLite FTS5 的 `unicode61` 分词器对中文是"整段当一个词"，搜"状态变化"搜不到"端口状态变化"。`trigram` 分词器把文本切成 3 字符滑窗，**任意 ≥3 字符的子串**都能命中（中英文一致）。不足 3 字符的词（如"错误"）退回 `LIKE` 扫描——这类查询本来就少，且有时间和设备条件收窄。

---

## 2. 功能

**采集（不需要在设备上装 agent）**
- Syslog **UDP** 与 **TCP**，默认 514，可加备用端口（默认再监听 5514）
- 同时兼容 **RFC 3164**（`<PRI>MMM dd HH:MM:SS host tag: msg`）、**RFC 5424**（含结构化数据）、以及无 PRI 的裸文本
- TCP 支持两种分帧：**RFC 6587 octet-counting**（`<长度> <报文>`）与换行分帧，按首字节自动判别
- **HTTP 写入** `POST /api/ingest`（JSON / 纯文本 / GET 查询参数），带 token 鉴权
- **日志文件监视**：轮询共享目录里的文件（支持通配符），按 syslog 解析或整行入库，记录偏移量，断点续读、自动处理轮转

**设备识别**
- 设备以「主机名 + IP」联合识别：两台同名设备（批量部署的摄像头、出厂默认名的 AP）各自独立显示，
  IP 不会被最后上报的那台覆盖
- 设备列表、筛选下拉、别名 / 静音 / 删除都按「主机名+IP」精确作用，删一台不会带走另一台的日志
- 老库启动时自动把 `devices` 表重建为联合主键，原有别名与静音设置保留

**下载 / 导出**
- **不限条数**：单条查询流式写出（不再有 OFFSET 分页的 10 万条上限），实测 21 万条 0.8 秒
- **命名规则**：`设备名_开始时间_截止时间.扩展名`，如 `router_20261103-1258_20260911-2007.csv`
- **按设备拆包**：设备页「下载全部日志」会每台设备一个文件，打包成 ZIP，内含 `_清单.csv`（文件名/设备/IP/MAC/起止/条数/合计）
- 格式：CSV（带 BOM，Excel 直接开）/ TXT（超大日志推荐，Excel 单表上限 104 万行）/ JSON

**存储与检索**
- SQLite + WAL，批量提交（250 ms / 1024 条），写入永不阻塞读
- FTS5 trigram 全文索引（msg / host / app），支持多词 AND、短语引号
- 正则检索（Go 侧过滤，带扫描上限提示）
- 按设备（多选）、严重级别、时间范围任意组合过滤
- CSV 导出（带 BOM，Excel 直接打开不乱码）

**运维视图**
- 概览：今日/近 24h 入库量、24 小时柱状图、级别分布、Top 设备、最近异常
- 实时日志：SSE 推流（网关不支持流式时自动降级为 2.5 s 轮询）
- 设备：自动发现、别名、静音（真的丢弃，不落盘不推送）、**删除设备（连同日志）**
- 规则：窗口 + 阈值 + 冷却，通道支持通用 Webhook / 企业微信 / 钉钉 / 飞书 / 邮件（SMTP）
- 设置：端口/Token/保留策略在线改，改完热生效（监听器重建，不重启应用）

**保留策略**：天数上限与容量上限**同时生效**，谁先到就删最旧的；删除后 `incremental_vacuum` + WAL checkpoint 回收空间。

---

## 3. 数据流

```
设备 ──UDP/TCP:514──┐
设备 ──HTTP/ingest──┤
共享目录文件 ─tail──┴─→ 解析(RFC3164/5424) ─→ Entry
                                              │
                        ┌─────────────────────┼──────────────────────┐
                        ↓                     ↓                      ↓
                   Hub(SSE 广播)        chan(65536)            (静音则丢弃)
                                              ↓
                                    批量写入 goroutine
                                              ↓
                        logs 明细 + logs_fts + hourly 聚合 + devices
                                              ↓
                                   查询/搜索/统计/告警评估
```

**为什么用 channel + 批量写**：syslog 是 UDP 洪水式流量，逐条 `INSERT` 会让 WAL 疯狂 fsync。攒批提交把 2000 次写压成 1 次事务；通道满时**主动丢弃并计数**（概览里能看到 `dropped`），宁可丢日志也不让 NAS I/O 被拖死。

**为什么概览不 `COUNT(*)` 明细**：`hourly(bucket, host, severity, n, bytes)` 按小时预聚合，24 小时图、级别分布、总量全部走这张小表，百万行也只是几毫秒。

---

## 4. 目录结构

```
fnlogs/
├─ src/                  Go 源码（单模块，无 CGO）
│  ├─ main.go            启动、监听、信号、保留策略循环
│  ├─ config.go          config.json 读写（TRIM_PKGETC）
│  ├─ syslog.go          RFC 3164 / 5424 解析
│  ├─ ingest.go          UDP/TCP/HTTP/文件 tail + 反查主机名
│  ├─ store.go           SQLite 建表、批量写、检索、聚合、保留
│  ├─ hub.go             实时流广播
│  ├─ rules.go           告警规则 CRUD + 评估 + 通知
│  ├─ api.go             REST 接口 + 网关前缀路由
│  ├─ web.go             静态资源（embed）
│  └─ web/               index.html / app.js / style.css（零依赖）
├─ fpk/                  fpk 打包目录（manifest、cmd、config、app、wizard）
├─ tools/
│  ├─ build_fpk.sh       一键：同步→编译双架构→fnpack 打包→取回
│  ├─ build_remote.sh    在 NAS 上编译
│  ├─ dev_run.sh         开发实例（FNL_WEB_DIR 免重编译改前端）
│  ├─ seed_demo.sh       灌演示数据
│  ├─ smoke_test*.sh     三轮接口/协议测试
│  └─ mkicon.go          生成应用图标
└─ dist/                 产物 fpk
```

---

## 5. 设备接入

**OpenWrt**
```sh
uci set system.@system[0].log_ip='<NAS IP>'
uci set system.@system[0].log_port='514'
uci set system.@system[0].log_proto='udp'   # 或 tcp
uci commit system && /etc/init.d/log restart
```

**Linux（rsyslog）**
```sh
echo '*.* @<NAS IP>:514' > /etc/rsyslog.d/90-fnlogs.conf
systemctl restart rsyslog
```

**HTTP（任何能发请求的设备）**
```sh
curl -X POST "http://<NAS IP>:8622/api/ingest?token=<Token>" \
  -H 'Content-Type: application/json' \
  -d '{"host":"cam-01","severity":4,"msg":"门磁触发"}'
```
Token 在「设置 → 采集通道」里，可一键重置。

**Docker**
```sh
docker run --log-driver=syslog \
  --log-opt syslog-address=udp://<NAS IP>:514 \
  --log-opt tag="{{.Name}}" your-image
```

---

## 6. 构建

```bash
bash tools/build_fpk.sh      # 产物 dist/fnlogs_<ver>_all.fpk
```

构建机是飞牛 NAS 本身（`~/go1.23` + `~/fnpack`）。`modernc.org/sqlite` 是纯 Go 实现，`CGO_ENABLED=0` 直接交叉编译 arm64。

**升级注意（踩过的坑）**：`appcenter-cli install-fpk` 对已安装的同名应用**不会替换 payload**（即使版本号变大，日志里连 install 记录都不产生）。正确做法是 `stop → uninstall → install-fpk`；`@appdata`、`@appconf` 会保留，数据不丢。本次 1.0.1 就是这么装的，11 条历史日志完好。

---

## 7. 为什么路由器「日志」页里的东西转不全

不少路由器固件（OpenWrt 系、GL.iNet 等）的日志页面有多个标签，但它们**不是同一个数据源**，
syslog 转发只覆盖其中一路：

| 标签 | 真实来源 | syslog 转发能否带走 |
| --- | --- | --- |
| 系统日志 | `logd` 环形缓冲（`/dev/log`） | ✔ 能 |
| 内核日志 | `/dev/kmsg`，`logd` 也会收 | ✔ 能（实测收到 188 条 kernel） |
| 崩溃日志 | 崩溃处理程序自己写的文件 | ✘ 不能 |
| 云平台日志 | `gl-cloud` 守护进程自己的文件 | ✘ 不能 |
| Nginx 日志 | `/var/log/nginx/*.log` | ✘ 不能 |

另外两条容易误解的地方：

- **历史不会补发**。syslog 是"直播"，打开转发那一刻之前缓存在 RAM 环形缓冲里的日志不会重传。
- **UDP 无重传**。路由器刷屏（netifyd / DHCP / 无线客户端上下线）时可能丢包；要稳就改成
  `log_proto=tcp`（本应用已支持并验证过）。

要补齐后三类，用 `tools/router-log-forward.sh`：它把那些文件 `tail` 出来，用 `logger` 重新注入本机
syslog，于是顺着已经配好的转发通道进日志中心，零依赖、不用开新端口。

```sh
# 放到路由器上（/root/），先看有哪些文件可补
sh /root/router-log-forward.sh --probe
# 常驻 + 开机自启
nohup sh /root/router-log-forward.sh >/dev/null 2>&1 &
echo '/root/router-log-forward.sh >/dev/null 2>&1 &' >> /etc/rc.local
```

## 8. 设备识别：为什么是 host + IP

早期版本用主机名当设备主键，遇到两个问题：

1. **同名不同机被合并**：两台摄像头都叫 `IPC-01`（出厂默认名），或者批量部署的 AP 同型号同名，
   日志会归到同一行设备上；
2. **IP 被覆盖**：设备表的 `ip` 字段只存一个值，最后上报的那台会把 IP 刷掉，界面上永远是"最新那台"的地址。

1.0.3 起改成 `PRIMARY KEY(host, ip)`：

| 场景 | 结果 |
| --- | --- |
| `IPC-01` 来自 192.168.1.31 / 192.168.1.32 | 两条设备记录，各自累计条数与最近上报时间 |
| 按设备筛选（`dev=IPC-01@192.168.1.31`） | 只返回该 IP 的日志 |
| 别名 / 静音 / 删除 | 只作用于该「主机名+IP」这一台 |
| 设备改名（比如把 IP 归属改对） | 新增一条记录；旧记录可手动删除，不会影响新记录 |

前端下拉与设备列表在同名时会把 IP 一起显示（`IPC-01 · 192.168.1.32`），不同名时不啰嗦。

**同一台设备换 IP 会自动归并（1.1.0 起）**

syslog 报文里没有序列号，能用的身份线索只有「主机名 + 源 IP」。为了兼顾「同名不同机要分开」和
「同机换 IP 要合并」，按下面的顺序判定：

| 判据 | 说明 |
| --- | --- |
| **MAC 相同** | 从 NAS 的邻居表（`/proc/net/arp`）取 MAC，并对活跃设备发一次 UDP/ping 触发 ARP。同一 MAC + 同一主机名 → 一定是同一台，合并 |
| **网关 MAC 保护** | 某个 MAC 同时对应多个主机名时（路由器代转），不据此合并 |
| **时间窗** | 拿不到 MAC 时，同一主机名下只有两条记录、活跃区间完全不相交、间隔超过 `merge_window_min`（默认 15 分钟）→ 判为换 IP，合并 |
| **同时在线保护** | 两个 IP 同时出现在邻居表里 → 两台都在线，绝不合并 |

合并时保留别名/备注/静音，条数相加，旧 IP 记入 `device_ips` 历史（设备详情里的「曾用 IP」）。
这些任务每 90 秒跑一次，也可以在设置里关掉自动归并。

**写入时改写主机名**：有些设备会用好几个名字上报同一台机器——默认主机名、带 `.lan` / `.local` 后缀的名字、
厂商域名（形如 `console.<厂商>.com`）等，同一个 IP 对应多个 hostname。只做「事后合并」会被后续日志
反复建出重复行（删了又出现），所以归并成功后把「别名主机名 → 规范主机名」写进 `host_canon`，
写入端直接改写 host，从源头不再产生重复设备。

> 代价：设备换了 IP 且**拿不到 MAC**（跨网段）时会新增一条记录。旧记录按「最近上报」排序沉底，
> 需要的话在设备页点「删除」即可。

**只改主键还不够**：1.0.3 只动了表结构，写入时把日志攒成设备记录的聚合 map 仍以主机名为键，
同一批里两台同名设备的计数会被并到一行、`ip` 取最后一条。表现就是「表里只有一行、但计数是两台之和」。
1.0.4 把聚合键也改成 `(host, ip)`，并在升级后首次启动时按明细日志全量重算一次 `devices`
（`meta.devices_rebuilt_v2` 标记，只跑一次），历史数据一并纠正，别名/备注/静音保留。

## 9. 已知限制 / 下一步

- **514 需要 root**：`config/privilege` 声明 `run-as: root`。若端口被占用会在状态接口里明确报错，并继续用 5514 收。
- **TLS syslog（RFC 5425）未做**：证书管理对家用场景收益不高，暂用内网明文 + 网段隔离。
- **删除明细日志按设备/全部两种粒度**，暂不支持"按时间区间删除指定关键词"。
- **下载必须用 `window.open`，不能用 `location.href`**：飞牛桌面用 iframe 承载应用，
  iframe 内跳转到 `Content-Disposition: attachment` 的地址会被沙箱拦掉（无 `allow-downloads`），
  用户看到的就是"点了没反应"。`startDownload()` 已统一处理。
- **不要用浏览器原生 `prompt()` / `confirm()`**：飞牛桌面和手机 App 用 iframe/WebView 承载应用，
  原生对话框在沙箱里会被静默拦截（`prompt` 返回 null、`confirm` 返回 false，界面上毫无反应）。
  1.0.5 起所有输入与确认都走页面内自绘弹窗（`uiDialog` / `uiConfirm`），新增功能请沿用。
- **FTS 索引体积**约为正文的 2–4 倍，属 trigram 的固有代价；容量上限会自动兜底。
- **WAL 不会自动缩容**：SQLite 的 WAL 文件 checkpoint 后仍停在高水位。`VACUUM` 会把整库重写进 WAL，
  如果不设 `journal_size_limit`，文件会一路涨（实测 470MB 的库把 WAL 顶到 2.4GB）。
  现在开库即设 `journal_size_limit=64MB`，压缩前后各做一次 `wal_checkpoint(TRUNCATE)`，
  后台每 10 分钟检查一次、WAL 超 128MB 自动截断。
- 若单机日增日志超过约 500 万条，建议改用 Loki/Graylog 这类分布式方案——这已超出 NAS 单机的设计目标。
