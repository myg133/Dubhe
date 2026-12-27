package console

import (
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const contentSecurityPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self' ws: wss:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

func setSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Cache-Control", "no-store")
}

func Handler(dir string) http.Handler {
	root := strings.TrimSpace(dir)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setSecurityHeaders(w)
		w.Header().Set("Link", "</hub/v1/docs/hub-onboarding.md>; rel=\"describedby\"")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if root == "" {
			http.NotFound(w, r)
			return
		}
		p := r.URL.Path
		if p == "/console" {
			http.Redirect(w, r, "/console/", http.StatusFound)
			return
		}
		rel := strings.TrimPrefix(p, "/console/")
		if rel == "" {
			rel = "index.html"
		}
		clean := path.Clean("/" + rel)
		if strings.Contains(rel, "..") || clean == "/" || strings.Contains(strings.TrimPrefix(clean, "/"), "/") {
			http.NotFound(w, r)
			return
		}
		name := strings.TrimPrefix(clean, "/")
		switch name {
		case "index.html", "app.js", "styles.css":
		default:
			http.NotFound(w, r)
			return
		}
		full := filepath.Join(root, filepath.FromSlash(name))
		info, err := os.Stat(full)
		if err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		if ct := mime.TypeByExtension(filepath.Ext(name)); ct != "" {
			if strings.HasSuffix(name, ".html") {
				ct = "text/html; charset=utf-8"
			}
			w.Header().Set("Content-Type", ct)
		}
		if name == "index.html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
		}
		http.ServeFile(w, r, full)
	})
}
