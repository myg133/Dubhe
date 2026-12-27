package touchpoint

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func writeMetadataSkill(t *testing.T, root, category string, tags, triggers []string) {
	t.Helper()
	dir := filepath.Join(root, "s", "1.0.0")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{
		"skill_id": "s", "version": "1.0.0", "name": "n", "purpose": "p", "summary": "sum",
		"bound_tools": []string{"svc.read_item"},
		"category":    category, "tags": tags, "triggers": triggers,
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# skill"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestR03SkillMetadataIndexSummaryAndValidation(t *testing.T) {
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "src")
	writeMetadataSkill(t, src, "incident", []string{"p1", "告警"}, []string{"triage", "告警"})
	sm := NewSkillManager(kp, filepath.Join(t.TempDir(), "store"))
	if err := sm.LoadFromSource(src, map[string]string{"s": "1.0.0"}); err != nil {
		t.Fatalf("load metadata skill: %v", err)
	}
	idx := sm.Index()
	if len(idx) != 1 {
		t.Fatalf("index len=%d", len(idx))
	}
	si := idx[0]
	if si.Category != "incident" || strings.Join(si.Tags, ",") != "p1,告警" || strings.Join(si.Triggers, ",") != "triage,告警" {
		t.Fatalf("index metadata mismatch: %+v", si)
	}
	if len(si.BoundTools) != 1 || si.BoundTools[0] != "svc.read_item" || si.Digest == "" {
		t.Fatalf("index bound tools/digest changed: %+v", si)
	}
	sum := sm.Describe("req-r03", "s", "")
	if !sum.Found || sum.Category != "incident" || strings.Join(sum.Tags, ",") != "p1,告警" || strings.Join(sum.Triggers, ",") != "triage,告警" {
		t.Fatalf("summary metadata mismatch: %+v", sum)
	}
	if err := sign.VerifySkillSummary(kp.Public, sum); err != nil {
		t.Fatalf("summary signature: %v", err)
	}
	tampered := proto.Clone(sum).(*pb.SkillSummary)
	tampered.Category = "other"
	if err := sign.VerifySkillSummary(kp.Public, tampered); err == nil {
		t.Fatal("summary signature must cover category")
	}
	legacySrc := filepath.Join(t.TempDir(), "legacy-src")
	writeMetadataSkill(t, legacySrc, "", nil, nil)
	smLegacy := NewSkillManager(kp, filepath.Join(t.TempDir(), "legacy-store"))
	if err := smLegacy.LoadFromSource(legacySrc, map[string]string{"s": "1.0.0"}); err != nil {
		t.Fatalf("load legacy skill: %v", err)
	}
	legacyIdx := smLegacy.Index()
	if len(legacyIdx) != 1 || legacyIdx[0].Category != "" || len(legacyIdx[0].Tags) != 0 || len(legacyIdx[0].Triggers) != 0 {
		t.Fatalf("legacy skill metadata should stay empty: %+v", legacyIdx)
	}
	legacySum := smLegacy.Describe("req-legacy", "s", "")
	if !legacySum.Found || legacySum.Category != "" || len(legacySum.Tags) != 0 || len(legacySum.Triggers) != 0 {
		t.Fatalf("legacy summary metadata should stay empty: %+v", legacySum)
	}
	if err := sign.VerifySkillSummary(kp.Public, legacySum); err != nil {
		t.Fatalf("legacy summary signature: %v", err)
	}
	if len(legacySum.BoundTools) != 1 || legacySum.BoundTools[0] != "svc.read_item" {
		t.Fatalf("legacy bound tools changed: %+v", legacySum.BoundTools)
	}
	many := make([]string, 33)
	for i := range many {
		many[i] = "tag"
	}
	invalidCases := []struct {
		name     string
		category string
		tags     []string
		triggers []string
	}{
		{"category_space", "bad category", nil, nil},
		{"category_slash", "bad/category", nil, nil},
		{"category_long", strings.Repeat("a", 65), nil, nil},
		{"tag_empty", "", []string{""}, nil},
		{"tag_space", "", []string{"bad tag"}, nil},
		{"tag_leading_sep", "", []string{"-bad"}, nil},
		{"tag_long", "", []string{strings.Repeat("a", 65)}, nil},
		{"tags_too_many", "", many, nil},
		{"trigger_control", "", nil, []string{"bad\ntrigger"}},
		{"triggers_too_many", "", nil, many},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "src")
			writeMetadataSkill(t, root, tc.category, tc.tags, tc.triggers)
			mgr := NewSkillManager(kp, filepath.Join(t.TempDir(), "store"))
			if err := mgr.LoadFromSource(root, nil); err == nil {
				t.Fatalf("invalid metadata accepted: %+v", tc)
			}
		})
	}
}

func TestR03TouchpointConfigToolMetadataValidation(t *testing.T) {
	base := func() *Config {
		cfg := &Config{
			TouchpointID: "tp-r03", OwnerDept: "it-ops", CoreAddr: "127.0.0.1:7443",
			DataDir: t.TempDir(), MCPServerURL: "http://127.0.0.1:1/mcp",
			Transport: TransportConfig{Mode: "dev_plaintext"},
			Sources:   []SourceConfig{{Source: "src"}},
		}
		cfg.ApplyDefaults()
		return cfg
	}
	valid := base()
	valid.ToolContracts = map[string]ToolContractConfig{
		"svc.read_item": {Permissions: []string{"svc.read"}, Sensitivity: "S1", Rollback: "none", ToolVersion: "1.2.3-rc.1+build.5", Tags: []string{"read", "告警"}},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid tool metadata rejected: %v", err)
	}
	many := make([]string, 33)
	for i := range many {
		many[i] = "tag"
	}
	invalid := []struct {
		name string
		tc   ToolContractConfig
	}{
		{"version_short", ToolContractConfig{ToolVersion: "1.2"}},
		{"version_prefix", ToolContractConfig{ToolVersion: "v1.2.3"}},
		{"version_long", ToolContractConfig{ToolVersion: "1.0.0+" + strings.Repeat("a", 60)}},
		{"version_prerelease_leading_zero", ToolContractConfig{ToolVersion: "1.2.3-01"}},
		{"tag_empty", ToolContractConfig{Tags: []string{""}}},
		{"tag_space", ToolContractConfig{Tags: []string{"bad tag"}}},
		{"tag_leading_sep", ToolContractConfig{Tags: []string{"-bad"}}},
		{"tag_long", ToolContractConfig{Tags: []string{strings.Repeat("a", 65)}}},
		{"tags_too_many", ToolContractConfig{Tags: many}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base()
			cfg.ToolContracts = map[string]ToolContractConfig{"svc.read_item": tc.tc}
			if err := cfg.Validate(); err == nil {
				t.Fatalf("invalid tool metadata accepted: %+v", tc)
			}
		})
	}
}
