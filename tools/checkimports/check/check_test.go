package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEvaluateRules(t *testing.T) {
	module := "agentos"
	cases := []struct {
		name    string
		pkgs    []Package
		wantMin int
		wantSub string
	}{
		{
			name:    "core_direct_demo",
			pkgs:    []Package{{ImportPath: "agentos/core/app", Deps: []string{"agentos/demo/system", "fmt"}}},
			wantMin: 1,
			wantSub: "agentos/demo/system",
		},
		{
			name:    "core_transitive_touchpoint",
			pkgs:    []Package{{ImportPath: "agentos/core/gateway", Deps: []string{"agentos/touchpoint", "context"}}},
			wantMin: 1,
			wantSub: "agentos/touchpoint",
		},
		{
			name:    "inference_store",
			pkgs:    []Package{{ImportPath: "agentos/core/inference", Deps: []string{"agentos/core/store"}}},
			wantMin: 1,
			wantSub: "inference may only depend on core/config",
		},
		{
			name:    "inference_clean",
			pkgs:    []Package{{ImportPath: "agentos/core/inference", Deps: []string{"agentos/core/config", "context"}}},
			wantMin: 0,
		},
		{
			name:    "touchpoint_core",
			pkgs:    []Package{{ImportPath: "agentos/touchpoint", Deps: []string{"agentos/core/store"}}},
			wantMin: 1,
			wantSub: "touchpoint package must not depend on agentos/core/store",
		},
		{
			name:    "demo_core",
			pkgs:    []Package{{ImportPath: "agentos/demo/system", Deps: []string{"agentos/core/config"}}},
			wantMin: 1,
			wantSub: "demo package must not depend on",
		},
		{
			name:    "shared_core",
			pkgs:    []Package{{ImportPath: "agentos/shared/sign", Deps: []string{"agentos/core/store"}}},
			wantMin: 1,
			wantSub: "shared package may only depend on proto",
		},
		{
			name:    "core_simcloud",
			pkgs:    []Package{{ImportPath: "agentos/core/app", Deps: []string{"agentos/simcloud"}}},
			wantMin: 1,
			wantSub: "core package must not depend on agentos/simcloud",
		},
		{
			name:    "touchpoint_simcloud",
			pkgs:    []Package{{ImportPath: "agentos/touchpoint", Deps: []string{"agentos/simcloud"}}},
			wantMin: 1,
			wantSub: "touchpoint package must not depend on agentos/simcloud",
		},
		{
			name:    "simcloud_core",
			pkgs:    []Package{{ImportPath: "agentos/simcloud/mcpserver", Deps: []string{"agentos/core/store"}}},
			wantMin: 1,
			wantSub: "simcloud package must not depend on agentos/core/store",
		},
		{
			name:    "simcloud_other",
			pkgs:    []Package{{ImportPath: "agentos/simcloud", Deps: []string{"agentos/osops"}}},
			wantMin: 1,
			wantSub: "simcloud package may only depend on shared and simcloud",
		},
		{
			name:    "simcloud_clean",
			pkgs:    []Package{{ImportPath: "agentos/simcloud/mcpserver", Deps: []string{"agentos/simcloud", "agentos/shared/obs", "net/http"}}},
			wantMin: 0,
		},
		{
			name:    "shared_proto_clean",
			pkgs:    []Package{{ImportPath: "agentos/shared/sign", Deps: []string{"agentos/proto/touchpoint/v1", "crypto/ed25519"}}},
			wantMin: 0,
		},
		{
			name:    "shared_generated_proto_clean",
			pkgs:    []Package{{ImportPath: "agentos/shared/sign", Deps: []string{"agentos/var/gen/proto/touchpoint/v1", "crypto/ed25519"}}},
			wantMin: 0,
		},
		{
			name:    "core_generated_proto_clean",
			pkgs:    []Package{{ImportPath: "agentos/core/store", Deps: []string{"agentos/var/gen/proto/touchpoint/v1", "context"}}},
			wantMin: 0,
		},
		{
			name:    "generated_proto_shared",
			pkgs:    []Package{{ImportPath: "agentos/var/gen/proto/touchpoint/v1", Deps: []string{"agentos/shared/sign"}}},
			wantMin: 1,
			wantSub: "proto package must not depend on agentos/shared/sign",
		},
		{
			name:    "shared_generated_proto_other_pkg",
			pkgs:    []Package{{ImportPath: "agentos/shared/sign", Deps: []string{"agentos/var/gen/other"}}},
			wantMin: 1,
			wantSub: "shared package may only depend on proto within module",
		},
		{
			name:    "northbound_bridge",
			pkgs:    []Package{{ImportPath: "agentos/northbound", Deps: []string{"agentos/core/bridge"}}},
			wantMin: 1,
			wantSub: "northbound package may only depend on core/hub",
		},
		{
			name:    "northbound_situation",
			pkgs:    []Package{{ImportPath: "agentos/northbound/situation_memory_rest", Deps: []string{"agentos/core/situation"}}},
			wantMin: 1,
			wantSub: "northbound package may only depend on core/hub",
		},
		{
			name:    "northbound_scripts",
			pkgs:    []Package{{ImportPath: "agentos/northbound", Deps: []string{"agentos/scripts/e2e/harness"}}},
			wantMin: 1,
			wantSub: "northbound package may only depend on core/hub",
		},
		{
			name: "northbound_hub_clean",
			pkgs: []Package{{
				ImportPath: "agentos/northbound",
				Deps:       []string{"agentos/core/hub", "agentos/shared/identity", "agentos/var/gen/proto/touchpoint/v1", "agentos/northbound/adapters/a2a"},
			}},
			wantMin: 0,
		},
		{
			name:    "core_northbound",
			pkgs:    []Package{{ImportPath: "agentos/core/hub", Deps: []string{"agentos/northbound"}}},
			wantMin: 1,
			wantSub: "core package other than core/app must not depend on agentos/northbound",
		},
		{
			name:    "core_app_northbound_clean",
			pkgs:    []Package{{ImportPath: "agentos/core/app", Deps: []string{"agentos/northbound", "agentos/core/hub"}}},
			wantMin: 0,
		},
		{
			name:    "core_dep_app",
			pkgs:    []Package{{ImportPath: "agentos/core/hub", Deps: []string{"agentos/core/app"}}},
			wantMin: 1,
			wantSub: "core package must not depend on core/app",
		},
		{
			name:    "core_cmd",
			pkgs:    []Package{{ImportPath: "agentos/core/hub", Deps: []string{"agentos/cmd/agentd"}}},
			wantMin: 1,
			wantSub: "core package must not depend on agentos/cmd/agentd",
		},
		{
			name: "clean_graph",
			pkgs: []Package{
				{ImportPath: "agentos/core/app", Deps: []string{"agentos/core/store", "agentos/core/inference"}},
				{ImportPath: "agentos/core/store", Deps: []string{"context"}},
				{ImportPath: "agentos/touchpoint", Deps: []string{"agentos/shared/sign", "agentos/var/gen/proto/touchpoint/v1"}},
			},
			wantMin: 0,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Evaluate(c.pkgs, module)
			if len(got) < c.wantMin {
				t.Fatalf("want at least %d violations, got %d: %v", c.wantMin, len(got), got)
			}
			if c.wantMin == 0 {
				if len(got) != 0 {
					t.Fatalf("expected no violations, got %v", got)
				}
				return
			}
			found := false
			for _, v := range got {
				if strings.Contains(v.String(), c.wantSub) {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected violation containing %q, got %v", c.wantSub, got)
			}
		})
	}
}

func writeTempFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanCoreIdentifiers(t *testing.T) {
	root := t.TempDir()
	writeTempFile(t, root, "core/app/bad.go", "package app\n\nconst service = \"alerting\"\n")
	writeTempFile(t, root, "core/app/clean.go", "package app\n\nconst ticket = \"ApprovalTicket\"\nconst url = \"https://example.com//path\"\n")
	writeTempFile(t, root, "core/app/comment_only.go", "package app\n\n// demo alerting\nconst value = 1\n")
	vs, err := ScanCoreIdentifiers(root, "agentos")
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 1 {
		t.Fatalf("want 1 violation, got %d: %v", len(vs), vs)
	}
	if !strings.Contains(vs[0].String(), "core/app/bad.go:3") {
		t.Fatalf("unexpected violation: %s", vs[0].String())
	}
}

func TestRunDetectsFixtureModuleViolation(t *testing.T) {
	root := t.TempDir()
	writeTempFile(t, root, "go.mod", "module agentos\n\ngo 1.24\n")
	writeTempFile(t, root, "demo/system/system.go", "package system\n\nfunc Name() string { return \"demo\" }\n")
	writeTempFile(t, root, "core/app/app.go", "package app\n\nimport \"agentos/demo/system\"\n\nfunc Call() string { return system.Name() }\n")
	vs, count, err := Run(root)
	if err != nil {
		t.Fatal(err)
	}
	if count == 0 {
		t.Fatal("expected module packages")
	}
	if len(vs) == 0 {
		t.Fatal("expected violation for core importing demo")
	}
	found := false
	for _, v := range vs {
		if v.Kind == "dependency" && strings.Contains(v.String(), "agentos/demo/system") {
			found = true
		}
	}
	if !found {
		t.Fatalf("dependency violation not reported: %v", vs)
	}
}

func TestRunCleanFixtureModulePasses(t *testing.T) {
	root := t.TempDir()
	writeTempFile(t, root, "go.mod", "module agentos\n\ngo 1.24\n")
	writeTempFile(t, root, "core/app/app.go", "package app\n\nfunc Value() int { return 1 }\n")
	vs, _, err := Run(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 0 {
		t.Fatalf("expected clean module, got %v", vs)
	}
}

func TestCurrentRepoPasses(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	vs, _, err := Run(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 0 {
		t.Fatalf("current repository has violations: %v", vs)
	}
}
