package builtin

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentos/osops"
	"agentos/tool"
)

func TestRegisteredOSOpsBuilderInjectedFailingSystemNoSubprocess(t *testing.T) {
	orig := osopsDefaultSystem
	osopsDefaultSystem = func() osops.System { return failingOSSystem{} }
	t.Cleanup(func() { osopsDefaultSystem = orig })
	trapDir := t.TempDir()
	marker := filepath.Join(trapDir, "executed")
	sanityDir := t.TempDir()
	sanityMarker := filepath.Join(sanityDir, "executed")
	sanityScript := "#!/bin/sh\necho x > \"" + sanityMarker + "\"\n"
	if err := os.WriteFile(filepath.Join(sanityDir, "systemctl"), []byte(sanityScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(filepath.Join(sanityDir, "systemctl")).CombinedOutput(); err != nil {
		t.Fatalf("trap sanity script failed: %v: %s", err, out)
	}
	if _, err := os.Stat(sanityMarker); err != nil {
		t.Fatalf("trap sanity script did not create marker: %v", err)
	}
	for _, name := range []string{"systemctl", "journalctl", "df", "free", "ps", "pacman"} {
		script := "#!/bin/sh\necho x > \"" + marker + "\"\n"
		if err := os.WriteFile(filepath.Join(trapDir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", trapDir)
	entries, err := Build(tool.SourceNameOSOps, GroupConfig{ReadOnly: true, AllowedUnits: []string{"cron.service"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 7 {
		t.Fatalf("expected 7 osops entries, got %d", len(entries))
	}
	argsByTool := map[string]map[string]any{
		"osops.query_journal":   {"unit": "cron.service"},
		"osops.unit_status":     {"unit": "cron.service"},
		"osops.failed_units":    {},
		"osops.host_status":     {},
		"osops.service_list":    {},
		"osops.disk_mem_status": {},
		"osops.pacman_query":    {"action": "installed"},
	}
	for _, entry := range entries {
		res, err := entry.Handler(context.Background(), tool.Request{ToolName: entry.Name, Args: argsByTool[entry.Name]})
		if err != nil {
			t.Fatalf("handler %s returned error instead of tool error: %v", entry.Name, err)
		}
		if !res.IsError || !strings.Contains(res.RawText(), "read failed") {
			t.Fatalf("handler %s must surface read failure as tool error: isError=%v text=%s", entry.Name, res.IsError, res.RawText())
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("builtin read-only path executed a subprocess")
	}
}
