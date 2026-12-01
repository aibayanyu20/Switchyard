package api

import (
	"mime"
	"net/http"
	"net/url"
	"strings"
)

// csrfGuard protects every state-changing /api request (including login and
// setup). The session cookie is SameSite=Lax, which still lets any same-site
// origin (another port on the router's host, a sibling subdomain) send a
// simple <form> POST with the cookie attached. So for non-GET/HEAD/OPTIONS:
//
//   - a request body must be Content-Type application/json (a cross-origin
//     page can only send that after a CORS preflight, which is never granted);
//     a request with no Content-Type must have no body;
//   - Sec-Fetch-Site, when sent, must be "same-origin" (or "none": typed by
//     the user);
//   - Origin, when sent, must name the request's Host (or X-Forwarded-Host,
//     which a page cannot set without a preflight).
func csrfGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		if msg := csrfProblem(r); msg != "" {
			status := http.StatusForbidden
			if strings.HasPrefix(msg, "Content-Type") {
				status = http.StatusUnsupportedMediaType
			}
			writeError(w, status, msg)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// checkOrigin runs the Sec-Fetch-Site and Origin checks. requireOrigin
// (v0.16 WebSocket upgrades, which are GETs a cross-site page can open
// with the cookie attached) also rejects a request without Origin: every
// browser sends it on a WebSocket handshake.
func checkOrigin(r *http.Request, requireOrigin bool) string {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return "跨站请求被拒绝"
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		if requireOrigin {
			return "跨站请求被拒绝（缺少 Origin）"
		}
		return ""
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || !originHostAllowed(r, u.Host) {
		return "跨站请求被拒绝（Origin 与 Host 不一致）"
	}
	return ""
}

func csrfProblem(r *http.Request) string {
	if msg := checkOrigin(r, false); msg != "" {
		return msg
	}
	ct := r.Header.Get("Content-Type")
	if ct == "" {
		if r.ContentLength != 0 {
			return "Content-Type 必须为 application/json"
		}
		return ""
	}
	mt, _, err := mime.ParseMediaType(ct)
	if err == nil && mt != "application/json" && isBinaryUpload(r) {
		// v0.7: relay tarball upload (raw .tar.gz body). Sec-Fetch-Site and
		// Origin are still checked above; a cross-origin page can only send
		// these types with a preflight, which is never granted.
		switch mt {
		case "application/gzip", "application/x-gzip", "application/octet-stream":
			return ""
		}
	}
	if err == nil && mt == "multipart/form-data" && isBackupUpload(r) {
		// 备份与迁移 uploads. multipart/form-data is a "simple" type a
		// cross-origin <form> can send without a preflight, so the browser's
		// own proof of origin is required: Origin (checked above) or
		// Sec-Fetch-Site same-origin. Browsers send at least one of them on
		// every POST.
		if r.Header.Get("Origin") == "" && r.Header.Get("Sec-Fetch-Site") != "same-origin" {
			return "跨站请求被拒绝（缺少 Origin）"
		}
		return ""
	}
	if err != nil || mt != "application/json" {
		return "Content-Type 必须为 application/json"
	}
	return ""
}

// isBackupUpload reports whether r is one of the multipart backup uploads.
func isBackupUpload(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	switch r.URL.Path {
	case "/api/system/backup/inspect", "/api/system/backup/restore", "/api/auth/setup/inspect", "/api/auth/setup/restore":
		return true
	}
	return false
}

// isBinaryUpload reports whether r is POST /api/relays/binaries/{arch}.
func isBinaryUpload(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/api/relays/binaries/")
	return ok && rest != "" && !strings.Contains(rest, "/")
}

func originHostAllowed(r *http.Request, host string) bool {
	if strings.EqualFold(host, r.Host) {
		return true
	}
	for _, v := range r.Header.Values("X-Forwarded-Host") {
		for _, h := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(h), host) {
				return true
			}
		}
	}
	return false
}
