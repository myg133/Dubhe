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
