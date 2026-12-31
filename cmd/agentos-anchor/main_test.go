package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runCaptured(t *testing.T, args []string) (int, string, string) {
	t.Helper()
	oldOut, oldErr := os.Stdout, os.Stderr
	outFile, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	errFile, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = outFile
	os.Stderr = errFile
	code := run(args)
	os.Stdout = oldOut
	os.Stderr = oldErr
	outFile.Close()
	errFile.Close()
	outRaw, err := os.ReadFile(outFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	errRaw, err := os.ReadFile(errFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	return code, string(outRaw), string(errRaw)
}

func writeCLISkill(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"manifest.json": `{
  "skill_id": "cli.skill",
  "version": "1.0.0",
  "name": "cli skill",
  "purpose": "read only cli test skill",
  "summary": "read only cli test skill for anchor skill pack",
  "inputs": "none",
  "outputs": "demo summary",
  "side_effects": "只读，无副作用",
  "system": "cli",
  "permissions": ["cli.read"],
  "sensitivity": "S1",
  "bound_mcp_server": "cli",
  "bound_tools": ["cli.list"],
  "category": "cli",
  "tags": ["cli"],
  "procedure_file": "procedure.json"
}
`,
		"procedure.json": `{
  "steps": [
    {
      "tool": "cli.list",
      "params": {},
      "reason": "只读列出演示对象",
      "expected_impact": "只读，无副作用"
    }
  ]
}
`,
		"SKILL.md": "# Skill: cli.skill@1.0.0\n\n## 何时使用\n\n演示只读查询。\n\n## 输入\n\n无。\n\n## 流程\n\n1. 调用 `cli.list`。\n\n## 边界\n\n只读，无副作用。\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCLISkillPackVerifyKeygen(t *testing.T) {
	tmp := t.TempDir()
	skillDir := filepath.Join(tmp, "cli.skill", "1.0.0")
	writeCLISkill(t, skillDir)
	keyPath := filepath.Join(tmp, "publisher.key")
	code, out, errOut := runCaptured(t, []string{"skill", "keygen", "--out", keyPath, "--json"})
	if code != 0 {
		t.Fatalf("keygen failed code=%d out=%s err=%s", code, out, errOut)
	}
	var keyInfo struct {
		KeyID     string `json:"key_id"`
		PublicKey string `json:"public_key"`
	}
	if err := json.Unmarshal([]byte(out), &keyInfo); err != nil {
		t.Fatalf("parse keygen json: %v out=%s", err, out)
	}
	trustPath := filepath.Join(tmp, "trust.json")
	trust := map[string]any{
		"system_owner_keys": []any{map[string]any{
			"key_id": keyInfo.KeyID, "publisher_id": "dept-cli", "public_key": keyInfo.PublicKey,
		}},
		"shared_keys": []any{map[string]any{
			"key_id": keyInfo.KeyID, "publisher_id": "dept-cli", "public_key": keyInfo.PublicKey,
		}},
	}
	trustRaw, err := json.Marshal(trust)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(trustPath, trustRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	draftDir := filepath.Join(tmp, "draft-out")
	code, out, errOut = runCaptured(t, []string{"skill", "pack", skillDir, "--out", draftDir, "--unsigned", "--json"})
	if code != 0 || !strings.Contains(out, `"draft": true`) {
		t.Fatalf("draft pack failed code=%d out=%s err=%s", code, out, errOut)
	}
	draftTar := filepath.Join(draftDir, "cli.skill-1.0.0.tar.gz")
	code, out, _ = runCaptured(t, []string{"skill", "verify", draftTar, "--json"})
	if code != 1 || !strings.Contains(out, `"reason_code": "unsigned_draft"`) {
		t.Fatalf("draft verify not rejected: code=%d out=%s", code, out)
	}
	code, out, errOut = runCaptured(t, []string{"skill", "verify", draftDir, "--allow-draft", "--json"})
	if code != 1 || !strings.Contains(out, `"ok": false`) || !strings.Contains(out, `"trusted": false`) || !strings.Contains(out, `"structural_only": true`) {
		t.Fatalf("draft allow verify must be structural-only untrusted: code=%d out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = runCaptured(t, []string{"skill", "verify", draftDir, "--allow-draft"})
	if code != 1 || !strings.HasPrefix(strings.TrimSpace(out), "结构核验通过·未签名草稿·不可信") {
		t.Fatalf("draft allow text output must start with untrusted marker: code=%d out=%s err=%s", code, out, errOut)
	}
	code, out, _ = runCaptured(t, []string{"skill", "pack", skillDir, "--out", filepath.Join(tmp, "draft-spoof"), "--unsigned", "--publisher-id", "platform-official", "--json"})
	if code != 1 || !strings.Contains(out, `"reason_code": "draft_identity_conflict"`) {
		t.Fatalf("draft publisher spoof not rejected: code=%d out=%s", code, out)
	}

	ownerDir := filepath.Join(tmp, "owner-out")
	code, out, errOut = runCaptured(t, []string{
		"skill", "pack", skillDir, "--out", ownerDir, "--tier", "system-owner",
		"--key-file", keyPath, "--publisher-id", "dept-cli", "--trust", trustPath, "--json",
	})
	if code != 0 || !strings.Contains(out, `"trust_tier": "system-owner"`) {
		t.Fatalf("owner pack failed code=%d out=%s err=%s", code, out, errOut)
	}
	ownerTar := filepath.Join(ownerDir, "cli.skill-1.0.0.tar.gz")
	code, out, errOut = runCaptured(t, []string{"skill", "verify", ownerTar, "--trust", trustPath, "--json"})
	if code != 0 || !strings.Contains(out, `"archive_verified": true`) {
		t.Fatalf("owner verify failed code=%d out=%s err=%s", code, out, errOut)
	}

	sharedDir := filepath.Join(tmp, "shared-out")
	code, out, _ = runCaptured(t, []string{
		"skill", "pack", skillDir, "--out", sharedDir, "--tier", "shared",
		"--key-file", keyPath, "--publisher-id", "dept-cli", "--trust", trustPath, "--json",
	})
	if code != 1 || !strings.Contains(out, `"reason_code": "shared_review_missing"`) {
		t.Fatalf("shared missing review not rejected: code=%d out=%s", code, out)
	}
	code, out, errOut = runCaptured(t, []string{
		"skill", "pack", skillDir, "--out", sharedDir, "--tier", "shared",
		"--key-file", keyPath, "--publisher-id", "dept-cli", "--trust", trustPath,
		"--reviewer", "alice", "--reviewed-at-ms", "1700000000000", "--review-note", "reviewed", "--json",
	})
	if code != 0 {
		t.Fatalf("shared pack failed code=%d out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = runCaptured(t, []string{"skill", "verify", sharedDir, "--trust", trustPath, "--json"})
	if code != 0 || !strings.Contains(out, `"trust_tier": "shared"`) {
		t.Fatalf("shared verify failed code=%d out=%s err=%s", code, out, errOut)
	}

	code, out, _ = runCaptured(t, []string{
		"skill", "pack", skillDir, "--out", filepath.Join(tmp, "official-out"),
		"--tier", "official", "--key-file", keyPath, "--publisher-id", "platform-official", "--json",
	})
	if code != 1 || !strings.Contains(out, `"reason_code": "trust_root_mismatch"`) {
		t.Fatalf("official pack with non-root key not rejected: code=%d out=%s", code, out)
	}

	tampered := filepath.Join(tmp, "tampered-out")
	tamperedTar := filepath.Join(tampered, "cli.skill-1.0.0.tar.gz")
	tamperedManifest := filepath.Join(tampered, "pack-manifest.json")
	if err := os.MkdirAll(tampered, 0o755); err != nil {
		t.Fatal(err)
	}
	tarRaw, err := os.ReadFile(ownerTar)
	if err != nil {
		t.Fatal(err)
	}
	tarRaw[len(tarRaw)-1] ^= 0xff
	if err := os.WriteFile(tamperedTar, tarRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	manRaw, err := os.ReadFile(filepath.Join(ownerDir, "pack-manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tamperedManifest, manRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, _ = runCaptured(t, []string{"skill", "verify", tamperedTar, "--trust", trustPath, "--json"})
	if code != 1 || !strings.Contains(out, `"reason_code": "archive_digest_mismatch"`) {
		t.Fatalf("tampered archive not rejected: code=%d out=%s", code, out)
	}

	code, _, errOut = runCaptured(t, []string{"skill", "nope"})
	if code != 2 || !strings.Contains(errOut, "unknown subcommand") {
		t.Fatalf("unknown subcommand handling wrong: code=%d err=%s", code, errOut)
	}
}
