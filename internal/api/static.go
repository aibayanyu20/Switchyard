package api

import (
	"io/fs"
	"net/http"
	"path"
	"strings"

	"switchyard/internal/webui"
)

const noUIPage = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Switchyard</title></head>
<body style="font-family:system-ui,sans-serif;max-width:40rem;margin:4rem auto;padding:0 1rem;line-height:1.6">
<h1>Switchyard</h1>
<p>管理界面尚未构建。请在源码目录执行 <code>make web</code> 后重新编译（<code>make build</code>）。</p>
<p>The web UI has not been built. Run <code>make web</code> and rebuild.</p>
<p>API 仍然可用：<code>/api/*</code></p>
</body></html>
`

func staticHandler() http.Handler {
	sub, err := fs.Sub(webui.FS, "dist")
	if err != nil {
		return noUI()
	}
	return spaHandler(sub)
}

func noUI() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(noUIPage))
	})
}

// spaHandler serves files from root; unknown paths get index.html.
func spaHandler(root fs.FS) http.Handler {
	if _, err := fs.Stat(root, "index.html"); err != nil {
		return noUI()
	}
	files := http.FileServerFS(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		p := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if p != "" && p != "index.html" {
			if st, err := fs.Stat(root, p); err == nil && !st.IsDir() {
				if strings.HasPrefix(p, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				files.ServeHTTP(w, r)
				return
			}
			// A missing hashed bundle must 404: answering index.html with
			// 200 makes the browser fail with a confusing MIME-type error.
			if strings.HasPrefix(p, "assets/") {
				http.NotFound(w, r)
				return
			}
		}
		// SPA fallback (also "/" and "/index.html").
		data, err := fs.ReadFile(root, "index.html")
		if err != nil {
			http.Error(w, "index.html missing", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(data)
	})
}
