package touchpoint

import (
	"strings"
	"testing"

	"agentos/tool"
)

func TestBuiltinContractTighteningPermissionsTagsRollbackVersionIdempotent(t *testing.T) {
	base := tool.Entry{
		Name: "simcloud.instance_create", Source: tool.Source{Kind: tool.SourceBuiltin, Name: tool.SourceNameSimcloud},
		Description: "desc", InputSchema: `{"type":"object"}`, SideEffect: tool.SideEffectReversibleWrite,
		Sensitivity: "S1", Permissions: []string{"simcloud.base"}, Idempotent: false, Rollback: "manual", ToolVersion: "1.0.0",
		Tags: []string{"simcloud"},
	}
	cases := []struct {
		name string
		cc   ToolContractConfig
		want string
	}{
		{"drop_permission", ToolContractConfig{Permissions: []string{"simcloud.other"}, Tags: []string{"simcloud"}}, "cannot drop"},
		{"drop_tag", ToolContractConfig{Permissions: []string{"simcloud.base"}, Tags: []string{"other"}}, "cannot remove"},
		{"duplicate_tag", ToolContractConfig{Tags: []string{"simcloud", "simcloud"}}, "duplicate"},
		{"invalid_permission", ToolContractConfig{Permissions: []string{"bad policy"}, Tags: []string{"simcloud"}}, "permissions invalid"},
		{"relax_idempotent", ToolContractConfig{Permissions: []string{"simcloud.base"}, Idempotent: boolPointer(true), Tags: []string{"simcloud"}}, "cannot relax idempotent"},
		{"weaken_rollback", ToolContractConfig{Permissions: []string{"simcloud.base"}, Rollback: "none", Tags: []string{"simcloud"}}, "cannot weaken"},
		{"change_version", ToolContractConfig{Permissions: []string{"simcloud.base"}, ToolVersion: "2.0.0", Tags: []string{"simcloud"}}, "cannot change tool_version"},
		{"lower_sensitivity_s0", ToolContractConfig{Permissions: []string{"simcloud.base"}, Sensitivity: "S0", Tags: []string{"simcloud"}}, "invalid sensitivity"},
	}
	for _, tc := range cases {
		tp := &Touchpoint{cfg: &Config{ToolContracts: map[string]ToolContractConfig{base.Name: tc.cc}}}
		if _, err := tp.buildBuiltinContract(base); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: error=%v want %s", tc.name, err, tc.want)
		}
	}
	tight := ToolContractConfig{
		Permissions: []string{"simcloud.base", "simcloud.extra"}, Sensitivity: "S2", SideEffect: "irreversible_write",
		Idempotent: boolPointer(false), Rollback: "restore snapshot", ToolVersion: "1.0.0", Tags: []string{"simcloud", "extra"},
	}
	tp := &Touchpoint{cfg: &Config{ToolContracts: map[string]ToolContractConfig{base.Name: tight}}}
	c, err := tp.buildBuiltinContract(base)
	if err != nil {
		t.Fatalf("tightened builtin contract rejected: %v", err)
	}
	if len(c.Permissions) != 2 || len(c.Tags) != 2 || c.Sensitivity != "S2" || c.SideEffect.String() != "IRREVERSIBLE_WRITE" || c.Rollback != "restore snapshot" || c.ToolVersion != "1.0.0" || c.Idempotent {
		t.Fatalf("tightened builtin contract mismatch: %+v", c)
	}
	s0Base := base
	s0Base.Sensitivity = "S0"
	s0Tp := &Touchpoint{cfg: &Config{ToolContracts: map[string]ToolContractConfig{s0Base.Name: {Permissions: []string{"simcloud.base"}, Sensitivity: "S0", Tags: []string{"simcloud"}}}}}
	c, err = s0Tp.buildBuiltinContract(s0Base)
	if err != nil || c.Sensitivity != "S0" {
		t.Fatalf("S0 baseline with S0 config must stay valid: %+v err=%v", c, err)
	}
}
