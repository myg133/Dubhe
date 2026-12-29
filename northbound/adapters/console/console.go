package console

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const contentSecurityPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self' ws: wss:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

var consoleRootAssets = map[string]bool{
	"index.html": true,
	"app.js":     true,
	"styles.css": true,
}

var consoleVendorAssets = map[string]bool{
	"preact.module.js": true,
	"hooks.module.js":  true,
	"htm.module.js":    true,
	"manifest.json":    true,
}

func setSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Cache-Control", "no-store")
}

func validConsoleSegment(seg string) bool {
	if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
		return false
	}
	for _, r := range seg {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			continue
		}
		return false
	}
	return true
}

func consoleAssetAllowed(rel string) bool {
	if rel == "" || strings.ContainsAny(rel, "\\\x00") {
		return false
	}
	segs := strings.Split(rel, "/")
	for _, seg := range segs {
		if !validConsoleSegment(seg) {
			return false
		}
	}
	if len(segs) == 1 {
		return consoleRootAssets[rel]
	}
	if segs[0] == "vendor" {
		return len(segs) == 2 && consoleVendorAssets[segs[1]]
	}
	if segs[0] == "js" {
		return strings.HasSuffix(rel, ".js")
	}
	return false
}

func consolePathHasSymlink(root, rel string) bool {
	cur := root
	for _, seg := range strings.Split(rel, "/") {
		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		if err != nil {
			return false
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

func consoleContentType(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	}
	return "application/octet-stream"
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
		if !consoleAssetAllowed(rel) || consolePathHasSymlink(root, rel) {
			http.NotFound(w, r)
			return
		}
		full := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Stat(full)
		if err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", consoleContentType(rel))
		http.ServeFile(w, r, full)
	})
}
