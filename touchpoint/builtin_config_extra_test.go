package touchpoint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentos/desktop"
	"agentos/tool"
)

func TestBuiltinDesktopConfigRequiresDesktopBlock(t *testing.T) {
	cfg := toolSourceBaseConfig(t)
	cfg.BuiltinTools = BuiltinToolsConfig{"desktop": {Enabled: true}}
	assertCFG32(t, cfg.Validate(), "requires desktop.enabled")

	dir := t.TempDir()
	exe := filepath.Join(dir, "notepad.exe")
	if err := os.WriteFile(exe, []byte("bin"), 0o644); err != nil {
		t.Fatal(err)
	}
	hash, err := desktop.DefaultHashFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	dcfg := desktop.Config{
		Enabled: true,
		AllowedProcesses: []desktop.AllowedProcess{{
			ID: "notepad", ExePath: exe, SHA256: hash,
		}},
		RegionLock:     desktop.RegionLockConfig{Mode: "window"},
		Screenshot:     desktop.ScreenshotConfig{OutsidePolicy: "mosaic", MaskStrength: 16, TempTTLMs: 60000, MaxPixels: 1920, OutputDir: filepath.Join(dir, "shots")},
		LocalRateLimit: desktop.LocalRateLimitConfig{PerMinute: 30, MaxConcurrent: 1},
		DesktopEstop:   desktop.DesktopEstopConfig{LatchFile: filepath.Join(dir, "estop.latch")},
		AuditFile:      filepath.Join(dir, "audit.jsonl"),
	}
	valid := toolSourceBaseConfig(t)
	valid.Desktop = dcfg
	valid.BuiltinTools = BuiltinToolsConfig{"desktop": {Enabled: true, ReadOnly: boolPointer(false), WriteTools: []string{"desktop.mouse_click"}}}
	if !tool.BuiltinGroupRegistered("desktop") {
		t.Skip("desktop builtin group is not registered on this platform")
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid builtin desktop config rejected: %v", err)
	}
	writeListOnly := toolSourceBaseConfig(t)
	writeListOnly.Desktop = dcfg
	writeListOnly.BuiltinTools = BuiltinToolsConfig{"desktop": {Enabled: true, WriteTools: []string{"desktop.mouse_click"}}}
	if err := writeListOnly.Validate(); err != nil {
		t.Fatalf("explicit write_tools without read_only must validate: %v", err)
	}
	if gc := toBuiltinGroupConfig(writeListOnly.BuiltinTools["desktop"]); gc.ReadOnly {
		t.Fatal("explicit write_tools must enable write selection")
	}
	conflictReadOnly := toolSourceBaseConfig(t)
	conflictReadOnly.Desktop = dcfg
	conflictReadOnly.BuiltinTools = BuiltinToolsConfig{"desktop": {Enabled: true, ReadOnly: boolPointer(true), WriteTools: []string{"desktop.mouse_click"}}}
	if err := conflictReadOnly.Validate(); err == nil || !strings.Contains(err.Error(), "conflicts with read_only=true") {
		t.Fatalf("explicit read_only=true with write_tools must fail: %v", err)
	}
	badWrite := toolSourceBaseConfig(t)
	badWrite.Desktop = dcfg
	badWrite.BuiltinTools = BuiltinToolsConfig{"desktop": {Enabled: true, ReadOnly: boolPointer(false), WriteTools: []string{"desktop.exec"}}}
	err = badWrite.Validate()
	if err == nil || !strings.Contains(err.Error(), "unsupported write tool") {
		t.Fatalf("unknown desktop write tool must fail validation: %v", err)
	}
	badDesktop := toolSourceBaseConfig(t)
	badDesktop.Desktop = desktop.Config{Enabled: true}
	badDesktop.BuiltinTools = BuiltinToolsConfig{"desktop": {Enabled: true}}
	err = badDesktop.Validate()
	if err == nil || !strings.Contains(err.Error(), "ERR-CFG-32") {
		t.Fatalf("invalid desktop block with builtin desktop must fail validation: %v", err)
	}
	relaxed := toolSourceBaseConfig(t)
	relaxed.Desktop = dcfg
	relaxed.BuiltinTools = BuiltinToolsConfig{"desktop": {Enabled: true, ReadOnly: boolPointer(false), WriteTools: []string{"desktop.mouse_click"}}}
	relaxed.ToolContracts = map[string]ToolContractConfig{"desktop.mouse_click": {Sensitivity: "S1", SideEffect: "reversible_write"}}
	if err := relaxed.Validate(); err != nil {
		t.Fatalf("relaxed contract config passes schema validation until startup: %v", err)
	}
	if _, err := New(relaxed); err == nil || !strings.Contains(err.Error(), "cannot lower sensitivity") || !strings.Contains(err.Error(), "ERR-CFG-32") || !isToolSourceConfigError(err) {
		t.Fatalf("relaxed builtin contract must be rejected at startup with ERR-CFG-32: %v", err)
	}
}
