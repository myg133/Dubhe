package touchpoint

import (
	"strings"
	"testing"

	"agentos/tool"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func contractTestEntry() tool.Entry {
	return tool.Entry{
		Name: "osops.test", Source: tool.Source{Kind: tool.SourceBuiltin, Name: tool.SourceNameOSOps},
		Description: "desc", InputSchema: `{"type":"object"}`, SideEffect: tool.SideEffectReadOnly,
		Sensitivity: "S1", Idempotent: true, Rollback: "none",
	}
}

func TestBuildBuiltinContractTighteningAndValidation(t *testing.T) {
	tp := &Touchpoint{cfg: &Config{ToolContracts: map[string]ToolContractConfig{
		"osops.test": {
			Permissions: []string{"osops.read"}, Sensitivity: "S2", SideEffect: "reversible_write",
			Idempotent: boolPointer(true), Rollback: "none", ToolVersion: "1.0.0", Tags: []string{"os"},
		},
	}}}
	c, err := tp.buildBuiltinContract(contractTestEntry())
	if err != nil {
		t.Fatal(err)
	}
	if c.SideEffect != pb.ToolContract_REVERSIBLE_WRITE || c.Sensitivity != "S2" || c.McpServer != "osops" || c.McpToolName != "osops.test" {
		t.Fatalf("tightened contract mismatch: %+v", c)
	}
	for _, sensitivity := range []string{"S0", "S9", "bogus"} {
		bad := &Touchpoint{cfg: &Config{ToolContracts: map[string]ToolContractConfig{
			"osops.test": {Sensitivity: sensitivity},
		}}}
		if _, err := bad.buildBuiltinContract(contractTestEntry()); err == nil || !strings.Contains(err.Error(), "invalid sensitivity") {
			t.Fatalf("invalid sensitivity %q must be rejected: %v", sensitivity, err)
		}
	}
	lower := &Touchpoint{cfg: &Config{ToolContracts: map[string]ToolContractConfig{
		"osops.test": {Sensitivity: "S1"},
	}}}
	higher := contractTestEntry()
	higher.Sensitivity = "S2"
	if _, err := lower.buildBuiltinContract(higher); err == nil || !strings.Contains(err.Error(), "cannot lower sensitivity") {
		t.Fatalf("lower sensitivity must be rejected: %v", err)
	}
	downgrade := &Touchpoint{cfg: &Config{ToolContracts: map[string]ToolContractConfig{
		"osops.test": {SideEffect: "read_only"},
	}}}
	writable := contractTestEntry()
	writable.SideEffect = tool.SideEffectReversibleWrite
	if _, err := downgrade.buildBuiltinContract(writable); err == nil || !strings.Contains(err.Error(), "cannot relax side_effect") {
		t.Fatalf("side_effect downgrade must be rejected: %v", err)
	}
	badSide := &Touchpoint{cfg: &Config{ToolContracts: map[string]ToolContractConfig{
		"osops.test": {SideEffect: "bogus"},
	}}}
	if _, err := badSide.buildBuiltinContract(contractTestEntry()); err == nil || !strings.Contains(err.Error(), "unknown side_effect") {
		t.Fatalf("invalid side_effect must be rejected: %v", err)
	}
	badDesc := contractTestEntry()
	badDesc.Sensitivity = "S9"
	if _, err := (&Touchpoint{cfg: &Config{}}).buildBuiltinContract(badDesc); err == nil || !strings.Contains(err.Error(), "invalid builtin sensitivity") {
		t.Fatalf("invalid descriptor sensitivity must be rejected: %v", err)
	}
}
