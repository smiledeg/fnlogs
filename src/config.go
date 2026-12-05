package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const appVersion = "1.1.5"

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

	// 文件采集（外部设备导出的日志文件 / 共享目录）
	TailPaths     []string `json:"tail_paths"`
	TailSyslogFmt bool     `json:"tail_syslog_format"`

	// 保留策略
	RetentionDays int `json:"retention_days"`
	MaxDBMB       int `json:"max_db_mb"`

	// 其它
	ReverseDNS bool   `json:"reverse_dns"`

	// 设备归并：同一台设备换 IP（DHCP）后自动识别为同一台
	AutoMerge      bool `json:"auto_merge"`
	MergeWindowMin int  `json:"merge_window_min"`
	WebPass    string `json:"web_password"`
	Theme      string `json:"theme"`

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
		SyslogPort:    514,
		ExtraPorts:    []int{5514},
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
		Theme:         "auto",
	}
}

func newToken() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "fnlogs"
	}
	return hex.EncodeToString(b)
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
	if cfg.SyslogPort == 0 {
		cfg.SyslogPort = 514
	}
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
	if cfg.ExtraPorts == nil {
		cfg.ExtraPorts = []int{}
	}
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
	if c.SyslogPort <= 0 || c.SyslogPort > 65535 {
		c.SyslogPort = 514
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
	b, err := json.MarshalIndent(curCfg, "", "  ")
	cfgMu.RUnlock()
	if err != nil {
		return err
	}
	tmp := cfgFile + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, cfgFile)
}

func dbPath() string { return filepath.Join(varDir, "logs.db") }
