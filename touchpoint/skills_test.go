package touchpoint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func demoSkillTools() map[string]*pb.ToolSchema {
	return map[string]*pb.ToolSchema{
		"alerting.get_alert":  {Name: "alerting.get_alert", InputSchema: `{}`, SideEffect: "READ_ONLY"},
		"alerting.get_ticket": {Name: "alerting.get_ticket", InputSchema: `{}`, SideEffect: "READ_ONLY"},
		"alerting.ack_ticket": {Name: "alerting.ack_ticket", InputSchema: `{}`, SideEffect: "REVERSIBLE_WRITE"},
	}
}

func verifyDoc(t *testing.T, pub []byte, doc *pb.SkillDocument) {
	t.Helper()
	if !doc.Found {
		t.Fatalf("skill doc not found: %s", doc.Error)
	}
	if err := sign.VerifySkillDocument(pub, doc); err != nil {
		t.Fatalf("skill document signature invalid: %v", err)
	}
	computed := sign.PackageDigest(doc.FileDigests)
	if computed != doc.Digest {
		t.Fatalf("package digest mismatch: computed %s doc %s", computed, doc.Digest)
	}
	foundMain := false
	for _, f := range doc.FileDigests {
		if f.Path == "SKILL.md" {
			foundMain = true
			if sign.FileSHA256Hex([]byte(doc.Content)) != f.Sha256 {
				t.Fatal("SKILL.md content digest mismatch")
			}
		}
	}
	if !foundMain {
		t.Fatal("SKILL.md digest missing")
	}
}

func TestSkillHistoryAndDigest(t *testing.T) {
	src := filepath.Join(t.TempDir(), "skills-src")
	copyTree(t, filepath.Join("..", "demo", "skills"), src)
	kp, _ := sign.GenerateKeyPair()
	sm := NewSkillManager(kp, filepath.Join(t.TempDir(), "skills-store"))
	if err := sm.LoadFromSource(src, map[string]string{"alert-triage": "1.0.0"}); err != nil {
		t.Fatalf("load skills: %v", err)
	}

	idx := sm.Index()
	if len(idx) != 1 || idx[0].SkillId != "alert-triage" || idx[0].Version != "1.0.0" {
		t.Fatalf("unexpected index: %+v", idx)
	}
	if len(idx[0].HistoryVersions) != 1 || idx[0].HistoryVersions[0] != "0.9.0" {
		t.Fatalf("history versions should be [0.9.0], got %v", idx[0].HistoryVersions)
	}
	if idx[0].Digest == "" || len(idx[0].BoundTools) != 3 {
		t.Fatalf("index missing digest/bound tools: %+v", idx[0])
	}

	sum := sm.Describe("req-1", "alert-triage", "")
	if !sum.Found || sum.Version != "1.0.0" || sum.Digest != idx[0].Digest {
		t.Fatalf("unexpected current summary: %+v", sum)
	}
	if err := sign.VerifySkillSummary(kp.Public, sum); err != nil {
		t.Fatalf("summary signature: %v", err)
	}

	doc := sm.Fetch("req-2", "alert-triage", "", idx[0].Digest, demoSkillTools())
	verifyDoc(t, kp.Public, doc)
	if doc.Version != "1.0.0" || doc.IsHistorical || doc.Digest != idx[0].Digest || len(doc.Tools) != 3 {
		t.Fatalf("unexpected current document: version=%s historical=%v tools=%d", doc.Version, doc.IsHistorical, len(doc.Tools))
	}

	bad := sm.Fetch("req-3", "alert-triage", "1.0.0", "sha256:deadbeef", demoSkillTools())
	if bad.Found || !strings.Contains(bad.Error, "digest mismatch") {
		t.Fatalf("expected digest mismatch rejection, got found=%v error=%s", bad.Found, bad.Error)
	}

	sumOld := sm.Describe("req-4", "alert-triage", "0.9.0")
	if !sumOld.Found || sumOld.Version != "0.9.0" || sumOld.Digest == idx[0].Digest {
		t.Fatalf("unexpected historical summary: %+v", sumOld)
	}
	if err := sign.VerifySkillSummary(kp.Public, sumOld); err != nil {
		t.Fatalf("historical summary signature: %v", err)
	}
	docOld := sm.Fetch("req-5", "alert-triage", "0.9.0", sumOld.Digest, demoSkillTools())
	verifyDoc(t, kp.Public, docOld)
	if !docOld.IsHistorical || docOld.Version != "0.9.0" || docOld.Digest != sumOld.Digest {
		t.Fatalf("unexpected historical document: version=%s historical=%v", docOld.Version, docOld.IsHistorical)
	}
	if !strings.Contains(docOld.Content, "历史版本") {
		t.Fatal("historical document content mismatch")
	}

	missing := sm.Describe("req-6", "alert-triage", "9.9.9")
	if missing.Found {
		t.Fatal("unknown version should not be found")
	}
	if err := sign.VerifySkillSummary(kp.Public, missing); err != nil {
		t.Fatalf("not-found summary should still be signed: %v", err)
	}

	oldDigest := idx[0].Digest
	newVer := filepath.Join(src, "alert-triage", "1.1.0")
	if err := os.MkdirAll(newVer, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"manifest.json", "procedure.json", "SKILL.md"} {
		b, err := os.ReadFile(filepath.Join(src, "alert-triage", "1.0.0", f))
		if err != nil {
			t.Fatal(err)
		}
		if f == "manifest.json" {
			b = []byte(strings.ReplaceAll(string(b), `"version": "1.0.0"`, `"version": "1.1.0"`))
		}
		if err := os.WriteFile(filepath.Join(newVer, f), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(src, "alert-triage", "1.0.0", "SKILL.md"), []byte("tampered upstream copy"), 0o644); err != nil {
		t.Fatal(err)
	}
	sm2 := NewSkillManager(kp, filepath.Join(t.TempDir(), "skills-store-2"))
	if err := sm2.LoadFromSource(src, map[string]string{"alert-triage": "1.0.0"}); err != nil {
		t.Fatalf("load skills v1: %v", err)
	}

	storeDir2 := sm2.storeDir
	if err := os.RemoveAll(storeDir2); err != nil {
		t.Fatal(err)
	}
	sm3 := NewSkillManager(kp, storeDir2)
	if err := sm3.LoadFromSource(src, map[string]string{"alert-triage": "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	if err := sm3.LoadFromSource(src, map[string]string{"alert-triage": "1.1.0"}); err != nil {
		t.Fatalf("load skills v2: %v", err)
	}
	idx3 := sm3.Index()
	if len(idx3) != 1 || idx3[0].Version != "1.1.0" {
		t.Fatalf("current should be 1.1.0, got %+v", idx3)
	}
	hist := strings.Join(idx3[0].HistoryVersions, ",")
	if hist != "0.9.0,1.0.0" {
		t.Fatalf("history should keep 0.9.0 and 1.0.0, got %s", hist)
	}

	doc10 := sm3.Fetch("req-7", "alert-triage", "1.0.0", "", demoSkillTools())
	if !doc10.Found || !doc10.IsHistorical {
		t.Fatalf("1.0.0 should be historical after 1.1.0 became current: %+v", doc10)
	}
	_ = oldDigest
	if doc10.Digest != sign.PackageDigest(doc10.FileDigests) {
		t.Fatal("historical 1.0.0 digest check failed")
	}
}

func writeEscapeSkill(t *testing.T, dir, manifest string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# skill"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSkillLoadRejectsEscapingManifestPaths(t *testing.T) {
	cases := []struct {
		name     string
		manifest string
		setup    func(t *testing.T, pkgDir, outsideDir string)
	}{
		{
			name:     "script_parent_traversal",
			manifest: `{"skill_id":"s","version":"1.0.0","bound_tools":["t"],"script_file":"../evil.wasm"}`,
		},
		{
			name:     "script_non_wasm_suffix",
			manifest: `{"skill_id":"s","version":"1.0.0","bound_tools":["t"],"script_file":"handler.bin"}`,
			setup: func(t *testing.T, pkgDir, outsideDir string) {
				if err := os.WriteFile(filepath.Join(pkgDir, "handler.bin"), []byte("not wasm"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:     "procedure_parent_traversal",
			manifest: `{"skill_id":"s","version":"1.0.0","bound_tools":["t"],"procedure_file":"../proc.json"}`,
		},
		{
			name:     "procedure_symlink_escape",
			manifest: `{"skill_id":"s","version":"1.0.0","bound_tools":["t"],"procedure_file":"procedure.json"}`,
			setup: func(t *testing.T, pkgDir, outsideDir string) {
				outside := filepath.Join(outsideDir, "proc.json")
				if err := os.WriteFile(outside, []byte("{}"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, filepath.Join(pkgDir, "procedure.json")); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			},
		},
		{
			name:     "script_symlink_escape",
			manifest: `{"skill_id":"s","version":"1.0.0","bound_tools":["t"],"script_file":"handler.wasm"}`,
			setup: func(t *testing.T, pkgDir, outsideDir string) {
				outside := filepath.Join(outsideDir, "evil.wasm")
				if err := os.WriteFile(outside, []byte("wasm"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, filepath.Join(pkgDir, "handler.wasm")); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			src := filepath.Join(base, "src")
			outsideDir := filepath.Join(base, "outside")
			if err := os.MkdirAll(outsideDir, 0o755); err != nil {
				t.Fatal(err)
			}
			pkgDir := filepath.Join(src, "s", "1.0.0")
			writeEscapeSkill(t, pkgDir, tc.manifest)
			if tc.setup != nil {
				tc.setup(t, pkgDir, outsideDir)
			}
			kp, _ := sign.GenerateKeyPair()
			sm := NewSkillManager(kp, filepath.Join(base, "store"))
			if err := sm.LoadFromSource(src, nil); err == nil {
				t.Fatalf("expected escaping manifest path to be rejected")
			}
		})
	}
}

func TestLoadPackageRejectsSymlinkFilesOutsidePackage(t *testing.T) {
	t.Run("default_procedure", func(t *testing.T) {
		base := t.TempDir()
		pkgDir := filepath.Join(base, "pkg")
		outsideDir := filepath.Join(base, "outside")
		if err := os.MkdirAll(outsideDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeEscapeSkill(t, pkgDir, `{"skill_id":"s","version":"1.0.0","bound_tools":["t"]}`)
		outside := filepath.Join(outsideDir, "proc.json")
		if err := os.WriteFile(outside, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(pkgDir, "procedure.json")); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		if _, err := loadPackage(pkgDir); err == nil {
			t.Fatalf("loadPackage accepted symlinked default procedure.json")
		}
	})
	t.Run("digest_walk_entry", func(t *testing.T) {
		base := t.TempDir()
		pkgDir := filepath.Join(base, "pkg")
		outsideDir := filepath.Join(base, "outside")
		if err := os.MkdirAll(outsideDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeEscapeSkill(t, pkgDir, `{"skill_id":"s","version":"1.0.0","bound_tools":["t"]}`)
		outside := filepath.Join(outsideDir, "secret.txt")
		if err := os.WriteFile(outside, []byte("outside"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(pkgDir, "note.txt")); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		if _, err := loadPackage(pkgDir); err == nil {
			t.Fatalf("loadPackage accepted symlinked package entry in digest walk")
		}
	})
}
