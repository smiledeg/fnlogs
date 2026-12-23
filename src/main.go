// fnlogs —— 飞牛 fnOS 原生设备日志中心
//
// 一条进程同时是：syslog 收集器（UDP/TCP 514）、HTTP 写入端点、日志文件 tail、
// SQLite 落盘与全文检索服务、告警引擎、Web 管理界面。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// gwPrefix 与 app/ui/config 里的 gatewayPrefix 保持一致
const gwPrefix = "/app/fnlogs"

func main() {
	var (
		port    = flag.Int("port", 8622, "Web 监听端口")
		bind    = flag.String("bind", "0.0.0.0", "监听地址")
		socket  = flag.String("socket", "", "统一网关 Unix Socket 路径（留空不启用）")
		logPath = flag.String("log", "", "运行日志文件")
		showVer = flag.Bool("version", false, "打印版本后退出")
	)
	flag.Parse()

	if *showVer {
		fmt.Printf("fnlogs %s\n", appVersion)
		return
	}

	resolvePaths()
	loadCfg()

	if *logPath != "" {
		f, err := os.OpenFile(*logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err == nil {
			defer f.Close()
			log.SetOutput(f)
		}
	}
	log.SetFlags(log.LstdFlags)

	log.Printf("fnlogs %s 启动，数据目录 %s", appVersion, varDir)

	store, err := OpenStore(dbPath())
	if err != nil {
		log.Fatalf("打开数据库失败: %v", err)
	}

	hub := NewHub()
	ing := NewIngestor(store, hub)
	fnSys := newFnSyslogSyncer(store)
	ae := NewAlertEngine(store)
	store.SetOnInsert(ae.onInsert)
	app := &App{store: store, hub: hub, ing: ing, fnSys: fnSys, webV6: &webIPv6{port: *port}, alert: ae}
	ing.Apply(getCfg())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ae.Start(ctx)
	go retentionLoop(ctx, store)
	go archiveLoop(ctx, store)
	go reportLoop(ctx, store)
	go fnSyslogLoop(ctx, fnSys)

	// 设备身份维护：采 MAC、合并「换 IP 的同一台设备」
	workerStop := make(chan struct{})
	store.startDeviceWorker(workerStop)
	defer close(workerStop)

	srv := &http.Server{
		Handler:           app.Routes(),
		ConnContext:       connContext,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	// 端口直连：局域网设备可以直接打开，也可作为 HTTP 写入端点。
	// 默认只用 tcp4 监听 0.0.0.0，避免 Go 在 Linux 上把 "0.0.0.0" 变成 [::] 双栈监听而暴露公网 IPv6。
	tcpAddr := net.JoinHostPort(*bind, strconv.Itoa(*port))
	webNet := "tcp4"
	if strings.Contains(*bind, ":") {
		webNet = "tcp6" // 显式指定 IPv6 字面量地址时才按 IPv6 监听
	}
	tcpLn, err := net.Listen(webNet, tcpAddr)
	if err != nil {
		log.Fatalf("监听 %s (%s) 失败: %v", tcpAddr, webNet, err)
	}
	log.Printf("Web 界面 http://%s", tcpAddr)
	go func() {
		if err := srv.Serve(tcpLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("HTTP 服务退出: %v", err)
		}
	}()
	// 可选的 IPv6 Web 监听：仅在用户主动开启 listen_ipv6 时额外监听 [::]:port（默认关闭）
	app.webV6.srv = srv
	app.webV6.Apply(getCfg().ListenIPv6)

	// 统一网关：飞牛桌面是 HTTPS，iframe 直连 http 端口会被混合内容策略拦掉
	if *socket != "" {
		if err := os.MkdirAll(filepath.Dir(*socket), 0o755); err != nil {
			log.Printf("创建 socket 目录失败: %v", err)
		}
		_ = os.Remove(*socket)
		unixLn, err := net.Listen("unix", *socket)
		if err != nil {
			log.Printf("监听 unix socket 失败: %v", err)
		} else {
			_ = os.Chmod(*socket, 0o666)
			log.Printf("统一网关 socket %s", *socket)
			go func() {
				if err := srv.Serve(unixLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
					log.Printf("网关服务退出: %v", err)
				}
			}()
		}
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	log.Printf("收到退出信号")
	cancel()
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer shutCancel()
	_ = srv.Shutdown(shutCtx)
	if *socket != "" {
		_ = os.Remove(*socket)
	}
	if err := store.Close(); err != nil {
		log.Printf("关闭数据库: %v", err)
	}
	log.Printf("已退出")
}

// webIPv6 管理可选的 IPv6 Web 监听：默认不创建任何 IPv6 socket；
// 用户开启 listen_ipv6 后额外监听 [::]:port（IPv6 only，IPv4 仍由原 tcp4 监听服务）。
type webIPv6 struct {
	mu   sync.Mutex
	srv  *http.Server
	port int
	ln   net.Listener
}

// Apply 按开关启动或关闭 IPv6 Web 监听（可在设置保存后热切换）。
func (w *webIPv6) Apply(on bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if on == (w.ln != nil) {
		return
	}
	if !on {
		_ = w.ln.Close()
		w.ln = nil
		log.Printf("IPv6 Web 监听已关闭")
		return
	}
	addr := net.JoinHostPort("::", strconv.Itoa(w.port))
	ln, err := net.Listen("tcp6", addr)
	if err != nil {
		log.Printf("IPv6 Web 监听 %s 失败: %v", addr, err)
		return
	}
	w.ln = ln
	log.Printf("IPv6 Web 监听 [%s]（已主动开启，注意防火墙限制来源）", addr)
	go func(l net.Listener) {
		if err := w.srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
			log.Printf("IPv6 HTTP 服务退出: %v", err)
		}
	}(ln)
}

// archiveLoop 每 10 分钟检查一次归档条件（容量或时间任一满足就搬老日志）。
func archiveLoop(ctx context.Context, s *Store) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			cfg := getCfg()
			if !cfg.ArchiveEnable {
				continue
			}
			if need, _ := s.ArchiveNeeded(cfg, time.Now()); !need {
				continue
			}
			res, err := s.ArchiveRun(cfg, time.Now(), false)
			if err != nil {
				log.Printf("自动归档失败: %v", err)
			} else if res.Ran {
				log.Printf("自动归档 %d 条 → %s", res.Rows, res.File)
			}
		}
	}
}

// retentionLoop 每 10 分钟按「保留天数 + 容量上限」裁剪一次。
func retentionLoop(ctx context.Context, s *Store) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			cfg := getCfg()
			n, err := s.EnforceRetention(cfg.RetentionDays, cfg.MaxDBMB)
			if err != nil {
				log.Printf("保留策略执行失败: %v", err)
			} else if n > 0 {
				log.Printf("保留策略清理 %d 条旧日志", n)
			}
			// WAL 兜底回收：正常写入时 auto-checkpoint 不会截断文件，
			// 长时间运行（尤其做过 VACUUM）会停在高水位，这里定期截断。
			if w := s.WALSizeMB(); w > 128 {
				s.checkpointWAL()
				log.Printf("WAL 已截断（此前 %.0f MB）", w)
			}
		}
	}
}
