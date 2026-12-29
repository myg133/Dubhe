package tests

import (
	"context"
	"strings"
	"testing"

	"agentos/core/config"
	"agentos/core/hub"
)

func TestR17ReadonlyCheckConfigDrivenAndUnconfigured(t *testing.T) {
	cfg := baseCoreConfig(t)
	svc := hub.NewService(hub.Deps{Cfg: cfg})
	ident := hub.Identity{Subject: "owner", DeptID: "it-ops", Roles: []string{"platform_ops"}, Scope: []string{"*"}, MaxSensitivity: "S3"}
	cfg.Security.Control.ReadonlyCheck = config.ReadonlyCheckSecurity{}
	_, herr := svc.ReadonlyCheck(context.Background(), ident, "task-x", "")
	if herr == nil || herr.Code != hub.CodeUnsupportedType || !strings.Contains(herr.Message, "not configured") {
		t.Fatalf("unconfigured readonly check must fail closed: %+v", herr)
	}
	cfg.Security.Control.ReadonlyCheck = config.ReadonlyCheckSecurity{Enabled: true, ToolSuffixes: []string{".get_ticket"}, ParamField: "ticket_id"}
	if err := cfg.ValidateSecurity(); err != nil {
		t.Fatalf("valid readonly check config rejected: %v", err)
	}
	cfg.Security.Control.ReadonlyCheck = config.ReadonlyCheckSecurity{Enabled: true}
	if err := cfg.ValidateSecurity(); err == nil {
		t.Fatalf("enabled readonly check without suffixes/param must be rejected")
	}
}
