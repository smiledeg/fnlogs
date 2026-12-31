package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const appVersion = "1.7.9"

// Config 持久化在 TRIM_PKGETC/config.json，修改后立即生效（监听端口会热重建）。
type Config struct {
	// 采集
	SyslogUDP   bool  `json:"syslog_udp"`
	SyslogTCP   bool  `json:"syslog_tcp"`
	SyslogPort  int   `json:"syslog_port"`
	ExtraPorts  []int `json:"extra_ports"`
	HTTPIngest  bool  `json:"http_ingest"`
	IngestToken string `json:"ingest_token"`
	AnonIngest  bool  `json:"anon_ingest"`
	// 采集来源 IP 白名单（留空不限制）：支持单个 IP 或 CIDR（如 192.168.8.0/24），
	// 同时作用于 HTTP 写入与 syslog UDP/TCP；不在名单内的来源直接拒绝/丢弃。
	IngestAllowIPs []string `json:"ingest_allow_ips"`

	// 文件采集（外部设备导出的日志文件 / 共享目录）
	TailPaths     []string `json:"tail_paths"`
	TailSyslogFmt bool     `json:"tail_syslog_format"`

	// 保留策略
	RetentionDays int `json:"retention_days"`
	MaxDBMB       int `json:"max_db_mb"`

	// IPv6 监听：默认关闭，Web 端口与 syslog 端口默认只监听 IPv4（0.0.0.0）。
	// 开启后额外监听 [::]（TCP6）或双栈（UDP/TCP），公网 IPv6 环境下会直接暴露这些端口。
	ListenIPv6 bool `json:"listen_ipv6"`

	// 直连网址访问：默认开启（直连 8622 需账密）。关闭后停止监听直连 Web 端口，
	// 只保留飞牛桌面统一网关（Unix Socket）入口；HTTP 写入与直连导出也会停用。
	WebDirectEnable *bool `json:"web_direct_enable,omitempty"`

	// 其它
	ReverseDNS bool   `json:"reverse_dns"`

	// 设备归并：同一台设备换 IP（DHCP）后自动识别为同一台
	AutoMerge      bool `json:"auto_merge"`
	MergeWindowMin int  `json:"merge_window_min"`
	// 直连端口访问账号：Web 8622 等直连请求必须用这套账密做 HTTP Basic 鉴权；
	// 统一网关（Unix Socket）由 fnOS 完成登录校验，不走这里。
	WebUser     string `json:"web_user"`
	WebPass     string `json:"web_password"`
	WebPassAuto bool   `json:"web_password_auto,omitempty"` // 密码是首次/重置时自动生成的随机值（尚未由用户设置）
	Theme       string `json:"theme"`

	// 归档：满足任一条件时把老日志搬进独立文件
	ArchiveEnable    bool   `json:"archive_enable"`
	ArchiveAfterMB   int    `json:"archive_after_mb"`
	ArchiveAfterDays int    `json:"archive_after_days"`
	ArchiveDir       string `json:"archive_dir"`

	// 整库备份：每天定时用 VACUUM INTO 生成一份完整 SQLite 快照，保留最近 N 份
	BackupEnable bool   `json:"backup_enable"`
	BackupHour   int    `json:"backup_hour"`
	BackupKeep   int    `json:"backup_keep"`
	BackupDir    string `json:"backup_dir"`

	// 定时压缩数据库：每天指定时间执行一次 SQLite VACUUM，回收删除后的空洞
	VacuumEnable bool `json:"vacuum_enable"`
	VacuumHour   int  `json:"vacuum_hour"`

	// 入库前脱敏规则（每行一个正则，命中内容替换为 [已脱敏]；同时作用于 msg 与 raw）
	RedactRules []string `json:"redact_rules"`

	// 按来源限速（每秒每来源最多入库条数；0=不限）
	SourceRateLimit int `json:"source_rate_limit"`

	// 磁盘空间保护：数据盘可用空间低于该值（MB）时告警并自动清理最旧日志；0=关闭
	DiskWarnMB int `json:"disk_warn_mb"`

	// 告警维护窗口 / 临时静音
	MaintEnable    bool   `json:"maint_enable"`
	MaintStart     string `json:"maint_start"` // HH:MM
	MaintEnd       string `json:"maint_end"`   // HH:MM
	AlertMuteUntil int64  `json:"alert_mute_until"` // 临时静音到该时间戳（毫秒，0=无）

	// 设备沉默告警（分钟，0=关闭）：设备超过该时间未上报触发一次，恢复后再发一次
	SilenceMinutes int    `json:"silence_minutes"`
	SilenceChannel string `json:"silence_channel"`
	SilenceTarget  string `json:"silence_target"`

	// 历史数据保留（0=不限）
	AlertKeepDays   int `json:"alert_keep_days"`
	ReportKeepDays  int `json:"report_keep_days"`
	AIUsageKeepDays int `json:"ai_usage_keep_days"`
	// 僵尸设备清理（天，0=关闭）：超期未上报的设备移入归档表并保留别名/备注/图标，再次上报时恢复
	ZombieKeepDays int `json:"zombie_keep_days"`

	// AI 总开关：关闭后不发起任何模型请求（测试连接 / 获取模型 / 告警分析 / 报告分析全部停用）
	AIEnable *bool `json:"ai_enable,omitempty"` // nil=未配置（按开启处理）

	// AI（OpenAI 兼容接口：本地 Ollama/LM Studio/vLLM 或云端 DeepSeek/通义/OpenAI 等）
	// 不填 base_url/model 就完全不联网，不调用任何模型
	AIBaseURL    string `json:"ai_base_url"`
	AIAPIKey     string `json:"ai_api_key"`
	AIModel      string `json:"ai_model"`
	AITimeoutSec int    `json:"ai_timeout_sec"`
	AIAutoAlert  bool   `json:"ai_auto_alert"` // 新告警触发后自动分析

	// 飞牛系统日志同步（只读本机 eventlogger 库，默认关闭）
	FnSyslogSync bool   `json:"fn_syslog_sync"`
	FnSyslogPath string `json:"fn_syslog_path"`

	// 报告：日报每天生成（总结前一天），周报每周一生成（总结近 7 天）
	ReportEnable bool `json:"report_enable"`
	ReportHour   int  `json:"report_hour"`
	ReportAI     bool `json:"report_ai"` // 报告里附带 AI 分析段落
	// 仅分析指定设备（设备 key 列表，空=全部设备）；日报/周报生效
	ReportDevices []string `json:"report_devices"`

	// 告警推送：全局最小发送间隔（秒），所有规则/通道共用，防止触发推送平台限流
	PushMinIntervalSec int `json:"push_min_interval_sec"`

	// 邮件通知（规则里选择 email 通道时使用）
	SMTPHost string `json:"smtp_host"`
	SMTPPort int    `json:"smtp_port"`
	SMTPUser string `json:"smtp_user"`
	SMTPPass string `json:"smtp_pass"`
	SMTPFrom string `json:"smtp_from"`
}

var (
	cfgMu   sync.RWMutex
	curCfg  Config
	cfgFile string
	etcDir  string
	varDir  string
	destDir string
)

func defaultCfg() Config {
	return Config{
		SyslogUDP:     true,
		SyslogTCP:     true,
		// 非 root 运行无法绑定 <1024 的特权端口，默认用 5514（路由器端可改）
		SyslogPort:    5514,
		ExtraPorts:    []int{},
		HTTPIngest:    true,
		IngestToken:   newToken(),
		AnonIngest:    false,
		TailPaths:     []string{},
		TailSyslogFmt: true,
		RetentionDays: 30,
		MaxDBMB:       8192,
		ReverseDNS:    false,
		AutoMerge:     true,
		MergeWindowMin: 15,
		WebUser:        "admin",
		WebDirectEnable: boolPtr(true),
		Theme:          "auto",
		ArchiveDir:    "",
		BackupEnable:  true,
		BackupHour:    3,
		BackupKeep:    3,
		VacuumHour:    4,
		RedactRules:        []string{},
		DiskWarnMB:         500,
		MaintStart:         "00:00",
		MaintEnd:           "06:00",
		SilenceChannel:     "webhook",
		AlertKeepDays:      90,
		ReportKeepDays:     180,
		AIUsageKeepDays:    365,
		AIEnable:      boolPtr(true),
		AITimeoutSec:   90,
		ReportHour:     8,
		PushMinIntervalSec: 5,
	}
}

const minUnprivPort = 1024

// normalizePorts 把非法/特权端口拉回安全范围。
// 应用以包用户（非 root）运行，绑定 514 这类特权端口会直接失败，
// 所以这里统一兜底到 5514，避免用户填 514 后整条采集链路都起不来。
func normalizePorts(c *Config) {
	if c.SyslogPort < minUnprivPort || c.SyslogPort > 65535 {
		c.SyslogPort = 5514
	}
	out := make([]int, 0, len(c.ExtraPorts))
	seen := map[int]bool{c.SyslogPort: true}
	for _, p := range c.ExtraPorts {
		if p < minUnprivPort || p > 65535 || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	c.ExtraPorts = out
}

// authorizedPaths 用户在「应用设置 → 授权目录」里授予的目录（网关注入）。
// 应用以包用户运行，未授权的目录本来也读不到；这里再做一层范围校验，
// 避免把路径当成可信输入（例如 ../../ 或软链穿越到其他目录）。
func authorizedPaths() []string {
	raw := strings.TrimSpace(os.Getenv("TRIM_DATA_ACCESSIBLE_PATHS"))
	if raw == "" {
		return nil
	}
	out := make([]string, 0, 4)
	for _, p := range strings.Split(raw, ":") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, filepath.Clean(p))
		}
	}
	return out
}

// pathAllowed 判断路径是否落在授权目录内（按目录边界判断，不做前缀字符串匹配，
// 避免 /vol1/share 放行 /vol1/share-other）。
func pathAllowed(target string) bool {
	roots := authorizedPaths()
	if len(roots) == 0 {
		return true // 未启用授权机制时不额外限制，交给文件系统权限
	}
	t := filepath.Clean(target)
	for _, r := range roots {
		if t == r || strings.HasPrefix(t, r+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

// staticPrefix 取通配路径里第一段通配符之前的目录部分
func staticPrefix(pattern string) string {
	i := strings.IndexAny(pattern, "*?[")
	if i < 0 {
		return pattern
	}
	p := pattern[:i]
	if j := strings.LastIndex(p, string(os.PathSeparator)); j >= 0 {
		p = p[:j]
	}
	if p == "" {
		p = string(os.PathSeparator)
	}
	return p
}

func boolPtr(b bool) *bool { return &b }

// clampPushInterval 全局最小推送间隔：默认 5 秒，允许 1–600 秒。
func clampPushInterval(v int) int {
	if v <= 0 {
		return 5
	}
	if v > 600 {
		return 600
	}
	return v
}

// aiOn AI 总开关：老配置没有 ai_enable 字段时按开启处理，避免升级后 AI 突然失效
func aiOn(cfg Config) bool {
	return cfg.AIEnable == nil || *cfg.AIEnable
}

// webDirectOn 直连网址访问开关：未配置（老版本配置）按开启处理
func webDirectOn(cfg Config) bool {
	return cfg.WebDirectEnable == nil || *cfg.WebDirectEnable
}

func newToken() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "fnlogs"
	}
	return hex.EncodeToString(b)
}

// normalizeHHMM 规范化 HH:MM（非法值回退到 def）。
func normalizeHHMM(s, def string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return def
	}
	var h, m int
	if n, err := fmt.Sscanf(s, "%d:%d", &h, &m); err != nil || n != 2 || h < 0 || h > 23 || m < 0 || m > 59 {
		return def
	}
	return fmt.Sprintf("%02d:%02d", h, m)
}

// normalizeRegexList 丢弃空行与无法编译的正则。
func normalizeRegexList(list []string) []string {
	out := make([]string, 0, len(list))
	seen := map[string]bool{}
	for _, raw := range list {
		p := strings.TrimSpace(raw)
		if p == "" || seen[p] {
			continue
		}
		if _, err := regexp.Compile(p); err != nil {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

func clampInt(v, lo, hi, def int) int {
	if v < lo || v > hi {
		return def
	}
	return v
}

// normalizeExtendedCfg 规范化第二批/第三批新增配置（loadCfg 与 setCfg 共用）。
func normalizeExtendedCfg(c *Config) {
	if c.RedactRules == nil {
		c.RedactRules = []string{}
	}
	c.RedactRules = normalizeRegexList(c.RedactRules)
	c.SourceRateLimit = clampInt(c.SourceRateLimit, 0, 1000000, 0)
	c.DiskWarnMB = clampInt(c.DiskWarnMB, 0, 10000000, 500)
	c.MaintStart = normalizeHHMM(c.MaintStart, "00:00")
	c.MaintEnd = normalizeHHMM(c.MaintEnd, "06:00")
	if c.AlertMuteUntil < 0 {
		c.AlertMuteUntil = 0
	}
	c.SilenceMinutes = clampInt(c.SilenceMinutes, 0, 10080, 0)
	c.SilenceChannel = strings.TrimSpace(c.SilenceChannel)
	if c.SilenceChannel == "" {
		c.SilenceChannel = "webhook"
	}
	c.SilenceTarget = strings.TrimSpace(c.SilenceTarget)
	c.AlertKeepDays = clampInt(c.AlertKeepDays, 0, 3650, 90)
	c.ReportKeepDays = clampInt(c.ReportKeepDays, 0, 3650, 180)
	c.AIUsageKeepDays = clampInt(c.AIUsageKeepDays, 0, 3650, 365)
	c.ZombieKeepDays = clampInt(c.ZombieKeepDays, 0, 3650, 0)
}

// applyDirectAuthBootstrap 读取安装/升级向导写入的一次性引导文件，
// 把用户设置的直连账密写入配置（随后加密落盘），并删除引导文件。
func applyDirectAuthBootstrap(cfg *Config) {
	p := filepath.Join(etcDir, "direct_auth.bootstrap")
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	_ = os.Remove(p)
	var user, pass string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case strings.HasPrefix(line, "user="):
			user = strings.TrimPrefix(line, "user=")
		case strings.HasPrefix(line, "pass="):
			pass = strings.TrimPrefix(line, "pass=")
		}
	}
	if user != "" {
		cfg.WebUser = normalizeWebUser(user)
	}
	if len(pass) >= 8 && len(pass) <= 128 {
		cfg.WebPass = pass
		cfg.WebPassAuto = false
	}
}

// newWebPass 生成直连访问的随机默认密码（16 位十六进制，避免 Basic Auth 里出现需转义字符）。
func newWebPass() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "fnlogs-" + hex.EncodeToString([]byte(time.Now().Format("150405")))
	}
	return hex.EncodeToString(b)
}

// normalizeWebUser 规范化直连用户名：默认 admin；Basic Auth 用户名不能含冒号/空白/控制字符。
func normalizeWebUser(u string) string {
	u = strings.TrimSpace(u)
	if u == "" || len(u) > 64 {
		return "admin"
	}
	for _, r := range u {
		if r == ':' || r < 0x20 || r == 0x7f || r == ' ' || r == '\t' {
			return "admin"
		}
	}
	return u
}

func resolvePaths() {
	etcDir = os.Getenv("TRIM_PKGETC")
	varDir = os.Getenv("TRIM_PKGVAR")
	destDir = os.Getenv("TRIM_APPDEST")
	name := os.Getenv("TRIM_APPNAME")
	if name == "" {
		name = "fnlogs"
	}
	if etcDir == "" {
		etcDir = "./etc"
	}
	if varDir == "" {
		varDir = "./var"
	}
	if destDir == "" {
		destDir = "."
	}
	cfgFile = filepath.Join(etcDir, "config.json")
	_ = os.MkdirAll(etcDir, 0o755)
	_ = os.MkdirAll(varDir, 0o755)
}

func loadCfg() {
	cfg := defaultCfg()
	if b, err := os.ReadFile(cfgFile); err == nil {
		_ = json.Unmarshal(b, &cfg)
	}
	// 密钥类字段在磁盘上是 enc:v1: 密文；兼容旧明文并在保存时自动加密
	decryptCfgSecrets(&cfg)
	// 安装/升级向导收集的直连账密（一次性引导文件）优先写入
	applyDirectAuthBootstrap(&cfg)
	cfg.WebUser = normalizeWebUser(cfg.WebUser)
	if cfg.WebDirectEnable == nil {
		cfg.WebDirectEnable = boolPtr(true)
	}
	// 直连端口默认必须登录：老配置没设过直连密码时生成随机密码，并标记为待用户设置
	if cfg.WebPass == "" {
		cfg.WebPass = newWebPass()
		cfg.WebPassAuto = true
	}
	if cfg.ExtraPorts == nil {
		cfg.ExtraPorts = []int{}
	}
	if cfg.ReportDevices == nil {
		cfg.ReportDevices = []string{}
	}
	normalizePorts(&cfg)
	if cfg.RetentionDays <= 0 {
		cfg.RetentionDays = 30
	}
	if cfg.IngestToken == "" {
		cfg.IngestToken = newToken()
	}
	// 老版本升级上来的配置可能没有 extra_ports 字段
	if cfg.MergeWindowMin <= 0 {
		cfg.MergeWindowMin = 15
	}
	if cfg.AITimeoutSec <= 0 || cfg.AITimeoutSec > 600 {
		cfg.AITimeoutSec = 90
	}
	if cfg.ReportHour < 0 || cfg.ReportHour > 23 {
		cfg.ReportHour = 8
	}
	cfg.PushMinIntervalSec = clampPushInterval(cfg.PushMinIntervalSec)
	if cfg.IngestAllowIPs == nil {
		cfg.IngestAllowIPs = []string{}
	}
	cfg.IngestAllowIPs = normalizeIPList(cfg.IngestAllowIPs)
	cfg.BackupHour = clampBackupHour(cfg.BackupHour)
	cfg.BackupKeep = clampBackupKeep(cfg.BackupKeep)
	cfg.VacuumHour = clampInt(cfg.VacuumHour, 0, 23, 4)
	normalizeExtendedCfg(&cfg)
	cfgMu.Lock()
	curCfg = cfg
	cfgMu.Unlock()
	saveCfg()
}

func getCfg() Config {
	cfgMu.RLock()
	defer cfgMu.RUnlock()
	return curCfg
}

func setCfg(c Config) error {
	normalizePorts(&c)
	c.WebUser = normalizeWebUser(c.WebUser)
	if c.WebDirectEnable == nil {
		c.WebDirectEnable = boolPtr(true)
	}
	if c.WebPass == "" {
		c.WebPass = newWebPass()
		c.WebPassAuto = true
	}
	if c.RetentionDays <= 0 {
		c.RetentionDays = 30
	}
	if c.MaxDBMB <= 0 {
		c.MaxDBMB = 8192
	}
	if c.IngestToken == "" {
		c.IngestToken = newToken()
	}
	if c.AITimeoutSec <= 0 || c.AITimeoutSec > 600 {
		c.AITimeoutSec = 90
	}
	if c.ReportHour < 0 || c.ReportHour > 23 {
		c.ReportHour = 8
	}
	c.PushMinIntervalSec = clampPushInterval(c.PushMinIntervalSec)
	if c.IngestAllowIPs == nil {
		c.IngestAllowIPs = []string{}
	}
	c.IngestAllowIPs = normalizeIPList(c.IngestAllowIPs)
	c.BackupHour = clampBackupHour(c.BackupHour)
	c.BackupKeep = clampBackupKeep(c.BackupKeep)
	c.BackupDir = strings.TrimSpace(c.BackupDir)
	c.VacuumHour = clampInt(c.VacuumHour, 0, 23, 4)
	normalizeExtendedCfg(&c)
	// 去重、去非法端口
	seen := map[int]bool{c.SyslogPort: true}
	ports := make([]int, 0, len(c.ExtraPorts))
	for _, p := range c.ExtraPorts {
		if p > 0 && p < 65536 && !seen[p] {
			seen[p] = true
			ports = append(ports, p)
		}
	}
	c.ExtraPorts = ports
	if c.TailPaths == nil {
		c.TailPaths = []string{}
	}
	c.FnSyslogPath = strings.TrimSpace(c.FnSyslogPath)
	if c.ReportDevices == nil {
		c.ReportDevices = []string{}
	}
	rmKeys := map[string]bool{}
	rmOut := make([]string, 0, len(c.ReportDevices))
	for _, k := range c.ReportDevices {
		if k = strings.TrimSpace(k); k != "" && !rmKeys[k] {
			rmKeys[k] = true
			rmOut = append(rmOut, k)
		}
	}
	c.ReportDevices = rmOut
	for i := range c.TailPaths {
		c.TailPaths[i] = strings.TrimSpace(c.TailPaths[i])
	}

	cfgMu.Lock()
	curCfg = c
	cfgMu.Unlock()
	return saveCfg()
}

func saveCfg() error {
	cfgMu.RLock()
	// 敏感项加密后再落盘（内存中的 curCfg 保持明文供程序使用）
	b, err := json.MarshalIndent(encryptCfgSecrets(curCfg), "", "  ")
	cfgMu.RUnlock()
	if err != nil {
		return err
	}
	tmp := cfgFile + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, cfgFile)
}

func dbPath() string { return filepath.Join(varDir, "logs.db") }
