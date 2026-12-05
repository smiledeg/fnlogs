package main

import (
	"archive/zip"
	"bufio"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type App struct {
	store *Store
	hub   *Hub
	ing   *Ingestor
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
	mux.HandleFunc("GET /api/status", a.handleStatus)
	mux.HandleFunc("POST /api/maintenance", a.handleMaintenance)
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

// withAuth：通过飞牛网关访问时天然带 NAS 登录态；直连端口时若设置了访问密码则要求 Basic Auth。
func (a *App) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg := getCfg()
		if cfg.WebPass != "" && r.Header.Get("X-Trim-Userid") == "" {
			if u, p, ok := r.BasicAuth(); !ok || u != "admin" || p != cfg.WebPass {
				w.Header().Set("WWW-Authenticate", `Basic realm="fnlogs"`)
				http.Error(w, "需要登录", http.StatusUnauthorized)
				return
			}
		}
		// 写操作只允许管理员（网关会带 X-Trim-Isadmin）
		if r.Method != http.MethodGet && r.Header.Get("X-Trim-Userid") != "" &&
			r.Header.Get("X-Trim-Isadmin") == "false" && strings.HasPrefix(r.URL.Path, "/api/") {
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
	writeJSON(w, o)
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
func (a *App) writeBody(out io.Writer, format string, f Filter, re *regexp.Regexp) (int64, error) {
	switch format {
	case "json":
		if _, err := io.WriteString(out, "["); err != nil {
			return 0, err
		}
		first := true
		var n int64
		err := a.store.StreamRows(f, re, func(e Entry) error {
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
		a.exportZip(w, r, f, format, ext, from, to, re)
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
	name, ascii := buildName(label, slug, from, to, ext)
	setDownloadHeader2(w, name, ascii, format)
	if _, err := a.writeBody(w, format, f, re); err != nil {
		log.Printf("导出中断: %v", err)
	}
}

// exportZip 按设备拆成多个文件打进一个 zip
func (a *App) exportZip(w http.ResponseWriter, r *http.Request, f Filter, format, ext string, from, to int64, re *regexp.Regexp) {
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
	zipName, zipAscii := buildName("全部设备", "all-devices", from, to, "zip")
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
		cnt, err := a.writeBody(entry, format, ff, re)
		if err != nil {
			log.Printf("导出 %s 中断: %v", names[i], err)
		}
		manifest = append(manifest, manifestRow{
			name: names[i] + "_" + exportStamp(mn) + "_" + exportStamp(mx) + "." + ext,
			host: d.Host, ip: d.IP, mac: d.MAC, from: mn, to: mx, n: cnt,
		})
	}

	if mf, err := zw.Create("_清单.csv"); err == nil {
		_ = mf.(io.Writer)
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
		Key   string `json:"key"`
		Host  string `json:"host"`
		IP    string `json:"ip"`
		Alias string `json:"alias"`
		Note  string `json:"note"`
		Muted bool   `json:"muted"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, 400, "参数错误")
		return
	}
	host, ip := body.Host, body.IP
	if body.Key != "" {
		host, ip = parseDeviceKey(body.Key)
	}
	if host == "" {
		fail(w, 400, "缺少设备标识")
		return
	}
	if err := a.store.UpdateDevice(host, ip, body.Alias, body.Note, body.Muted); err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (a *App) handleDeviceDelete(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	host, ip := q.Get("host"), q.Get("ip")
	if k := q.Get("key"); k != "" {
		host, ip = parseDeviceKey(k)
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
	writeJSON(w, map[string]any{"ok": true})
}

func (a *App) handleRuleTest(w http.ResponseWriter, r *http.Request) {
	var rule Rule
	if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
		fail(w, 400, "参数错误")
		return
	}
	eng := &AlertEngine{store: a.store}
	n, sample, err := eng.count(rule, time.Now())
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	msg := fmt.Sprintf("最近 %d 秒内命中 %d 条", rule.WindowSec, n)
	if err := eng.notify(rule, n, msg+"\n样例："+truncate(sample, 200)); err != nil {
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

func (a *App) handleConfigGet(w http.ResponseWriter, r *http.Request) {
	cfg := getCfg()
	writeJSON(w, map[string]any{
		"config":  cfg,
		"status":  a.ing.Status(),
		"version": appVersion,
	})
}

func (a *App) handleConfigSave(w http.ResponseWriter, r *http.Request) {
	var cfg Config
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		fail(w, 400, "参数错误："+err.Error())
		return
	}
	if err := setCfg(cfg); err != nil {
		fail(w, 500, "保存配置失败："+err.Error())
		return
	}
	a.ing.Apply(getCfg())
	writeJSON(w, map[string]any{"ok": true, "status": a.ing.Status()})
}

func (a *App) handleStatus(w http.ResponseWriter, r *http.Request) {
	st, _ := a.store.Stats()
	writeJSON(w, map[string]any{
		"version":   appVersion,
		"status":    a.ing.Status(),
		"stats":     st,
		"subs":      a.hub.Count(),
		"uptime_s":  int64(time.Since(startedAt).Seconds()),
		"db_path":   dbPath(),
		"sys_arch":  archName(),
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
