package onboarding

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

func setSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Cache-Control", "no-store")
}

func Handler(dir string) http.Handler {
	root := strings.TrimSpace(dir)
	files := map[string]string{
		"hub-onboarding.md":   "text/markdown; charset=utf-8",
		"hub-onboarding.json": "application/json; charset=utf-8",
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setSecurityHeaders(w)
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if root == "" {
			http.NotFound(w, r)
			return
		}
		rel := strings.TrimPrefix(r.URL.Path, "/hub/v1/docs/")
		if rel == "" || strings.Contains(rel, "/") || strings.Contains(rel, "..") {
			http.NotFound(w, r)
			return
		}
		contentType, ok := files[rel]
		if !ok {
			http.NotFound(w, r)
			return
		}
		full := filepath.Join(root, rel)
		info, err := os.Stat(full)
		if err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		http.ServeFile(w, r, full)
	})
}
