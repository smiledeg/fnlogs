package main

import (
	"crypto/sha1"
	"embed"
	"encoding/hex"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

//go:embed web
var webFS embed.FS

var assetETag = map[string]string{}

// 前端资源保持明文（用户确认前端无需混淆/加密），构建产物只对 Go 二进制做混淆与去符号
func init() {
	entries, err := webFS.ReadDir("web")
	if err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if b, err := webFS.ReadFile("web/" + e.Name()); err == nil {
				h := sha1.Sum(b)
				assetETag[e.Name()] = `"` + hex.EncodeToString(h[:8]) + `"`
			}
		}
	}
}

var mimeByExt = map[string]string{
	".html":  "text/html; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".js":    "application/javascript; charset=utf-8",
	".json":  "application/json; charset=utf-8",
	".svg":   "image/svg+xml",
	".png":   "image/png",
	".ico":   "image/x-icon",
	".woff2": "font/woff2",
}

// FNL_WEB_DIR 便于开发期免重启改前端
var webDevDir = os.Getenv("FNL_WEB_DIR")

func readAsset(name string) ([]byte, error) {
	if webDevDir != "" {
		if b, err := os.ReadFile(filepath.Join(webDevDir, name)); err == nil {
			return b, nil
		}
	}
	return webFS.ReadFile("web/" + name)
}

func handleStatic(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" || name == "." || strings.HasSuffix(r.URL.Path, "/") {
		name = "index.html"
	}
	ext := strings.ToLower(path.Ext(name))
	if _, ok := mimeByExt[ext]; !ok && name != "index.html" {
		name, ext = "index.html", ".html"
	}
	b, err := readAsset(name)
	if err != nil {
		b, err = readAsset("index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		name, ext = "index.html", ".html"
	}

	if et := assetETag[name]; et != "" {
		w.Header().Set("ETag", et)
		if r.Header.Get("If-None-Match") == et {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.Header().Set("Content-Type", mimeByExt[ext])
	// 一律走协商缓存（ETag 命中返回 304），避免升级后浏览器还拿着旧 JS，
	// 界面看起来"没变化"——这个坑在 1.0.x 已经踩过两次。
	w.Header().Set("Cache-Control", "no-cache")

	// 光靠响应头不够：客户端在改头之前已经缓存过 app.js（max-age=24h），
	// 改头对「已缓存」的文件不生效，表现就是 HTML 是新的、JS 还是旧的
	// （按钮在、点了没反应）。这里给资源 URL 带上内容哈希，强制换新地址。
	if name == "index.html" {
		b = bustAssets(b)
	}
	_, _ = w.Write(b)
}

// bustAssets 给 index.html 里的 style.css / app.js 加上 ?v=<内容哈希>
func bustAssets(html []byte) []byte {
	out := string(html)
	for _, f := range []string{"style.css", "app.js"} {
		et := strings.Trim(assetETag[f], `"`)
		if et == "" {
			continue
		}
		out = strings.ReplaceAll(out, `"`+f+`"`, `"`+f+"?v="+et+`"`)
	}
	return []byte(out)
}

var startedAt = time.Now()

func archName() string {
	if v := os.Getenv("TRIM_SYS_ARCH"); v != "" {
		return v
	}
	return "unknown"
}
