package touchpoint

import (
	"strings"
	"testing"
)

func TestValidateAbsPathTokenRejectsControlChars(t *testing.T) {
	valid := toolSourceBaseConfig(t)
	if err := valid.Validate(); err != nil {
		t.Fatalf("baseline config invalid: %v", err)
	}
	badPaths := []string{
		"/tmp/a\nb",
		"/tmp/a\tb",
		"/tmp/a\rb",
		"/tmp/a\x1fb",
		"/tmp/a\x7fb",
	}
	for _, p := range badPaths {
		cfg := toolSourceBaseConfig(t)
		cfg.BuiltinTools = BuiltinToolsConfig{"osops": {AllowedLogs: []string{p}}}
		err := cfg.Validate()
		if err == nil || !strings.Contains(err.Error(), "ERR-CFG-32") || !strings.Contains(err.Error(), "invalid path") {
			t.Fatalf("control-char path %q must be rejected: %v", p, err)
		}
		irCfg := toolSourceBaseConfig(t)
		irCfg.IRTools = IRToolsConfig{AllowedPaths: []string{p}}
		err = irCfg.Validate()
		if err == nil || !strings.Contains(err.Error(), "ERR-CFG-32") || !strings.Contains(err.Error(), "invalid path") {
			t.Fatalf("ir control-char path %q must be rejected: %v", p, err)
		}
	}
	stateCfg := toolSourceBaseConfig(t)
	stateCfg.BuiltinTools = BuiltinToolsConfig{"osops": {StateFile: "/tmp/state\n.json"}}
	if err := stateCfg.Validate(); err == nil || !strings.Contains(err.Error(), "state_file") {
		t.Fatalf("control-char state_file must be rejected: %v", err)
	}
}

func TestToBuiltinGroupConfigPreservesNilVsEmpty(t *testing.T) {
	if got := cloneStringSlice(nil); got != nil {
		t.Fatalf("nil slice must remain nil: %#v", got)
	}
	empty := cloneStringSlice([]string{})
	if empty == nil || len(empty) != 0 {
		t.Fatalf("empty non-nil slice must remain non-nil: %#v", empty)
	}
	srcUnits := []string{"cron.service"}
	cfg := toBuiltinGroupConfig(BuiltinToolGroupConfig{
		AllowedLogs:     []string{},
		AllowedServices: nil,
		AllowedUnits:    srcUnits,
	})
	if cfg.AllowedLogs == nil || len(cfg.AllowedLogs) != 0 {
		t.Fatalf("empty allowed_logs lost nil distinction: %#v", cfg.AllowedLogs)
	}
	if cfg.AllowedServices != nil {
		t.Fatalf("nil allowed_services must stay nil: %#v", cfg.AllowedServices)
	}
	if len(cfg.AllowedUnits) != 1 || cfg.AllowedUnits[0] != "cron.service" {
		t.Fatalf("allowed_units clone mismatch: %#v", cfg.AllowedUnits)
	}
	cfg.AllowedUnits[0] = "mutated"
	if srcUnits[0] != "cron.service" {
		t.Fatal("clone must not alias source slice")
	}
}
