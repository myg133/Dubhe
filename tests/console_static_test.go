package tests

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"agentos/northbound/adapters/console"
)

type consoleVendorManifest struct {
	Vendor []struct {
		Name      string `json:"name"`
		Version   string `json:"version"`
		File      string `json:"file"`
		Source    string `json:"source"`
		SHA256    string `json:"sha256"`
		License   string `json:"license"`
		Transform string `json:"transform"`
	} `json:"vendor"`
}

func TestConsoleVendorManifestAndStaticAllowlist(t *testing.T) {
	dir := ms07ConsoleDir(t)
	raw, err := os.ReadFile(filepath.Join(dir, "vendor", "manifest.json"))
	if err != nil {
		t.Fatalf("read vendor manifest: %v", err)
	}
	var manifest consoleVendorManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("vendor manifest must be strict json: %v", err)
	}
	want := map[string]string{
		"preact":       "10.25.4",
		"preact-hooks": "10.25.4",
		"htm":          "3.1.1",
	}
	if len(manifest.Vendor) != len(want) {
		t.Fatalf("vendor manifest entries=%d want=%d", len(manifest.Vendor), len(want))
	}
	seen := map[string]bool{}
	evalPattern := regexp.MustCompile(`\beval\s*\(`)
	funcPattern := regexp.MustCompile(`new\s+Function\b`)
	for _, v := range manifest.Vendor {
		if wantVersion, ok := want[v.Name]; !ok || wantVersion != v.Version {
			t.Fatalf("unexpected vendor entry %q version %q", v.Name, v.Version)
		}
		seen[v.Name] = true
		if v.License != "MIT" || !strings.HasPrefix(v.Source, "https://unpkg.com/") {
			t.Fatalf("vendor metadata incomplete for %s: %+v", v.Name, v)
		}
		content, rerr := os.ReadFile(filepath.Join(dir, "vendor", v.File))
		if rerr != nil {
			t.Fatalf("read vendor file %s: %v", v.File, rerr)
		}
		sum := sha256.Sum256(content)
		if hex.EncodeToString(sum[:]) != v.SHA256 {
			t.Fatalf("vendor sha256 mismatch for %s", v.File)
		}
		text := string(content)
		if evalPattern.MatchString(text) || funcPattern.MatchString(text) {
			t.Fatalf("vendor %s must not use dynamic code evaluation", v.File)
		}
		if strings.Contains(text, "import") && v.Name != "preact-hooks" && v.Name != "htm" {
			t.Fatalf("unexpected import in vendor %s", v.File)
		}
		if v.Name == "preact-hooks" && !strings.Contains(text, `from"./preact.module.js"`) {
			t.Fatalf("hooks vendor must use relative preact import")
		}
	}
	for name := range want {
		if !seen[name] {
			t.Fatalf("vendor manifest missing %s", name)
		}
	}
	root := t.TempDir()
	mustWrite := func(rel, content string) {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("index.html", "ok")
	mustWrite("app.js", "ok")
	mustWrite("styles.css", "ok")
	mustWrite("vendor/preact.module.js", "ok")
	mustWrite("vendor/hooks.module.js", "ok")
	mustWrite("vendor/htm.module.js", "ok")
	mustWrite("vendor/manifest.json", "{}")
	mustWrite("js/ok.js", "export const ok = 1;")
	mustWrite("js/.secret.js", "bad")
	mustWrite("js/notes.txt", "bad")
	mustWrite("vendor/extra.js", "bad")
	h := console.Handler(root)
	req := func(path string) int {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		return rr.Code
	}
	for _, path := range []string{
		"/console/", "/console/app.js", "/console/styles.css",
		"/console/vendor/preact.module.js", "/console/vendor/hooks.module.js",
		"/console/vendor/htm.module.js", "/console/vendor/manifest.json", "/console/js/ok.js",
	} {
		if code := req(path); code != http.StatusOK {
			t.Fatalf("expected %s 200, got %d", path, code)
		}
	}
	for _, path := range []string{
		"/console/js/.secret.js", "/console/js/notes.txt", "/console/vendor/extra.js",
		"/console/unknown.js", "/console/js/../app.js", "/console/vendor/../app.js",
		"/console/js/%2e%2e/app.js", "/console/vendor/../index.html",
	} {
		if code := req(path); code == http.StatusOK {
			t.Fatalf("expected %s denied, got 200", path)
		}
	}
	target := filepath.Join(root, "js", "target.js")
	if err := os.WriteFile(target, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "js", "link.js")); err == nil {
		if code := req("/console/js/link.js"); code == http.StatusOK {
			t.Fatalf("symlinked console asset must be denied")
		}
	}
}

func TestConsoleFrontendModuleContract(t *testing.T) {
	dir := ms07ConsoleDir(t)
	entry, err := os.ReadFile(filepath.Join(dir, "app.js"))
	if err != nil {
		t.Fatalf("read console entry: %v", err)
	}
	if lines := strings.Count(string(entry), "\n") + 1; lines > 120 {
		t.Fatalf("console entry app.js must stay <=120 lines, got %d", lines)
	}
	index, err := os.ReadFile(filepath.Join(dir, "index.html"))
	if err != nil {
		t.Fatalf("read console index: %v", err)
	}
	html := string(index)
	if !strings.Contains(html, `<script type="module" src="app.js`) {
		t.Fatalf("console index must load app.js as an ES module")
	}
	if strings.Contains(html, "<script>") || strings.Contains(html, "onclick=") || strings.Contains(html, "onchange=") {
		t.Fatalf("console index must not use inline script or inline event attributes")
	}
	fromPattern := regexp.MustCompile(`(?m)^import\s+(?:[^"\n]+\s+from\s+)?"([^"]+)"`)
	forbidden := []*regexp.Regexp{
		regexp.MustCompile(`\.innerHTML\b`),
		regexp.MustCompile(`insertAdjacentHTML\b`),
		regexp.MustCompile(`document\.write\b`),
		regexp.MustCompile(`\beval\s*\(`),
		regexp.MustCompile(`new\s+Function\b`),
	}
	count := 0
	jsDir := filepath.Join(dir, "js")
	err = filepath.WalkDir(jsDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || filepath.Ext(path) != ".js" {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		text := string(raw)
		count++
		if lines := strings.Count(text, "\n") + 1; lines > 800 {
			t.Errorf("%s exceeds 800 lines: %d", filepath.Base(path), lines)
		}
		for _, re := range forbidden {
			if re.MatchString(text) {
				t.Errorf("%s contains forbidden rendering pattern %s", filepath.Base(path), re.String())
			}
		}
		for _, m := range fromPattern.FindAllStringSubmatch(text, -1) {
			if !strings.HasPrefix(m[1], "./") && !strings.HasPrefix(m[1], "../") {
				t.Errorf("%s must use relative ES module imports, found %q", filepath.Base(path), m[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk console modules: %v", err)
	}
	if count < 40 {
		t.Fatalf("console module tree too small: %d", count)
	}
}
