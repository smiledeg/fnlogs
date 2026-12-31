package main

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type App struct {
	store *Store
	hub   *Hub
	ing   *Ingestor
	fnSys    *FnSyslogSyncer
	webV6    *webIPv6
	webDirect *webDirect
	alert    *AlertEngine
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": msg})
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func atoi64(s string) int64 {
	if v, err := strconv.ParseInt(s, 10, 64); err == nil {
		return v
	}
	return 0
}

func (a *App) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/overview", a.handleOverview)
	mux.HandleFunc("GET /api/logs", a.handleLogs)
	mux.HandleFunc("GET /api/logs/since", a.handleSince)
	mux.HandleFunc("GET /api/logs/context", a.handleLogsContext)
	mux.HandleFunc("GET /api/logs/groups", a.handleLogsGroups)
	mux.HandleFunc("GET /api/logs/export", a.handleExport)
	mux.HandleFunc("GET /api/tail", a.handleTail)
	mux.HandleFunc("GET /api/devices", a.handleDevices)
	mux.HandleFunc("POST /api/devices", a.handleDeviceUpdate)
	mux.HandleFunc("DELETE /api/devices", a.handleDeviceDelete)
	mux.HandleFunc("GET /api/rules", a.handleRules)
	mux.HandleFunc("POST /api/rules", a.handleRuleSave)
	mux.HandleFunc("DELETE /api/rules", a.handleRuleDelete)
	mux.HandleFunc("POST /api/rules/test", a.handleRuleTest)
	mux.HandleFunc("GET /api/alerts", a.handleAlerts)
	mux.HandleFunc("DELETE /api/alerts", a.handleAlertsClear)
	mux.HandleFunc("GET /api/config", a.handleConfigGet)
	mux.HandleFunc("POST /api/config", a.handleConfigSave)
	mux.HandleFunc("POST /api/config/token", a.handleTokenReset)
	mux.HandleFunc("GET /api/status", a.handleStatus)
	mux.HandleFunc("POST /api/maintenance", a.handleMaintenance)
	mux.HandleFunc("GET /api/archive", a.handleArchiveList)
	mux.HandleFunc("POST /api/archive", a.handleArchiveAction)
	mux.HandleFunc("GET /api/archive/file", a.handleArchiveDownload)
	mux.HandleFunc("GET /api/archive/search", a.handleArchiveSearch)
	mux.HandleFunc("GET /api/backup", a.handleBackupList)
	mux.HandleFunc("POST /api/backup", a.handleBackupAction)
	mux.HandleFunc("GET /api/backup/file", a.handleBackupDownload)
	mux.HandleFunc("POST /api/ai/test", a.handleAITest)
	mux.HandleFunc("POST /api/ai/models", a.handleAIModels)
	mux.HandleFunc("GET /api/fnos-syslog", a.handleFnSyslogStatus)
	mux.HandleFunc("POST /api/fnos-syslog", a.handleFnSyslogAction)
	mux.HandleFunc("GET /api/ai/usage", a.handleAIUsage)
	mux.HandleFunc("POST /api/ai/usage", a.handleAIUsageAction)
	mux.HandleFunc("POST /api/ai/analyze", a.handleAIAnalyze)
	mux.HandleFunc("POST /api/ai/chat", a.handleAIChat)
	mux.HandleFunc("GET /api/reports", a.handleReports)
	mux.HandleFunc("POST /api/reports", a.handleReportAction)
	mux.HandleFunc("GET /api/ingest", a.ing.HandleHTTPIngest)
	mux.HandleFunc("POST /api/ingest", a.ing.HandleHTTPIngest)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"ok": true, "version": appVersion})
	})
	mux.HandleFunc("/", handleStatic)

	// 统一网关：/app/fnlogs/* 转发到本地服务，需要剥掉前缀；同时保留直连端口访问
	root := http.NewServeMux()
	root.Handle(gwPrefix+"/", http.StripPrefix(gwPrefix, mux))
	root.HandleFunc(gwPrefix, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, gwPrefix+"/", http.StatusMovedPermanently)
	})
	root.Handle("/", mux)
	return a.withAuth(root)
}

// connKindKey 在连接级上下文里标记请求是否来自统一网关的 Unix Socket。
type connKindKey struct{}

// connContext 由 http.Server.ConnContext 调用：Unix Socket（飞牛统一网关）标记为 true，
// 直连 TCP（8622，可能被端口映射/反代暴露）标记为 false。
func connContext(ctx context.Context, c net.Conn) context.Context {
	unix := false
	if c != nil && c.LocalAddr() != nil {
		unix = c.LocalAddr().Network() == "unix"
	}
	return context.WithValue(ctx, connKindKey{}, unix)
}

func viaGatewayConn(r *http.Request) bool {
	v, _ := r.Context().Value(connKindKey{}).(bool)
	return v
}

func isAPIPath(p string) bool {
	return strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, gwPrefix+"/api/")
}

func isIngestPath(p string) bool {
	switch p {
	case "/api/ingest", "/api/ingest/", gwPrefix + "/api/ingest", gwPrefix + "/api/ingest/":
		return true
	}
	return false
}

// directAuthorized 校验直连请求的 HTTP Basic 账密（用户名 + 直连访问密码）。
func directAuthorized(r *http.Request, cfg Config) bool {
	if cfg.WebPass == "" || cfg.WebUser == "" {
		return false
	}
	u, p, ok := r.BasicAuth()
	if !ok {
		return false
	}
	uOK := subtle.ConstantTimeCompare([]byte(u), []byte(cfg.WebUser)) == 1
	pOK := subtle.ConstantTimeCompare([]byte(p), []byte(cfg.WebPass)) == 1
	return uOK && pOK
}

// withAuth：
//   - 统一网关（Unix Socket）请求由 fnOS 完成登录校验并注入 X-Trim-* 头，直接信任；
//   - 直连 TCP 请求不信任任何 X-Trim-* 头（可被伪造），除自带 Token 校验的 /api/ingest 外，
//     管理、日志查询/导出与页面一律要求 HTTP Basic 账密（用户名 + 直连访问密码）。
func (a *App) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg := getCfg()
		if !viaGatewayConn(r) {
			if !webDirectOn(cfg) {
				if isAPIPath(r.URL.Path) {
					fail(w, http.StatusServiceUnavailable, "直连网址访问已关闭，请通过飞牛桌面统一网关访问")
				} else {
					http.Error(w, "直连网址访问已关闭，请通过飞牛桌面统一网关访问", http.StatusServiceUnavailable)
				}
				return
			}
			if !isIngestPath(r.URL.Path) && !directAuthorized(r, cfg) {
				w.Header().Set("WWW-Authenticate", `Basic realm="fnlogs", charset="UTF-8"`)
				if isAPIPath(r.URL.Path) {
					fail(w, http.StatusUnauthorized, "需要登录：请使用直连用户名与访问密码（Basic Auth）")
				} else {
					http.Error(w, "需要登录", http.StatusUnauthorized)
				}
				return
			}
		}
		// 写操作只允许管理员（仅网关转发时存在可信的 X-Trim-Isadmin；直连 Basic 账密本身即管理员）
		if viaGatewayConn(r) && r.Method != http.MethodGet && r.Header.Get("X-Trim-Userid") != "" &&
			r.Header.Get("X-Trim-Isadmin") == "false" && isAPIPath(r.URL.Path) {
			fail(w, http.StatusForbidden, "只有管理员可以修改配置")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func parseFilter(r *http.Request) Filter {
	q := r.URL.Query()
	f := Filter{
		Limit:  atoiDef(q.Get("limit"), 100),
		Offset: atoiDef(q.Get("offset"), 0),
		Q:      strings.TrimSpace(q.Get("q")),
		Regex:  q.Get("regex") == "1",
	}
	f.From = atoi64(q.Get("from"))
	f.To = atoi64(q.Get("to"))
	if f.From == 0 {
		switch q.Get("range") {
		case "15m":
			f.From = time.Now().Add(-15 * time.Minute).UnixMilli()
		case "1h":
			f.From = time.Now().Add(-time.Hour).UnixMilli()
		case "6h":
			f.From = time.Now().Add(-6 * time.Hour).UnixMilli()
		case "24h":
			f.From = time.Now().Add(-24 * time.Hour).UnixMilli()
		case "7d":
			f.From = time.Now().AddDate(0, 0, -7).UnixMilli()
		case "30d":
			f.From = time.Now().AddDate(0, 0, -30).UnixMilli()
		}
	}
	for _, d := range q["dev"] {
		for _, one := range strings.Split(d, ",") {
			if one = strings.TrimSpace(one); one != "" {
				h, ip := parseDeviceKey(one)
				f.Devs = append(f.Devs, DevRef{Host: h, IP: ip})
			}
		}
	}
	for _, h := range q["host"] {
		for _, one := range strings.Split(h, ",") {
			if one = strings.TrimSpace(one); one != "" {
				f.Hosts = append(f.Hosts, one)
			}
		}
	}
	for _, s := range q["sev"] {
		for _, one := range strings.Split(s, ",") {
			if one = strings.TrimSpace(one); one != "" {
				if v, err := strconv.Atoi(one); err == nil {
					f.Severities = append(f.Severities, v)
				}
			}
		}
	}
	return f
}

func (a *App) handleOverview(w http.ResponseWriter, r *http.Request) {
	o, err := a.store.Overview()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	// 合并各来源限速丢弃计数（「谁在刷屏」：高流量 + 被限速丢弃）
	if a.ing != nil {
		byKey := map[string]int{}
		for i, sc := range o.TopSources {
			k := sc.Host + "|" + sc.IP
			byKey[k] = i
		}
		for _, st := range a.ing.SourceDrops() {
			if st.Dropped == 0 {
				continue
			}
			host, ip := st.Source, ""
			if i := strings.IndexByte(st.Source, '|'); i >= 0 {
				host, ip = st.Source[:i], st.Source[i+1:]
			}
			k := host + "|" + ip
			if i, ok := byKey[k]; ok {
				o.TopSources[i].Dropped = st.Dropped
			} else {
				o.TopSources = append(o.TopSources, SourceCount{Host: host, IP: ip, Dropped: st.Dropped})
				byKey[k] = len(o.TopSources) - 1
			}
		}
		sort.SliceStable(o.TopSources, func(i, j int) bool {
			a1, a2 := o.TopSources[i], o.TopSources[j]
			return a1.N+a1.Dropped > a2.N+a2.Dropped
		})
		if len(o.TopSources) > 10 {
			o.TopSources = o.TopSources[:10]
		}
	}
	writeJSON(w, o)
}

// handleLogsContext 返回某条日志前后 ±window 秒的上下文日志（检索体验）
func (a *App) handleLogsContext(w http.ResponseWriter, r *http.Request) {
	id := atoi64(r.URL.Query().Get("id"))
	if id <= 0 {
		fail(w, 400, "缺少日志 id")
		return
	}
	win := atoiDef(r.URL.Query().Get("window"), 30)
	logs, err := a.store.ContextAround(id, win)
	if err != nil {
		fail(w, 404, "日志不存在或已被清理")
		return
	}
	writeJSON(w, map[string]any{"ok": true, "id": id, "window": win, "logs": logs})
}

// handleLogsGroups 按当前筛选条件返回 app / facility 分组计数（检索体验）
func (a *App) handleLogsGroups(w http.ResponseWriter, r *http.Request) {
	f := parseFilter(r)
	f.Limit = 0
	g, err := a.store.GroupCounts(f)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, g)
}

func (a *App) handleLogs(w http.ResponseWriter, r *http.Request) {
	f := parseFilter(r)
	rows, hasMore, err := a.store.Search(f)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"logs": rows, "has_more": hasMore, "count": len(rows)})
}

func (a *App) handleSince(w http.ResponseWriter, r *http.Request) {
	f := parseFilter(r)
	rows, err := a.store.Since(atoi64(r.URL.Query().Get("id")), f, atoiDef(r.URL.Query().Get("limit"), 200))
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"logs": rows, "count": len(rows)})
}

// ---------- 导出（不限条数，流式写出） ----------

func exportStamp(ms int64) string {
	if ms <= 0 {
		return "全部时间"
	}
	return time.UnixMilli(ms).Format("20060102-1504")
}

var nameReplacer = strings.NewReplacer(
	"\\", "-", "/", "-", ":", "-", "*", "-", "?", "-",
	"\"", "-", "<", "-", ">", "-", "|", "-", " ", "-", "\t", "-",
)

func sanitizeName(s string) string {
	s = nameReplacer.Replace(s)
	s = strings.Trim(s, ".-_")
	if s == "" {
		s = "logs"
	}
	if len([]rune(s)) > 120 {
		s = string([]rune(s)[:120])
	}
	return s
}

// uniqueNames 给同名设备加 IP 后缀，避免压缩包里重名
func uniqueNames(devs []Device) []string {
	count := map[string]int{}
	for _, d := range devs {
		count[d.Host]++
	}
	out := make([]string, len(devs))
	for i, d := range devs {
		base := d.Alias
		if base == "" {
			base = d.Host
		}
		if count[d.Host] > 1 && d.IP != "" {
			base = base + "-" + d.IP
		}
		out[i] = sanitizeName(base)
	}
	return out
}

// buildName 生成「显示名 + ASCII 兜底名」：中文名给现代浏览器，slug 给老客户端
func buildName(label, slug string, from, to int64, ext string) (string, string) {
	stamp := exportStamp(from) + "_" + exportStamp(to)
	name := sanitizeName(label+"_"+stamp) + "." + ext
	if slug == "" {
		slug = "logs"
	}
	return name, sanitizeASCII(slug+"_"+stamp) + "." + ext
}

func setDownloadHeader(w http.ResponseWriter, name, format string) {
	setDownloadHeader2(w, name, sanitizeASCII(name), format)
}

func setDownloadHeader2(w http.ResponseWriter, name, ascii, format string) {
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`,
		ascii, url.PathEscape(name)))
	w.Header().Set("X-Export-Name", url.PathEscape(name))
	switch format {
	case "json":
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	case "txt":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	case "zip":
		w.Header().Set("Content-Type", "application/zip")
	default:
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	}
	w.Header().Set("Cache-Control", "no-store")
}

// sanitizeASCII 生成纯 ASCII 兜底文件名（老浏览器用）
func sanitizeASCII(s string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_'
		if ok {
			b.WriteRune(r)
			prevDash = false
			continue
		}
		if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "-._")
	if out == "" {
		return "logs"
	}
	return out
}

// writeBody 把匹配的日志流式写成 csv / txt / json，不设条数上限
func (a *App) writeBody(out io.Writer, format string, f Filter, re *regexp.Regexp, red *exportRedactor) (int64, error) {
	prep := func(e Entry) Entry {
		if red != nil {
			return red.entry(e)
		}
		return e
	}
	switch format {
	case "json":
		if _, err := io.WriteString(out, "["); err != nil {
			return 0, err
		}
		first := true
		var n int64
		err := a.store.StreamRows(f, re, func(e Entry) error {
			e = prep(e)
			if !first {
				if _, err := io.WriteString(out, ","); err != nil {
					return err
				}
			}
			first = false
			n++
			b, err := json.Marshal(map[string]any{
				"time": e.TS.Format("2006-01-02 15:04:05.000"),
				"host": e.Host, "ip": e.IP, "app": e.App,
				"severity": sevName(e.Severity), "facility": facName(e.Facility),
				"proto": e.Proto, "msg": e.Msg,
			})
			if err != nil {
				return nil
			}
			_, err = out.Write(b)
			return err
		})
		if err != nil {
			return n, err
		}
		_, err = io.WriteString(out, "]")
		return n, err

	case "txt":
		bw := bufio.NewWriterSize(out, 128*1024)
		var n int64
		err := a.store.StreamRows(f, re, func(e Entry) error {
			e = prep(e)
			n++
			_, err := fmt.Fprintf(bw, "%s %s %s: %s\n",
				e.TS.Format("2006-01-02 15:04:05.000"), e.Host, e.App, e.Msg)
			return err
		})
		if err != nil {
			return n, err
		}
		return n, bw.Flush()

	default: // csv
		if _, err := out.Write([]byte("\xEF\xBB\xBF")); err != nil { // Excel 中文不乱码
			return 0, err
		}
		cw := csv.NewWriter(out)
		_ = cw.Write([]string{"时间", "设备", "IP", "程序", "级别", "设施", "通道", "内容"})
		var n int64
		err := a.store.StreamRows(f, re, func(e Entry) error {
			e = prep(e)
			n++
			return cw.Write([]string{
				e.TS.Format("2006-01-02 15:04:05.000"),
				e.Host, e.IP, e.App, sevName(e.Severity), facName(e.Facility), e.Proto, e.Msg,
			})
		})
		cw.Flush()
		if err != nil {
			return n, err
		}
		return n, cw.Error()
	}
}

func (a *App) handleExport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	format := strings.ToLower(strings.TrimSpace(q.Get("format")))
	if format == "" {
		format = "csv"
	}
	ext, ok := map[string]string{"csv": "csv", "txt": "log", "json": "json"}[format]
	if !ok {
		format, ext = "csv", "csv"
	}
	f := parseFilter(r)
	redactLevel := atoiDef(q.Get("redact"), 0)
	if redactLevel < 0 {
		redactLevel = 0
	}
	if redactLevel > redactMaxLevel {
		redactLevel = redactMaxLevel
	}
	var redactor *exportRedactor
	if redactLevel > 0 {
		redactor = newExportRedactor(redactLevel, getCfg().RedactRules)
		if hosts, err := a.store.KnownHosts(); err == nil {
			for _, d := range hosts {
				redactor.register(d.Host, d.IP)
			}
		}
	}

	var re *regexp.Regexp
	if f.Regex && f.Q != "" {
		re, _ = compileRegex(f.Q)
	}

	// 文件名里的时间范围：没指定就用数据里实际的最早/最晚
	from, to := f.From, f.To
	if from == 0 || to == 0 {
		mn, mx := a.store.QueryRange(f)
		if from == 0 {
			from = mn
		}
		if to == 0 {
			to = mx
		}
	}
	if to == 0 {
		to = time.Now().UnixMilli()
	}

	// 拆包策略（服务端兜底，避免前端旧缓存/漏传参数时导出成一个大文件）：
	//   split=1 → 拆包；split=0 → 单个文件；没传 → 没指定设备且设备≥2 台就拆包
	split := false
	switch q.Get("split") {
	case "1":
		split = true
	case "0":
		split = false
	default:
		split = len(f.Devs) == 0 && a.store.CountDevices(f) >= 2
	}
	if split {
		a.exportZip(w, r, f, format, ext, from, to, re, redactor)
		return
	}

	label, slug := "全部设备", "all-devices"
	if len(f.Devs) == 1 {
		label = a.store.DeviceLabel(f.Devs[0].Host)
		slug = f.Devs[0].Host
		if f.Devs[0].IP != "" {
			label = label + "-" + f.Devs[0].IP
			slug = slug + "-" + f.Devs[0].IP
		}
	}
	if redactLevel > 0 {
		label += "-已脱敏"
		slug += "-redacted"
	}
	name, ascii := buildName(label, slug, from, to, ext)
	setDownloadHeader2(w, name, ascii, format)
	if _, err := a.writeBody(w, format, f, re, redactor); err != nil {
		log.Printf("导出中断: %v", err)
	}
}

// exportZip 按设备拆成多个文件打进一个 zip
func (a *App) exportZip(w http.ResponseWriter, r *http.Request, f Filter, format, ext string, from, to int64, re *regexp.Regexp, redactor *exportRedactor) {
	devs, err := a.store.Devices()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if len(f.Devs) > 0 {
		want := map[string]bool{}
		for _, d := range f.Devs {
			want[deviceKey(d.Host, d.IP)] = true
		}
		var keep []Device
		for _, d := range devs {
			if want[d.Key] {
				keep = append(keep, d)
			}
		}
		devs = keep
	}
	if len(devs) == 0 {
		fail(w, 404, "没有匹配的设备")
		return
	}

	names := uniqueNames(devs)
	// 强脱敏（>=3）：ZIP 内文件名也用设备别名，避免真实主机名从文件名泄露
	if redactor != nil && redactor.level >= 3 {
		for i := range devs {
			a := redactor.register(devs[i].Host, devs[i].IP)
			if a != "" {
				names[i] = strings.Trim(a, "[]")
			} else {
				names[i] = "设备"
			}
		}
	}
	zipLabel, zipSlug := "全部设备", "all-devices"
	if redactor != nil {
		zipLabel += "-已脱敏"
		zipSlug += "-redacted"
	}
	zipName, zipAscii := buildName(zipLabel, zipSlug, from, to, "zip")
	setDownloadHeader2(w, zipName, zipAscii, "zip")

	zw := zip.NewWriter(w)
	defer zw.Close()

	type manifestRow struct {
		name, host, ip, mac string
		from, to, n         int64
	}
	var manifest []manifestRow

	for i, d := range devs {
		ff := f
		ff.Devs = []DevRef{{Host: d.Host, IP: d.IP}}
		mn, mx := a.store.QueryRange(ff)
		if mn == 0 && mx == 0 {
			continue // 该时间范围内没有日志
		}
		entry, err := zw.Create(names[i] + "_" + exportStamp(mn) + "_" + exportStamp(mx) + "." + ext)
		if err != nil {
			continue
		}
		cnt, err := a.writeBody(entry, format, ff, re, redactor)
		if err != nil {
			log.Printf("导出 %s 中断: %v", names[i], err)
		}
		mHost, mIP := d.Host, d.IP
		mMAC := d.MAC
		if redactor != nil && redactor.level >= 3 {
			// 强制注册一次，保证清单里的别名与日志文件里的别名一致
			mHost = redactor.register(d.Host, d.IP)
			if mHost == "" {
				mHost = redactMask
			}
			mIP = redactMask
			if mMAC != "" {
				mMAC = redactMask
			}
		}
		manifest = append(manifest, manifestRow{
			name: names[i] + "_" + exportStamp(mn) + "_" + exportStamp(mx) + "." + ext,
			host: mHost, ip: mIP, mac: mMAC, from: mn, to: mx, n: cnt,
		})
	}

	if mf, err := zw.Create("_清单.csv"); err == nil {
		// 写入 UTF-8 BOM：否则 WPS/Excel 打开清单会把中文表头与文件名识别成乱码
		_, _ = mf.Write([]byte{0xEF, 0xBB, 0xBF})
		mw := csv.NewWriter(mf)
		_ = mw.Write([]string{"文件名", "设备", "IP", "MAC", "起", "止", "本次导出条数"})
		var total int64
		for _, m := range manifest {
			total += m.n
			_ = mw.Write([]string{m.name, m.host, m.ip, m.mac, stampOrDash(m.from), stampOrDash(m.to), fmt.Sprint(m.n)})
		}
		_ = mw.Write([]string{"合计", "", "", "", "", "", fmt.Sprint(total)})
		mw.Flush()
	}
}

func stampOrDash(ms int64) string {
	if ms <= 0 {
		return "-"
	}
	return time.UnixMilli(ms).Format("2006-01-02 15:04:05")
}

func (a *App) handleTail(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		fail(w, 500, "不支持流式输出")
		return
	}
	f := parseFilter(r)
	re, _ := compileRegex(f.Q)
	match := func(e Entry) bool {
		if len(f.Hosts) > 0 {
			hit := false
			for _, h := range f.Hosts {
				if e.Host == h || e.IP == h {
					hit = true
					break
				}
			}
			if !hit {
				return false
			}
		}
		if len(f.Severities) > 0 {
			hit := false
			for _, s := range f.Severities {
				if e.Severity == s {
					hit = true
					break
				}
			}
			if !hit {
				return false
			}
		}
		if f.Q != "" {
			if f.Regex {
				if re == nil || !re.MatchString(e.Msg) {
					return false
				}
			} else {
				low := strings.ToLower(e.Msg)
				for _, t := range splitTerms(f.Q) {
					if !strings.Contains(low, strings.ToLower(t)) {
						return false
					}
				}
			}
		}
		return true
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	_, _ = w.Write([]byte(": connected\n\n"))
	flusher.Flush()

	id, ch := a.hub.Subscribe(match)
	defer a.hub.Unsubscribe(id)
	hb := time.NewTicker(15 * time.Second)
	defer hb.Stop()
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				return
			}
			b, err := json.Marshal(e)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
				return
			}
			flusher.Flush()
		case <-hb.C:
			if _, err := w.Write([]byte(": ping\n\n")); err != nil {
				return
			}
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}

// validDeviceIcon：'' 自动；builtin:<id> 内置；data:image/... 上传（限制体积，避免把大图塞进数据库）。
func validDeviceIcon(s string) bool {
	if s == "" {
		return true
	}
	if strings.HasPrefix(s, "builtin:") {
		id := strings.TrimPrefix(s, "builtin:")
		if len(id) == 0 || len(id) > 24 {
			return false
		}
		for _, c := range id {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
				return false
			}
		}
		return true
	}
	if strings.HasPrefix(s, "data:image/png;base64,") || strings.HasPrefix(s, "data:image/jpeg;base64,") ||
		strings.HasPrefix(s, "data:image/webp;base64,") || strings.HasPrefix(s, "data:image/gif;base64,") {
		return len(s) <= 280000
	}
	return false
}

func (a *App) handleDevices(w http.ResponseWriter, r *http.Request) {
	devs, err := a.store.Devices()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"devices": devs})
}

func (a *App) handleDeviceUpdate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key   string  `json:"key"`
		Host  string  `json:"host"`
		IP    string  `json:"ip"`
		Alias string  `json:"alias"`
		Note  string  `json:"note"`
		Icon       *string `json:"icon"`        // nil = 不修改图标；'' = 恢复自动；builtin:<id> 或 data:image/...
		Muted      bool    `json:"muted"`
		SilenceMin *int    `json:"silence_min"` // nil = 不修改；0=用全局；>0=自定义分钟；<0=不告警
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, 400, "参数错误")
		return
	}
	host, ip := body.Host, body.IP
	if body.Key != "" {
		h, i, ok := a.store.ResolveDeviceKey(body.Key)
		if !ok {
			fail(w, 404, "设备不存在或已被删除，请刷新设备列表后重试")
			return
		}
		host, ip = h, i
	}
	if host == "" {
		fail(w, 400, "缺少设备标识")
		return
	}
	if body.Icon != nil && !validDeviceIcon(*body.Icon) {
		fail(w, 400, "图标格式不支持（可选内置图标或 ≤ 200KB 的 PNG/JPG/WebP 图片）")
		return
	}
	n, err := a.store.UpdateDevice(host, ip, body.Alias, body.Note, body.Icon, body.Muted, body.SilenceMin)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if n == 0 {
		fail(w, 404, "设备记录未找到，别名未保存（请刷新设备列表后重试）")
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (a *App) handleDeviceDelete(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	host, ip := q.Get("host"), q.Get("ip")
	if k := q.Get("key"); k != "" {
		h, i, ok := a.store.ResolveDeviceKey(k)
		if !ok {
			fail(w, 404, "设备不存在或已被删除")
			return
		}
		host, ip = h, i
	}
	if host == "" {
		fail(w, 400, "缺少设备标识")
		return
	}
	// 默认连日志一起删，避免"删了设备但搜索里还有"
	var deleted int64
	if q.Get("keep_logs") == "1" {
		if err := a.store.DeleteDevice(host, ip); err != nil {
			fail(w, 500, err.Error())
			return
		}
	} else {
		n, err := a.store.DeleteDeviceLogs(host, ip)
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		deleted = n
	}
	writeJSON(w, map[string]any{"ok": true, "deleted": deleted})
}

func (a *App) handleRules(w http.ResponseWriter, r *http.Request) {
	rules, err := a.store.Rules()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"rules": rules})
}

func (a *App) handleRuleSave(w http.ResponseWriter, r *http.Request) {
	var rule Rule
	if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
		fail(w, 400, "参数错误")
		return
	}
	id, err := a.store.SaveRule(rule)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if a.alert != nil {
		a.alert.Reload()
	}
	writeJSON(w, map[string]any{"ok": true, "id": id})
}

func (a *App) handleRuleDelete(w http.ResponseWriter, r *http.Request) {
	id := atoi64(r.URL.Query().Get("id"))
	if id <= 0 {
		fail(w, 400, "缺少 id")
		return
	}
	if err := a.store.DeleteRule(id); err != nil {
		fail(w, 500, err.Error())
		return
	}
	if a.alert != nil {
		a.alert.Reload()
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (a *App) handleRuleTest(w http.ResponseWriter, r *http.Request) {
	var rule Rule
	if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
		fail(w, 400, "参数错误")
		return
	}
	eng := a.alert
	if eng == nil {
		eng = &AlertEngine{store: a.store}
	}
	n, sample, err := eng.TestRule(rule)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "count": n, "error": err.Error(), "sample": sample})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "count": n, "sample": sample})
}

func (a *App) handleAlerts(w http.ResponseWriter, r *http.Request) {
	al, err := a.store.Alerts(atoiDef(r.URL.Query().Get("limit"), 100))
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"alerts": al})
}

func (a *App) handleAlertsClear(w http.ResponseWriter, r *http.Request) {
	if err := a.store.ClearAlerts(); err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}


// handleArchiveList 归档目录与文件列表
func (a *App) handleArchiveList(w http.ResponseWriter, r *http.Request) {
	cfg := getCfg()
	files, err := ListArchives(cfg)
	if err != nil {
		fail(w, 500, "读取归档目录失败："+err.Error())
		return
	}
	used, _ := a.store.UsedMB()
	writeJSON(w, map[string]any{
		"dir":        ArchiveDir(cfg),
		"enabled":    cfg.ArchiveEnable,
		"after_mb":   cfg.ArchiveAfterMB,
		"after_days": cfg.ArchiveAfterDays,
		"used_mb":    used,
		"files":      files,
	})
}

// handleArchiveAction 立即归档 / 删除归档文件
func (a *App) handleArchiveAction(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action string `json:"action"`
		Name   string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, 400, "参数错误："+err.Error())
		return
	}
	cfg := getCfg()
	switch body.Action {
	case "run":
		// 手动点「立即归档」时不做冷却限制
		a.store.ClearArchiveCooldown()
		res, err := a.store.ArchiveRun(cfg, time.Now(), true)
		if err != nil {
			fail(w, 500, "归档失败："+err.Error())
			return
		}
		writeJSON(w, map[string]any{"ok": true, "result": res})
	case "delete":
		name := filepath.Base(body.Name)
		if !strings.HasSuffix(name, ".db") || name == "." || name == ".." {
			fail(w, 400, "文件名不合法")
			return
		}
		if err := os.Remove(filepath.Join(ArchiveDir(cfg), name)); err != nil {
			fail(w, 500, "删除失败："+err.Error())
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	default:
		fail(w, 400, "未知操作")
	}
}

// handleArchiveSearch 在归档文件里检索
func (a *App) handleArchiveSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	logs, total, err := SearchArchive(getCfg(), q.Get("name"), q.Get("q"), limit)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "total": total, "logs": logs})
}

// handleArchiveDownload 下载归档文件
func (a *App) handleArchiveDownload(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(r.URL.Query().Get("name"))
	if !strings.HasSuffix(name, ".db") {
		fail(w, 400, "文件名不合法")
		return
	}
	full := filepath.Join(ArchiveDir(getCfg()), name)
	if _, err := os.Stat(full); err != nil {
		fail(w, 404, "文件不存在")
		return
	}
	w.Header().Set("Content-Disposition", "attachment; filename="+name)
	http.ServeFile(w, r, full)
}

// ---------- 整库备份 ----------

func (a *App) handleBackupList(w http.ResponseWriter, r *http.Request) {
	cfg := getCfg()
	files, err := ListBackups(cfg)
	if err != nil {
		fail(w, 500, "读取备份目录失败："+err.Error())
		return
	}
	dir := BackupDir(cfg)
	writeJSON(w, map[string]any{
		"dir":          dir,
		"enabled":      cfg.BackupEnable,
		"hour":         clampBackupHour(cfg.BackupHour),
		"keep":         clampBackupKeep(cfg.BackupKeep),
		"files":        files,
		"running":      backingUp.Load(),
		"db_size_mb":   dbSizeMB(dbPath()),
		"disk_free_mb": float64(diskFreeForPath(dir)) / 1048576,
		"last_ts":      a.store.metaInt("backup_last_ts"),
		"last_file":    a.store.metaStr("backup_last_file"),
		"last_error":   a.store.metaStr("backup_last_error"),
		"integrity": map[string]any{
			"ts":     a.store.metaInt("integrity_last_ts"),
			"result": a.store.metaStr("integrity_result"),
		},
	})
}

func (a *App) handleBackupAction(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action string `json:"action"`
		Name   string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, 400, "参数错误："+err.Error())
		return
	}
	cfg := getCfg()
	switch body.Action {
	case "run":
		res, err := a.store.BackupNow(cfg, "手动备份")
		if err != nil {
			if err == errBackupBusy {
				fail(w, 409, "正在备份中，请等上一次完成")
				return
			}
			fail(w, 500, "备份失败："+err.Error())
			return
		}
		writeJSON(w, map[string]any{"ok": res.OK, "result": res})
	case "delete":
		if err := DeleteBackup(cfg, body.Name); err != nil {
			fail(w, 400, "删除失败："+err.Error())
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	default:
		fail(w, 400, "未知操作")
	}
}

func (a *App) handleBackupDownload(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if !validBackupName(name) {
		fail(w, 400, "文件名不合法")
		return
	}
	full := filepath.Join(BackupDir(getCfg()), name)
	if _, err := os.Stat(full); err != nil {
		fail(w, 404, "文件不存在")
		return
	}
	w.Header().Set("Content-Disposition", "attachment; filename="+name)
	http.ServeFile(w, r, full)
}

// handleAITest 测试 AI 模型连通性：请求体里的 base_url / model / api_key 可覆盖已保存配置
func (a *App) handleAITest(w http.ResponseWriter, r *http.Request) {
	cfg := getCfg()
	if !aiOn(cfg) {
		fail(w, 400, "AI 分析总开关已关闭，请到「设置 → AI 分析」开启")
		return
	}
	var body struct {
		BaseURL string `json:"base_url"`
		Model   string `json:"model"`
		APIKey  string `json:"api_key"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if strings.TrimSpace(body.BaseURL) != "" {
		cfg.AIBaseURL = strings.TrimSpace(body.BaseURL)
	}
	if strings.TrimSpace(body.Model) != "" {
		cfg.AIModel = strings.TrimSpace(body.Model)
	}
	if strings.TrimSpace(body.APIKey) != "" {
		cfg.AIAPIKey = strings.TrimSpace(body.APIKey)
	}
	if !aiConfigured(cfg) {
		fail(w, 400, "请先填写接口地址与模型名")
		return
	}
	start := time.Now()
	reply, err := aiChat(a.store, cfg, "test", "你是一个连通性测试助手。", "请只回复两个字母：OK", 20*time.Second)
	if err != nil {
		fail(w, 502, err.Error())
		return
	}
	writeJSON(w, map[string]any{
		"ok":       true,
		"ms":       time.Since(start).Milliseconds(),
		"endpoint": aiEndpoint(cfg.AIBaseURL),
		"reply":    truncate(oneLine(reply), 80),
	})
}

// handleFnSyslogStatus 飞牛系统日志同步状态
func (a *App) handleFnSyslogStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"ok": true, "status": a.fnSys.Status(getCfg())})
}

// handleFnSyslogAction 手动立即同步
func (a *App) handleFnSyslogAction(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action string `json:"action"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body.Action != "sync" {
		fail(w, 400, "未知操作")
		return
	}
	cfg := getCfg()
	n, err := a.fnSys.SyncOnce(cfg)
	st := a.fnSys.Status(cfg)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "status": st})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "imported": n, "status": st})
}

// handleAIUsage 累计 AI 用量与估算费用（DeepSeek 按官方峰谷价）
func (a *App) handleAIUsage(w http.ResponseWriter, r *http.Request) {
	u, err := a.store.AIUsage()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "usage": u})
}

// handleAIUsageAction 清空用量统计（只清统计，不动日志与报告）
func (a *App) handleAIUsageAction(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action string `json:"action"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body.Action == "clear" {
		if err := a.store.clearAIUsage(); err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, map[string]any{"ok": true})
		return
	}
	fail(w, 400, "未知操作")
}

// handleAIModels 从模型的 GET /models 拉可用模型列表（保存前也可用：base_url/api_key 传草稿值）
func (a *App) handleAIModels(w http.ResponseWriter, r *http.Request) {
	cfg := getCfg()
	if !aiOn(cfg) {
		fail(w, 400, "AI 分析总开关已关闭，请到「设置 → AI 分析」开启")
		return
	}
	var body struct {
		BaseURL string `json:"base_url"`
		APIKey  string `json:"api_key"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if strings.TrimSpace(body.BaseURL) != "" {
		cfg.AIBaseURL = strings.TrimSpace(body.BaseURL)
	}
	if strings.TrimSpace(body.APIKey) != "" {
		cfg.AIAPIKey = strings.TrimSpace(body.APIKey)
	}
	list, endpoint, err := aiListModels(cfg)
	if err != nil {
		fail(w, 502, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "models": list, "count": len(list), "endpoint": endpoint})
}

// handleAIAnalyze 分析单条告警（alert_id）或最近告警（不传 alert_id）
func (a *App) handleAIAnalyze(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AlertID int64 `json:"alert_id"`
		Limit   int   `json:"limit"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	cfg := getCfg()
	if !aiOn(cfg) {
		fail(w, 400, "AI 分析总开关已关闭，请到「设置 → AI 分析」开启")
		return
	}
	if !aiConfigured(cfg) {
		fail(w, 400, "未配置 AI 模型：请到「设置 → AI 分析」填写接口地址与模型")
		return
	}
	if body.AlertID > 0 {
		al, err := a.store.Alerts(200)
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		var target *Alert
		for i := range al {
			if al[i].ID == body.AlertID {
				target = &al[i]
				break
			}
		}
		if target == nil {
			fail(w, 404, "告警记录不存在")
			return
		}
		advice, err := AnalyzeAlert(a.store, *target)
		if err != nil {
			fail(w, 502, err.Error())
			return
		}
		writeJSON(w, map[string]any{"ok": true, "advice": advice})
		return
	}
	rep, err := AnalyzeRecentAlerts(a.store, body.Limit)
	if err != nil {
		msg := err.Error()
		if rep != nil {
			// 已保存失败说明的报告
			writeJSON(w, map[string]any{"ok": true, "report": rep, "warning": msg})
			return
		}
		fail(w, 502, msg)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "report": rep})
}

// handleReports 列表（不带正文）
func (a *App) handleReports(w http.ResponseWriter, r *http.Request) {
	cfg := getCfg()
	if id := r.URL.Query().Get("id"); id != "" {
		rep, err := a.store.ReportByID(parseInt64(id))
		if err != nil {
			fail(w, 404, "报告不存在")
			return
		}
		writeJSON(w, map[string]any{"ok": true, "report": rep})
		return
	}
	list, err := a.store.Reports(atoiDef(r.URL.Query().Get("limit"), 60))
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	devName := ""
	if _, name := reportScope(a.store, cfg); name != "" {
		devName = name
	}
	writeJSON(w, map[string]any{
		"ok":       true,
		"reports":  list,
		"ai_ready": aiConfigured(cfg),
		"schedule": map[string]any{"enable": cfg.ReportEnable, "hour": cfg.ReportHour, "with_ai": cfg.ReportAI,
			"devices": cfg.ReportDevices, "device_name": devName},
		"model": cfg.AIModel,
	})
}

// handleReportAction 生成 / 删除报告
func (a *App) handleReportAction(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action  string   `json:"action"`
		Kind    string   `json:"kind"`
		Dev     string   `json:"dev"`
		ID      int64    `json:"id"`
		Limit   int      `json:"limit"`
		Days    int      `json:"days"`
		From    int64    `json:"from"`
		To      int64    `json:"to"`
		WithAI  *bool    `json:"with_ai"`
		Include []string `json:"include"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, 400, "参数错误："+err.Error())
		return
	}
	switch body.Action {
	case "generate":
		cfg := getCfg()
		switch body.Kind {
		case "device":
			dev := strings.TrimSpace(body.Dev)
			if dev == "" {
				fail(w, 400, "请先选择设备")
				return
			}
			h, ip := parseDeviceKey(dev)
			// 只接受已发现的设备，不允许任意手输的字符串
			var cnt int
			q := `SELECT COUNT(*) FROM devices WHERE host=?`
			args := []any{h}
			if ip != "" {
				q += ` AND ip=?`
				args = append(args, ip)
			}
			_ = a.store.db.QueryRow(q, args...).Scan(&cnt)
			if cnt == 0 {
				fail(w, 400, "设备不存在，请从下拉列表选择已有设备")
				return
			}
			days := body.Days
			if days <= 0 || days > 90 {
				days = 7
			}
			rep, err := GenerateDeviceReport(a.store, DevRef{Host: h, IP: ip}, days)
			if err != nil {
				fail(w, 500, "生成失败："+err.Error())
				return
			}
			writeJSON(w, map[string]any{"ok": true, "report": rep})
			return
		case "alert":
			rep, err := AnalyzeRecentAlerts(a.store, 15)
			if err != nil && rep == nil {
				fail(w, 400, err.Error())
				return
			}
			out := map[string]any{"ok": true, "report": rep}
			if err != nil {
				out["warning"] = err.Error()
			}
			writeJSON(w, out)
			return
		}
		kind := body.Kind
		if kind != "weekly" && kind != "custom" {
			kind = "daily"
		}
		// 前端可传自定义时间范围（毫秒，[from, to)）；不传则按日报=昨天 / 周报=近 7 天
		from, to := body.From, body.To
		if from > 0 && to > from {
			if to-from > int64(366*24*time.Hour/time.Millisecond) {
				fail(w, 400, "时间范围过大（最多 366 天）")
				return
			}
		} else {
			from, to = 0, 0
		}
		if from == 0 {
			today := dayStart(time.Now())
			if kind == "weekly" {
				from, to = today.AddDate(0, 0, -7).UnixMilli(), today.UnixMilli()
			} else {
				from, to = today.AddDate(0, 0, -1).UnixMilli(), today.UnixMilli()
			}
		}
		withAI := cfg.ReportAI
		if body.WithAI != nil {
			withAI = *body.WithAI
		}
		rep, err := GenerateReportWith(a.store, kind, from, to, withAI, body.Include)
		if err != nil {
			fail(w, 500, "生成失败："+err.Error())
			return
		}
		writeJSON(w, map[string]any{"ok": true, "report": rep})
	case "delete":
		if err := a.store.DeleteReport(body.ID); err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	default:
		fail(w, 400, "未知操作")
	}
}

func (a *App) handleConfigGet(w http.ResponseWriter, r *http.Request) {
	cfg := getCfg()
	// 密钥一律不下发：网关会给所有登录用户带上身份头，明文密码/Token 能被普通用户直接读到。
	// 前端只需要知道「有没有设置」以及掩码，明文仅在用户主动重置 Token 时返回一次。
	safe := cfg
	safe.WebPass = ""
	safe.IngestToken = ""
	safe.SMTPPass = ""
	safe.AIAPIKey = ""
	safe.AIEnable = boolPtr(aiOn(cfg))
	writeJSON(w, map[string]any{
		"config": safe,
		"secrets": map[string]any{
			"web_password_set":     cfg.WebPass != "",
			"web_password_default": cfg.WebPassAuto,
			"ingest_token_set":     cfg.IngestToken != "",
			"ingest_token_masked": maskSecret(cfg.IngestToken),
			"smtp_pass_set":       cfg.SMTPPass != "",
			"ai_api_key_set":      cfg.AIAPIKey != "",
			"ai_api_key_masked":   maskSecret(cfg.AIAPIKey),
		},
		"status":  a.ing.Status(),
		"version": appVersion,
		// 用户在「应用设置 → 授权目录」里给应用的目录，文件监视只能读这些范围
		"authorized_paths": authorizedPaths(),
	})
}

// maskSecret 只露出首尾各 3 位，中间打码；太短的整段打码
func maskSecret(s string) string {
	if s == "" {
		return ""
	}
	r := []rune(s)
	if len(r) <= 8 {
		return "••••••"
	}
	return string(r[:3]) + "••••••" + string(r[len(r)-3:])
}

// handleTokenReset 生成新的写入 Token，明文只在这次响应里返回一次
func (a *App) handleTokenReset(w http.ResponseWriter, r *http.Request) {
	cfg := getCfg()
	cfg.IngestToken = newToken()
	if err := setCfg(cfg); err != nil {
		fail(w, 500, "保存配置失败："+err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "token": cfg.IngestToken})
}

func (a *App) handleConfigSave(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Config
		ClearWebPass  bool `json:"clear_web_password"`
		ClearSMTPPass bool `json:"clear_smtp_pass"`
		ClearAIKey    bool `json:"clear_ai_api_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, 400, "参数错误："+err.Error())
		return
	}
	cfg := body.Config
	old := getCfg()
	// 空值表示「不修改」：前端拿不到明文，提交时这些字段本来就是空的
	cfg.WebUser = normalizeWebUser(cfg.WebUser)
	if strings.TrimSpace(cfg.WebPass) != "" {
		cfg.WebPass = strings.TrimSpace(cfg.WebPass)
		cfg.WebPassAuto = false // 用户主动设置了新密码
	} else if body.ClearWebPass {
		// 「重置」为新的随机密码（直连始终需要登录，不再允许清空为免鉴权）
		cfg.WebPass = newWebPass()
		cfg.WebPassAuto = true
	} else {
		cfg.WebPass = old.WebPass
		cfg.WebPassAuto = old.WebPassAuto
	}
	if cfg.WebPass == "" {
		cfg.WebPass = newWebPass()
		cfg.WebPassAuto = true
	}
	if cfg.IngestToken == "" {
		cfg.IngestToken = old.IngestToken
	}
	if cfg.SMTPPass == "" {
		cfg.SMTPPass = old.SMTPPass
	}
	if strings.TrimSpace(cfg.AIAPIKey) == "" {
		cfg.AIAPIKey = old.AIAPIKey
	}
	if body.ClearAIKey {
		cfg.AIAPIKey = ""
	}
	if body.ClearSMTPPass {
		cfg.SMTPPass = ""
	}
	// 仅分析指定设备：每一项都必须是当前存在的设备，无效项丢弃；全部无效等同于「全部设备」
	{
		kept := make([]string, 0, len(cfg.ReportDevices))
		seen := map[string]bool{}
		for _, key := range cfg.ReportDevices {
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			h, ip := parseDeviceKey(key)
			q := `SELECT COUNT(*) FROM devices WHERE host=?`
			args := []any{h}
			if ip != "" {
				q += ` AND ip=?`
				args = append(args, ip)
			}
			var cnt int
			_ = a.store.db.QueryRow(q, args...).Scan(&cnt)
			if cnt == 0 {
				continue
			}
			nk := deviceKey(h, ip)
			if !seen[nk] {
				seen[nk] = true
				kept = append(kept, nk)
			}
		}
		cfg.ReportDevices = kept
	}
	if err := setCfg(cfg); err != nil {
		fail(w, 500, "保存配置失败："+err.Error())
		return
	}
	a.ing.Apply(getCfg())
	cur := getCfg()
	if a.webDirect != nil {
		if err := a.webDirect.Apply(webDirectOn(cur)); err != nil {
			fail(w, http.StatusInternalServerError, "直连网址访问切换失败："+err.Error())
			return
		}
	}
	if a.webV6 != nil {
		a.webV6.Apply(webDirectOn(cur) && cur.ListenIPv6)
	}
	writeJSON(w, map[string]any{"ok": true, "status": a.ing.Status()})
}

func (a *App) handleStatus(w http.ResponseWriter, r *http.Request) {
	st, _ := a.store.Stats()
	cfg := getCfg()
	drops := a.ing.SourceDrops()
	if len(drops) > 10 {
		drops = drops[:10]
	}
	writeJSON(w, map[string]any{
		"version":   appVersion,
		"status":    a.ing.Status(),
		"stats":     st,
		"subs":      a.hub.Count(),
		"uptime_s":  int64(time.Since(startedAt).Seconds()),
		"db_path":   dbPath(),
		"sys_arch":  archName(),
		"direct_auth_auto": cfg.WebPassAuto,
		"web_direct": webDirectOn(cfg),
		"ai_ready":   aiOn(cfg) && aiConfigured(cfg),
		"ai_model":   cfg.AIModel,
		"ip_blocked": a.ing.Blocked(),
		"disk_free_mb":  DiskFreeMB(),
		"disk_warn_mb":  cfg.DiskWarnMB,
		"source_rate_limit": cfg.SourceRateLimit,
		"source_drops": drops,
		"max_db_mb": cfg.MaxDBMB,
		"retention_days": cfg.RetentionDays,
	})
}

func (a *App) handleMaintenance(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action string `json:"action"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	cfg := getCfg()
	switch body.Action {
	case "vacuum":
		before, after, err := a.store.Vacuum()
		if err != nil {
			if err == errVacuumBusy {
				fail(w, 409, "正在压缩中，请等上一次完成")
				return
			}
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, map[string]any{
			"ok": true,
			"message": fmt.Sprintf("已压缩：%.0f MB → %.0f MB", before, after),
		})
	case "clear":
		if err := a.store.ClearAll(); err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, map[string]any{"ok": true, "message": "已清空全部日志"})
	case "prune":
		n, err := a.store.EnforceRetention(cfg.RetentionDays, cfg.MaxDBMB)
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, map[string]any{"ok": true, "message": fmt.Sprintf("已清理 %d 条", n), "deleted": n})
	default:
		fail(w, 400, "未知操作")
	}
}
