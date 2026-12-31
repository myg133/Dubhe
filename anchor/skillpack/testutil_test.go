package skillpack

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

func writeValidSkill(t *testing.T, root, skillID, version, suffix string) string {
	t.Helper()
	dir := filepath.Join(root, skillID, version)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := map[string]any{
		"skill_id":         skillID,
		"version":          version,
		"name":             "demo skill",
		"purpose":          "read only demo skill for pack tests",
		"summary":          "read only demo skill used by anchor skill pack tests",
		"inputs":           "none",
		"outputs":          "demo list summary",
		"side_effects":     "只读，无副作用",
		"system":           "demo",
		"permissions":      []string{"demo.read"},
		"sensitivity":      "S1",
		"bound_mcp_server": "demo",
		"bound_tools":      []string{"demo.list"},
		"category":         "demo",
		"tags":             []string{"demo"},
		"procedure_file":   "procedure.json",
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), append(raw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	procedure := map[string]any{
		"steps": []any{
			map[string]any{
				"tool":            "demo.list",
				"params":          map[string]any{},
				"reason":          "只读列出演示对象",
				"expected_impact": "只读，无副作用",
			},
		},
	}
	procRaw, err := json.MarshalIndent(procedure, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "procedure.json"), append(procRaw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	md := "# Skill: " + skillID + "@" + version + "\n\n## 何时使用\n\n演示只读查询。\n\n## 输入\n\n无。\n\n## 流程\n\n1. 调用 `demo.list`。\n\n## 边界\n\n只读，无副作用。\n" + suffix
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func testKey(t *testing.T, dir, name string) *PublisherKey {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := SaveKeyFile(path, priv, pub); err != nil {
		t.Fatal(err)
	}
	return &PublisherKey{Private: priv, Public: pub, KeyID: KeyIDForPublicKey(pub)}
}

func trustKeyOf(p *PublisherKey, publisher string) TrustKey {
	return TrustKey{
		KeyID:       p.KeyID,
		PublisherID: publisher,
		PublicKey:   base64.StdEncoding.EncodeToString(p.Public),
	}
}

func writeTrustFile(t *testing.T, path string, owners, shared []TrustKey, pins map[string]string) string {
	t.Helper()
	raw, err := json.MarshalIndent(TrustStore{
		SystemOwnerKeys: owners,
		SharedKeys:      shared,
		PinnedDigests:   pins,
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func expectCode(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error code %s, got nil", want)
	}
	if got := ErrorCode(err); got != want {
		t.Fatalf("expected code %s, got %s (%v)", want, got, err)
	}
}

func mustPack(t *testing.T, opts PackOptions) *PackResult {
	t.Helper()
	res, err := Pack(opts)
	if err != nil {
		t.Fatalf("pack failed: %v", err)
	}
	if res == nil || !res.OK {
		t.Fatalf("pack returned non-ok result: %+v", res)
	}
	return res
}

func mustVerify(t *testing.T, opts VerifyOptions) *VerifyResult {
	t.Helper()
	res, err := Verify(opts)
	if err != nil {
		t.Fatalf("verify failed: %v", err)
	}
	if res == nil || !res.OK {
		t.Fatalf("verify returned non-ok result: %+v", res)
	}
	return res
}

func readManifestFile(t *testing.T, path string) *Manifest {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m, err := decodeStrictManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func readArchiveEntries(t *testing.T, path string) map[string][]byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := parseDeterministicArchive(raw)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func mapToTarFiles(entries map[string][]byte) []packageFile {
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	files := make([]packageFile, 0, len(names))
	for _, name := range names {
		files = append(files, packageFile{Path: name, Data: entries[name]})
	}
	return files
}

func archiveFromMap(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	raw, err := buildDeterministicArchive(mapToTarFiles(entries))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

type rawEntry struct {
	Header tar.Header
	Data   []byte
}

func rawTarArchive(t *testing.T, entries []rawEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := e.Header
		if hdr.Typeflag == 0 {
			hdr.Typeflag = tar.TypeReg
		}
		if hdr.ModTime.IsZero() {
			hdr.ModTime = time.Unix(0, 0).UTC()
		}
		hdr.Size = int64(len(e.Data))
		if err := tw.WriteHeader(&hdr); err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag == tar.TypeReg || hdr.Typeflag == tar.TypeRegA {
			if _, err := tw.Write(e.Data); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func mapToRawEntries(entries map[string][]byte) []rawEntry {
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]rawEntry, 0, len(names))
	for _, name := range names {
		out = append(out, rawEntry{Header: rawTarHeader(name), Data: entries[name]})
	}
	return out
}

func rawEntriesCopy(in []rawEntry) []rawEntry {
	return append([]rawEntry(nil), in...)
}

func rawTarHeader(name string) tar.Header {
	return tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o644}
}

func signCraftedManifest(t *testing.T, m *Manifest, key *PublisherKey) *Manifest {
	t.Helper()
	m.Schema = SchemaV1
	m.Draft = false
	m.KeyID = key.KeyID
	m.SignatureAlg = AlgEd25519
	m.Signature = ""
	canon, err := canonicalManifestBytes(m)
	if err != nil {
		t.Fatal(err)
	}
	sig := ed25519.Sign(key.Private, canon)
	m.Signature = base64.StdEncoding.EncodeToString(sig)
	return m
}

func updateManifestFile(m *Manifest, path string, data []byte) {
	for i := range m.Files {
		if m.Files[i].Path == path {
			m.Files[i].Size = int64(len(data))
			m.Files[i].SHA256 = fileSHA256(data)
			return
		}
	}
}

func writeCraftedPack(t *testing.T, dir string, m *Manifest, archiveData []byte) (string, string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	tarPath := filepath.Join(dir, m.SkillID+"-"+m.Version+".tar.gz")
	manifestPath := filepath.Join(dir, ManifestFileName)
	if err := os.WriteFile(tarPath, archiveData, 0o644); err != nil {
		t.Fatal(err)
	}
	raw, err := encodeManifestFile(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return tarPath, manifestPath
}

func craftManifestFromPack(t *testing.T, packDir string) (*Manifest, map[string][]byte, []byte) {
	t.Helper()
	m := readManifestFile(t, filepath.Join(packDir, ManifestFileName))
	tarPath := filepath.Join(packDir, m.SkillID+"-"+m.Version+".tar.gz")
	entries := readArchiveEntries(t, tarPath)
	raw, err := os.ReadFile(tarPath)
	if err != nil {
		t.Fatal(err)
	}
	return m, entries, raw
}

func resignAndWrite(t *testing.T, dir string, m *Manifest, key *PublisherKey, archiveData []byte) (string, string) {
	t.Helper()
	m.ArchiveSHA256 = fileSHA256(archiveData)
	signCraftedManifest(t, m, key)
	return writeCraftedPack(t, dir, m, archiveData)
}

func extractToDirectory(t *testing.T, dir string, entries map[string][]byte, manifestPath string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range entries {
		target := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestFileName), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}
