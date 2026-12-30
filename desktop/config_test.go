package desktop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func validConfig(exePath, hash, dir string) Config {
	return Config{
		Enabled: true,
		AllowedProcesses: []AllowedProcess{{
			ID: "notepad", Name: "Notepad", ExePath: exePath, SHA256: hash,
		}},
		RegionLock:     RegionLockConfig{Mode: "window"},
		Screenshot:     ScreenshotConfig{OutsidePolicy: "mosaic", MaskStrength: 16, TempTTLMs: 5000, MaxPixels: 1920, OutputDir: dir},
		LocalRateLimit: LocalRateLimitConfig{PerMinute: 30, MaxConcurrent: 1},
		DesktopEstop:   DesktopEstopConfig{LatchFile: filepath.Join(dir, "estop.latch")},
		AuditFile:      filepath.Join(dir, "audit.jsonl"),
	}
}

func testHashFor(t *testing.T, path string) string {
	t.Helper()
	h, err := DefaultHashFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestConfigNormalizeDefaultsAndRejects(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "notepad.exe")
	if err := os.WriteFile(exe, []byte("notepad-test-binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	hash := testHashFor(t, exe)
	cfg := validConfig(exe, strings.ToUpper(hash[:8])+hash[8:], dir)
	cfg.AllowedProcesses[0].SHA256 = strings.ToUpper(cfg.AllowedProcesses[0].SHA256)
	cfg.Screenshot = ScreenshotConfig{OutputDir: dir}
	cfg.RegionLock = RegionLockConfig{}
	norm, err := cfg.Normalize()
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if norm.Screenshot.OutsidePolicy != "mosaic" || norm.Screenshot.MaskStrength != DefaultMaskStrength || norm.Screenshot.TempTTLMs != DefaultTempTTLMs || norm.Screenshot.MaxPixels != DefaultMaxPixels {
		t.Fatalf("screenshot defaults wrong: %+v", norm.Screenshot)
	}
	if norm.RegionLock.Mode != "window" {
		t.Fatalf("region lock default wrong: %+v", norm.RegionLock)
	}
	if !strings.HasPrefix(norm.AllowedProcesses[0].SHA256, "sha256:") {
		t.Fatalf("hash not normalized: %s", norm.AllowedProcesses[0].SHA256)
	}
}

func TestConfigRejectsInvalidWhitelist(t *testing.T) {
	dir := t.TempDir()
	goodHash := "sha256:" + strings.Repeat("a", 64)
	cases := []struct {
		name string
		mut  func(c *Config)
	}{
		{"empty_whitelist", func(c *Config) { c.AllowedProcesses = nil }},
		{"relative_path", func(c *Config) { c.AllowedProcesses[0].ExePath = "notepad.exe" }},
		{"traversal", func(c *Config) { c.AllowedProcesses[0].ExePath = `C:\Windows\..\Windows\System32\notepad.exe` }},
		{"env_var", func(c *Config) { c.AllowedProcesses[0].ExePath = `%SystemRoot%\System32\notepad.exe` }},
		{"wildcard", func(c *Config) { c.AllowedProcesses[0].ExePath = `C:\Windows\*\notepad.exe` }},
		{"non_exe", func(c *Config) { c.AllowedProcesses[0].ExePath = `C:\Windows\System32\cmd.com` }},
		{"device_prefix", func(c *Config) { c.AllowedProcesses[0].ExePath = `\\?\C:\Windows\System32\notepad.exe` }},
		{"bad_hash", func(c *Config) { c.AllowedProcesses[0].SHA256 = "sha256:xyz" }},
		{"bad_id", func(c *Config) { c.AllowedProcesses[0].ID = "Notepad" }},
		{"duplicate_id", func(c *Config) { c.AllowedProcesses = append(c.AllowedProcesses, c.AllowedProcesses[0]) }},
		{"bad_policy", func(c *Config) { c.Screenshot.OutsidePolicy = "blur" }},
		{"weak_mask", func(c *Config) { c.Screenshot.MaskStrength = 2 }},
		{"missing_output", func(c *Config) { c.Screenshot.OutputDir = "" }},
		{"missing_latch", func(c *Config) { c.DesktopEstop.LatchFile = "" }},
		{"missing_audit", func(c *Config) { c.AuditFile = "" }},
		{"bad_region_mode", func(c *Config) { c.RegionLock.Mode = "display" }},
		{"bad_rate", func(c *Config) { c.LocalRateLimit.PerMinute = 1000 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig(`C:\Windows\System32\notepad.exe`, goodHash, dir)
			tc.mut(&cfg)
			if _, err := cfg.Normalize(); err == nil {
				t.Fatalf("%s: expected error", tc.name)
			}
		})
	}
}

func TestLoadFromTouchpointFile(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "notepad.exe")
	if err := os.WriteFile(exe, []byte("bin"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := validConfig(exe, testHashFor(t, exe), dir)
	raw, _ := json.Marshal(map[string]any{"touchpoint_id": "win10-host", "desktop": cfg})
	path := filepath.Join(dir, "touchpoint.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadFromTouchpointFile(path)
	if err != nil || loaded.AllowedProcesses[0].ID != "notepad" {
		t.Fatalf("load: %v %+v", err, loaded)
	}
	rawOff, _ := json.Marshal(map[string]any{"desktop": map[string]any{"enabled": false}})
	offPath := filepath.Join(dir, "off.json")
	_ = os.WriteFile(offPath, rawOff, 0o644)
	if _, err := LoadFromTouchpointFile(offPath); err == nil {
		t.Fatal("disabled desktop config must be rejected")
	}
}
