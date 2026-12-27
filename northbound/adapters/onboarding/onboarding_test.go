package onboarding

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOnboardingHandlerServesWhitelist(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hub-onboarding.md"), []byte("# manual\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hub-onboarding.json"), []byte("{\"ok\":true}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := Handler(dir)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/hub/v1/docs/hub-onboarding.md", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "# manual\n" {
		t.Fatalf("markdown response unexpected: %d %q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/markdown; charset=utf-8" {
		t.Fatalf("markdown content-type: %q", ct)
	}
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("security headers missing: %v", rec.Header())
	}
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatalf("csp missing: %q", rec.Header().Get("Content-Security-Policy"))
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/hub/v1/docs/hub-onboarding.json", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "{\"ok\":true}\n" {
		t.Fatalf("json response unexpected: %d %q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("json content-type: %q", ct)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/hub/v1/docs/hub-onboarding.md", nil))
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("head response unexpected: %d len=%d", rec.Code, rec.Body.Len())
	}
}

func TestOnboardingHandlerRejectsNonWhitelistAndMethods(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hub-onboarding.md"), []byte("# manual\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := Handler(dir)

	cases := []struct {
		method string
		path   string
		status int
	}{
		{http.MethodGet, "/hub/v1/docs/secret.txt", http.StatusNotFound},
		{http.MethodGet, "/hub/v1/docs/", http.StatusNotFound},
		{http.MethodGet, "/hub/v1/docs/sub/hub-onboarding.md", http.StatusNotFound},
		{http.MethodGet, "/hub/v1/docs/../secret.txt", http.StatusNotFound},
		{http.MethodGet, "/hub/v1/docs/hub-onboarding.md/extra", http.StatusNotFound},
		{http.MethodPost, "/hub/v1/docs/hub-onboarding.md", http.StatusMethodNotAllowed},
		{http.MethodGet, "/hub/v1/docs/hub-onboarding.json", http.StatusNotFound},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.status {
			t.Fatalf("%s %s = %d, want %d", tc.method, tc.path, rec.Code, tc.status)
		}
		if tc.status == http.StatusMethodNotAllowed && rec.Header().Get("Allow") != "GET, HEAD" {
			t.Fatalf("allow header: %q", rec.Header().Get("Allow"))
		}
	}

	empty := Handler("")
	rec := httptest.NewRecorder()
	empty.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/hub/v1/docs/hub-onboarding.md", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("empty dir handler = %d, want 404", rec.Code)
	}
}
