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

func csrfProblem(r *http.Request) string {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return "跨站请求被拒绝"
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" || !originHostAllowed(r, u.Host) {
			return "跨站请求被拒绝（Origin 与 Host 不一致）"
		}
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
	if err != nil || mt != "application/json" {
		return "Content-Type 必须为 application/json"
	}
	return ""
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
