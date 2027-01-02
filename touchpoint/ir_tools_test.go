package touchpoint

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/metadata"

	"agentos/anchor/skillpack"
	"agentos/ir"
	"agentos/shared/sign"
	"agentos/tool"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func writeIRSkillFiles(t *testing.T, root, skillID, version, baseURL string, extraPing bool) string {
	t.Helper()
	dir := filepath.Join(root, skillID, version)
	if err := os.MkdirAll(filepath.Join(dir, ".x-cli"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	endpoints := map[string]any{
		"echo__get__echo": map[string]any{
			"id": "echo__get__echo", "domain": "echo", "method": "GET", "path": "/echo",
			"summary": "echo", "description": nil, "operation_id": nil, "tags": []any{},
			"params": []any{}, "request_body": nil, "responses": []any{}, "deprecated": false,
		},
	}
	if extraPing {
		endpoints["ping__get__ping"] = map[string]any{
			"id": "ping__get__ping", "domain": "ping", "method": "GET", "path": "/ping",
			"summary": "ping", "description": nil, "operation_id": nil, "tags": []any{},
			"params": []any{}, "request_body": nil, "responses": []any{}, "deprecated": false,
		}
	}
	spec := map[string]any{"title": "Echo API", "version": "1.0.0", "description": nil, "base_url": baseURL, "domains": []any{}, "endpoints": endpoints}
	specRaw, _ := json.Marshal(spec)
	if err := os.WriteFile(filepath.Join(dir, ".x-cli", "ir.json"), specRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	echoWF := "name: echo\ninputs:\n  - name: q\n    type: string\nsteps:\n  - name: call\n    endpoint: echo__get__echo\n    inputs:\n      query:\n        q: $input.q\n"
	if err := os.WriteFile(filepath.Join(dir, "workflows", "echo.yaml"), []byte(echoWF), 0o644); err != nil {
		t.Fatal(err)
	}
	tools := []any{map[string]any{
		"name": "echo.call", "kind": "workflow", "target": "echo", "sensitivity": "S1", "side_effect": "read_only",
		"permissions": []string{"echo.read"}, "idempotent": true, "rollback": "none", "sensitivity_confirmed": true,
	}}
	bound := []string{"echo.call"}
	if extraPing {
		pingWF := "name: ping\ninputs:\n  - name: q\n    type: string\nsteps:\n  - name: call\n    endpoint: ping__get__ping\n    inputs:\n      query:\n        q: $input.q\n"
		if err := os.WriteFile(filepath.Join(dir, "workflows", "ping.yaml"), []byte(pingWF), 0o644); err != nil {
			t.Fatal(err)
		}
		tools = append(tools, map[string]any{
			"name": "echo.ping", "kind": "workflow", "target": "ping", "sensitivity": "S1", "side_effect": "read_only",
			"permissions": []string{"echo.read"}, "idempotent": true, "rollback": "none", "sensitivity_confirmed": true,
		})
		bound = append(bound, "echo.ping")
	}
	manifest := map[string]any{
		"skill_id": skillID, "version": version, "name": "echo ir skill",
		"purpose": "test ir skill", "summary": "test ir skill read only",
		"inputs": "query q", "outputs": "echo result", "side_effects": "只读，无副作用",
		"system": "echo", "permissions": []string{"echo.read"}, "sensitivity": "S1",
		"bound_mcp_server": "ir", "bound_tools": bound, "category": "ir", "tags": []string{"ir"},
		"procedure_file": "procedure.json", "sensitivity_confirmed": true,
		"ir": map[string]any{
			"source": "ir", "host_allowlist": []string{"127.0.0.1"}, "timeout_ms": 3000,
			"sensitivity_confirmed": true, "tools": tools,
		},
	}
	manifestRaw, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), append(manifestRaw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	procedure := map[string]any{"steps": []any{map[string]any{
		"tool": "echo.call", "params": map[string]any{}, "reason": "read echo", "expected_impact": "read only",
	}}}
	procRaw, _ := json.MarshalIndent(procedure, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "procedure.json"), append(procRaw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	md := "# Echo IR Skill\n\n## 何时使用\n\nRead-only echo workflow.\n\n## 输入\n\nquery q from event.\n\n## 流程\n\n1. Call `echo.call` with q.\n\n## 边界\n\n只读，无副作用；仅访问白名单主机。\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeTrustFileFor(t *testing.T, path, keyID, publicKey, publisher string) string {
	t.Helper()
	doc := map[string]any{"system_owner_keys": []any{map[string]any{
		"key_id": keyID, "publisher_id": publisher, "public_key": publicKey,
	}}}
	raw, _ := json.MarshalIndent(doc, "", "  ")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func packIRSkill(t *testing.T, skillDir, outDir, keyFile, trustFile string, unsigned bool) string {
	t.Helper()
	opts := skillpack.PackOptions{SkillDir: skillDir, OutDir: outDir, CreatedAtMs: 1700000000000}
	if unsigned {
		opts.Unsigned = true
	} else {
		opts.Tier = skillpack.TierSystemOwner
		opts.KeyFile = keyFile
		opts.PublisherID = "dept-echo"
		opts.TrustFile = trustFile
	}
	if _, err := skillpack.Pack(opts); err != nil {
		t.Fatalf("pack ir skill: %v", err)
	}
	return outDir
}

func installSignedPack(t *testing.T, packDir, srcRoot, skillID, version string) {
	t.Helper()
	archivePath := filepath.Join(packDir, skillID+"-"+version+".tar.gz")
	raw, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	targetRoot := filepath.Join(srcRoot, skillID, version)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(targetRoot, filepath.FromSlash(hdr.Name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_ = gz.Close()
	manifestRaw, err := os.ReadFile(filepath.Join(packDir, skillpack.ManifestFileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetRoot, skillpack.ManifestFileName), manifestRaw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func irTestConfig(t *testing.T, srcRoot, trustFile, skillID, version string) *Config {
	t.Helper()
	cfg := &Config{
		TouchpointID: "tp-ir", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:7443", DataDir: t.TempDir(),
		Sources:   []SourceConfig{{Source: "echo", Kind: "none"}},
		Transport: TransportConfig{Mode: "dev_plaintext"},
		Skills: SkillConfig{
			SourceDir: srcRoot, StoreDir: filepath.Join(t.TempDir(), "store"),
			Current: map[string]string{skillID: version},
		},
		IRTools: IRToolsConfig{Enabled: true, TrustFile: trustFile, TimeoutMs: 3000},
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("config validate: %v", err)
	}
	return cfg
}

func newIRKeyAndTrust(t *testing.T, dir string) (string, string) {
	t.Helper()
	keyPath := filepath.Join(dir, "publisher.key")
	info, err := skillpack.GenerateKeyFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	trustPath := writeTrustFileFor(t, filepath.Join(dir, "trust.json"), info.KeyID, info.PublicKey, "dept-echo")
	return keyPath, trustPath
}

func newEchoServer(t *testing.T) (*httptest.Server, *[]string, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		mu.Lock()
		queries = append(queries, q)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"echo": q, "path": r.URL.Path})
	}))
	t.Cleanup(srv.Close)
	return srv, &queries, &mu
}

func TestIRToolsSignedVerifiedAndExecuteThroughPEP(t *testing.T) {
	srv, queries, mu := newEchoServer(t)
	tmp := t.TempDir()
	srcRoot := filepath.Join(tmp, "skills-src")
	skillDir := writeIRSkillFiles(t, srcRoot, "echo.ir", "1.0.0", srv.URL, false)
	keyPath, trustPath := newIRKeyAndTrust(t, tmp)
	packDir := packIRSkill(t, skillDir, filepath.Join(tmp, "out"), keyPath, trustPath, false)
	installSignedPack(t, packDir, srcRoot, "echo.ir", "1.0.0")
	cfg := irTestConfig(t, srcRoot, trustPath, "echo.ir", "1.0.0")
	tp, err := New(cfg)
	if err != nil {
		t.Fatalf("new touchpoint: %v", err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	if err := tp.BuildManifest(context.Background()); err != nil {
		t.Fatalf("build manifest: %v", err)
	}
	manifest := tp.ManifestSnapshot()
	if manifest == nil || len(manifest.Tools) != 1 {
		t.Fatalf("expected 1 ir tool, got %+v", manifest)
	}
	contract := manifest.Tools[0]
	if contract.Name != "echo.call" || contract.McpServer != "ir" || contract.McpToolName != "echo.call" ||
		contract.Sensitivity != "S1" || contract.SideEffect != pb.ToolContract_READ_ONLY || !contract.Idempotent {
		t.Fatalf("unexpected ir contract: %+v", contract)
	}
	if !strings.Contains(contract.InputSchema, `"q"`) {
		t.Fatalf("ir input schema missing q: %s", contract.InputSchema)
	}
	entry, ok := tp.registryEntry("echo.call")
	if !ok || entry.Source.Kind != tool.SourceIR || entry.Source.Name != tool.SourceNameIR || entry.Handler == nil {
		t.Fatalf("registry entry mismatch: %+v ok=%v", entry, ok)
	}
	coreKP, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tp.setCorePublicKey(coreKP.Public)
	tok := makeToken(t, coreKP, "tp-ir", []string{"echo.read"}, "S1", time.Minute)
	cmd := &pb.Command{
		CommandId: "cmd-ir-1", TaskId: "task-ir", RunId: "run-1", StepId: "step-1", Action: "read",
		ToolName: "echo.call", Params: []byte(`{"q":"hello"}`), Requester: tok,
		DeadlineMs: time.Now().Add(time.Minute).UnixMilli(), TraceId: "trace-ir",
	}
	receipt := tp.handleCommand(context.Background(), cmd)
	if receipt.Decision != "allowed" || receipt.Outcome != "succeeded" || !strings.Contains(receipt.ResultJson, "hello") {
		t.Fatalf("pep ir execution mismatch: decision=%s outcome=%s reason=%s result=%s", receipt.Decision, receipt.Outcome, receipt.Reason, receipt.ResultJson)
	}
	mu.Lock()
	gotQueries := append([]string(nil), *queries...)
	mu.Unlock()
	if len(gotQueries) != 1 || gotQueries[0] != "hello" {
		t.Fatalf("http call not executed in anchor: %v", gotQueries)
	}
}

func TestIRToolsRejectUnsignedTamperedAndUnknownKey(t *testing.T) {
	srv, _, _ := newEchoServer(t)
	tmp := t.TempDir()
	srcRoot := filepath.Join(tmp, "skills-src")
	keyPath, trustPath := newIRKeyAndTrust(t, tmp)

	t.Run("unsigned draft rejected", func(t *testing.T) {
		root := filepath.Join(tmp, "unsigned-src")
		skillDir := writeIRSkillFiles(t, root, "echo.ir", "1.0.0", srv.URL, false)
		packDir := packIRSkill(t, skillDir, filepath.Join(tmp, "unsigned-out"), "", "", true)
		installSignedPack(t, packDir, root, "echo.ir", "1.0.0")
		cfg := irTestConfig(t, root, trustPath, "echo.ir", "1.0.0")
		if tp, err := New(cfg); err == nil || !strings.Contains(err.Error(), "verify") {
			if tp != nil {
				_ = tp.Close()
			}
			t.Fatalf("unsigned package must be rejected at load: %v", err)
		}
	})
	t.Run("tampered ir file rejected", func(t *testing.T) {
		root := filepath.Join(tmp, "tampered-src")
		skillDir := writeIRSkillFiles(t, root, "echo.ir", "1.0.0", srv.URL, false)
		packDir := packIRSkill(t, skillDir, filepath.Join(tmp, "tampered-out"), keyPath, trustPath, false)
		installSignedPack(t, packDir, root, "echo.ir", "1.0.0")
		irPath := filepath.Join(root, "echo.ir", "1.0.0", ".x-cli", "ir.json")
		raw, err := os.ReadFile(irPath)
		if err != nil {
			t.Fatal(err)
		}
		tampered := bytes.Replace(raw, []byte("/echo"), []byte("/evil"), 1)
		if err := os.WriteFile(irPath, tampered, 0o644); err != nil {
			t.Fatal(err)
		}
		cfg := irTestConfig(t, root, trustPath, "echo.ir", "1.0.0")
		if tp, err := New(cfg); err == nil || !strings.Contains(err.Error(), "verify") {
			if tp != nil {
				_ = tp.Close()
			}
			t.Fatalf("tampered signed package must be rejected: %v", err)
		}
	})
	t.Run("unknown trust key rejected", func(t *testing.T) {
		root := filepath.Join(tmp, "unknown-key-src")
		skillDir := writeIRSkillFiles(t, root, "echo.ir", "1.0.0", srv.URL, false)
		packDir := packIRSkill(t, skillDir, filepath.Join(tmp, "unknown-key-out"), keyPath, trustPath, false)
		installSignedPack(t, packDir, root, "echo.ir", "1.0.0")
		otherKeyDir := t.TempDir()
		_, otherTrust := newIRKeyAndTrust(t, otherKeyDir)
		cfg := irTestConfig(t, root, otherTrust, "echo.ir", "1.0.0")
		if tp, err := New(cfg); err == nil || !strings.Contains(err.Error(), "verify") {
			if tp != nil {
				_ = tp.Close()
			}
			t.Fatalf("unknown key package must be rejected: %v", err)
		}
	})
	_ = srcRoot
}

func TestIRToolsOldSkillUnaffectedWhenIREnabled(t *testing.T) {
	fake := newFakeMCPServer(t, "alerting.list_alerts")
	tmp := t.TempDir()
	trust := filepath.Join(tmp, "trust.json")
	if err := os.WriteFile(trust, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{
		TouchpointID: "tp-ir-old", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:7443", DataDir: filepath.Join(tmp, "data"),
		MCPServerURL: fake.srv.URL, MCPServerName: "alerting-demo", MCPTimeoutMs: 1000,
		Sources:   []SourceConfig{{Source: "alerting", Kind: "none"}},
		Transport: TransportConfig{Mode: "dev_plaintext"},
		Skills: SkillConfig{
			SourceDir: filepath.Join("..", "demo", "skills"),
			StoreDir:  filepath.Join(tmp, "store"),
			Current:   map[string]string{"alert-triage": "1.0.0"},
		},
		IRTools: IRToolsConfig{Enabled: true, TrustFile: trust},
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	tp, err := New(cfg)
	if err != nil {
		t.Fatalf("old skill package must load when ir enabled: %v", err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	if err := tp.BuildManifest(context.Background()); err != nil {
		t.Fatalf("build manifest with old skill and ir enabled: %v", err)
	}
	manifest := tp.ManifestSnapshot()
	if manifest == nil || len(manifest.Skills) != 1 || manifest.Skills[0].SkillId != "alert-triage" {
		t.Fatalf("old skill index missing: %+v", manifest)
	}
	if len(manifest.Tools) == 0 || manifest.Tools[0].McpServer != "alerting-demo" {
		t.Fatalf("legacy upstream tools missing: %+v", manifest.Tools)
	}
}

type fakeChannelStream struct {
	mu   sync.Mutex
	msgs []*pb.TouchpointMessage
}

func (f *fakeChannelStream) Send(m *pb.TouchpointMessage) error {
	f.mu.Lock()
	f.msgs = append(f.msgs, m)
	f.mu.Unlock()
	return nil
}

func (f *fakeChannelStream) Recv() (*pb.CoreMessage, error) { return nil, io.EOF }
func (f *fakeChannelStream) Header() (metadata.MD, error)   { return nil, nil }
func (f *fakeChannelStream) Trailer() metadata.MD           { return nil }
func (f *fakeChannelStream) CloseSend() error               { return nil }
func (f *fakeChannelStream) Context() context.Context       { return context.Background() }
func (f *fakeChannelStream) SendMsg(any) error              { return nil }
func (f *fakeChannelStream) RecvMsg(any) error              { return io.EOF }

func (f *fakeChannelStream) sent() []*pb.TouchpointMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*pb.TouchpointMessage(nil), f.msgs...)
}

func TestIRToolsHotReloadManifestChangedHistoryAndRollback(t *testing.T) {
	srv, _, _ := newEchoServer(t)
	tmp := t.TempDir()
	srcRoot := filepath.Join(tmp, "skills-src")
	keyPath, trustPath := newIRKeyAndTrust(t, tmp)
	dirV1 := writeIRSkillFiles(t, srcRoot, "echo.ir", "1.0.0", srv.URL, false)
	packV1 := packIRSkill(t, dirV1, filepath.Join(tmp, "out-v1"), keyPath, trustPath, false)
	installSignedPack(t, packV1, srcRoot, "echo.ir", "1.0.0")
	dirV2 := writeIRSkillFiles(t, srcRoot, "echo.ir", "1.1.0", srv.URL, true)
	packV2 := packIRSkill(t, dirV2, filepath.Join(tmp, "out-v2"), keyPath, trustPath, false)
	installSignedPack(t, packV2, srcRoot, "echo.ir", "1.1.0")
	cfg := irTestConfig(t, srcRoot, trustPath, "echo.ir", "1.0.0")
	tp, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	if err := tp.BuildManifest(context.Background()); err != nil {
		t.Fatal(err)
	}
	if tools := tp.ManifestSnapshot().Tools; len(tools) != 1 || tools[0].Name != "echo.call" {
		t.Fatalf("v1 tools mismatch: %+v", tools)
	}
	stream := &fakeChannelStream{}
	tp.ch.mu.Lock()
	tp.ch.stream = stream
	tp.ch.mu.Unlock()
	oldV, newV, err := tp.PublishSkills(context.Background(), map[string]string{"echo.ir": "1.1.0"})
	if err != nil {
		t.Fatalf("hot reload v2 failed: %v", err)
	}
	if oldV == newV {
		t.Fatalf("manifest version did not change on hot reload: %s", newV)
	}
	manifest := tp.ManifestSnapshot()
	if manifest == nil || len(manifest.Tools) != 2 || len(manifest.Skills) != 1 || manifest.Skills[0].Version != "1.1.0" {
		t.Fatalf("v2 manifest mismatch: %+v", manifest)
	}
	if tp.counters.ManifestChangesSent.Load() != 1 {
		t.Fatalf("manifest change counter mismatch: %d", tp.counters.ManifestChangesSent.Load())
	}
	sent := stream.sent()
	if len(sent) != 1 || sent[0].GetManifestChanged() == nil {
		t.Fatalf("CapabilityManifestChanged not sent: %+v", sent)
	}
	added := strings.Join(sent[0].GetManifestChanged().Added, ",")
	if !strings.Contains(added, "tool:echo.ping") {
		t.Fatalf("manifest changed added list missing tool:echo.ping: %s", added)
	}
	if hist := tp.skills.Describe("req-hist", "echo.ir", "1.0.0"); !hist.Found || hist.Version != "1.0.0" {
		t.Fatalf("historical version not retained: %+v", hist)
	}
	fpBefore := tp.skillSourceFingerprint()
	dirV3 := writeIRSkillFiles(t, srcRoot, "echo.ir", "1.2.0", srv.URL, false)
	packV3 := packIRSkill(t, dirV3, filepath.Join(tmp, "out-v3"), "", "", true)
	installSignedPack(t, packV3, srcRoot, "echo.ir", "1.2.0")
	fpAfter := tp.skillSourceFingerprint()
	if fpBefore == fpAfter {
		t.Fatal("recursive fingerprint did not detect new version IR files")
	}
	if _, _, err := tp.PublishSkills(context.Background(), map[string]string{"echo.ir": "1.2.0"}); err == nil {
		t.Fatal("unsigned v1.2.0 must fail hot reload")
	}
	afterFail := tp.ManifestSnapshot()
	if afterFail == nil || afterFail.ManifestVersion != manifest.ManifestVersion || len(afterFail.Tools) != 2 {
		t.Fatalf("failed reload must keep previous manifest: %+v", afterFail)
	}
	if tp.cfg.Skills.Current["echo.ir"] != "1.1.0" {
		t.Fatalf("failed reload must keep current version: %v", tp.cfg.Skills.Current)
	}
}

func TestIRToolsInstallFromPackDirLayout(t *testing.T) {
	srv, _, _ := newEchoServer(t)
	tmp := t.TempDir()
	packRoot := filepath.Join(tmp, "pack-src")
	skillDir := writeIRSkillFiles(t, packRoot, "echo.ir", "1.0.0", srv.URL, false)
	keyPath, trustPath := newIRKeyAndTrust(t, tmp)
	packDir := packIRSkill(t, skillDir, filepath.Join(tmp, "pack-out"), keyPath, trustPath, false)
	srcRoot := filepath.Join(tmp, "skills-src")
	layoutDir := filepath.Join(srcRoot, "echo.ir", "1.0.0")
	if err := os.MkdirAll(layoutDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"echo.ir-1.0.0.tar.gz", "pack-manifest.json"} {
		raw, err := os.ReadFile(filepath.Join(packDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(layoutDir, name), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := irTestConfig(t, srcRoot, trustPath, "echo.ir", "1.0.0")
	tp, err := New(cfg)
	if err != nil {
		t.Fatalf("pack dir layout must load: %v", err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	if err := tp.BuildManifest(context.Background()); err != nil {
		t.Fatalf("build manifest from pack layout: %v", err)
	}
	if tools := tp.ManifestSnapshot().Tools; len(tools) != 1 || tools[0].Name != "echo.call" {
		t.Fatalf("pack layout tools mismatch: %+v", tools)
	}
}

func TestIRToolsSharedTierLoadsAndExpiredKeyRejects(t *testing.T) {
	srv, _, _ := newEchoServer(t)
	tmp := t.TempDir()
	root := filepath.Join(tmp, "shared-src")
	skillDir := writeIRSkillFiles(t, root, "echo.ir", "1.0.0", srv.URL, false)
	keyPath := filepath.Join(tmp, "publisher.key")
	info, err := skillpack.GenerateKeyFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	sharedTrust := filepath.Join(tmp, "shared-trust.json")
	sharedDoc := map[string]any{"shared_keys": []any{map[string]any{
		"key_id": info.KeyID, "publisher_id": "dept-echo", "public_key": info.PublicKey,
	}}}
	rawTrust, _ := json.Marshal(sharedDoc)
	if err := os.WriteFile(sharedTrust, rawTrust, 0o644); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(tmp, "shared-out")
	if _, err := skillpack.Pack(skillpack.PackOptions{
		SkillDir: skillDir, OutDir: outDir, Tier: skillpack.TierShared, KeyFile: keyPath,
		PublisherID: "dept-echo", TrustFile: sharedTrust, Reviewer: "alice",
		ReviewedAtMs: 1700000000000, ReviewNote: "strict lint reviewed", CreatedAtMs: 1700000000000,
	}); err != nil {
		t.Fatalf("shared pack: %v", err)
	}
	installSignedPack(t, outDir, root, "echo.ir", "1.0.0")
	cfg := irTestConfig(t, root, sharedTrust, "echo.ir", "1.0.0")
	tp, err := New(cfg)
	if err != nil {
		t.Fatalf("shared signed package must load: %v", err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	if err := tp.BuildManifest(context.Background()); err != nil {
		t.Fatalf("build manifest shared: %v", err)
	}
	if tools := tp.ManifestSnapshot().Tools; len(tools) != 1 || tools[0].Name != "echo.call" {
		t.Fatalf("shared package tools mismatch: %+v", tools)
	}
	expiredTrust := filepath.Join(tmp, "expired-trust.json")
	expiredDoc := map[string]any{"system_owner_keys": []any{map[string]any{
		"key_id": info.KeyID, "publisher_id": "dept-echo", "public_key": info.PublicKey, "not_after_ms": 1000,
	}}}
	rawExpired, _ := json.Marshal(expiredDoc)
	if err := os.WriteFile(expiredTrust, rawExpired, 0o644); err != nil {
		t.Fatal(err)
	}
	ownerRoot := filepath.Join(tmp, "owner-src")
	ownerSkill := writeIRSkillFiles(t, ownerRoot, "echo.ir", "1.0.0", srv.URL, false)
	ownerOut := filepath.Join(tmp, "owner-out")
	ownerTrust := writeTrustFileFor(t, filepath.Join(tmp, "owner-trust.json"), info.KeyID, info.PublicKey, "dept-echo")
	if _, err := skillpack.Pack(skillpack.PackOptions{
		SkillDir: ownerSkill, OutDir: ownerOut, Tier: skillpack.TierSystemOwner, KeyFile: keyPath,
		PublisherID: "dept-echo", TrustFile: ownerTrust, CreatedAtMs: 1700000000000,
	}); err != nil {
		t.Fatalf("owner pack: %v", err)
	}
	installSignedPack(t, ownerOut, ownerRoot, "echo.ir", "1.0.0")
	expiredCfg := irTestConfig(t, ownerRoot, expiredTrust, "echo.ir", "1.0.0")
	if tp2, err := New(expiredCfg); err == nil || !strings.Contains(err.Error(), "verify") {
		if tp2 != nil {
			_ = tp2.Close()
		}
		t.Fatalf("expired trust key must reject: %v", err)
	}
}

func baseIRContractTool() *ir.Tool {
	return &ir.Tool{
		Name: "echo.call", Sensitivity: "S2", SideEffect: "reversible_write",
		Permissions: []string{"echo.read", "echo.write"}, Idempotent: false,
		Rollback: "manual", ToolVersion: "1.0.0", Tags: []string{"ir"},
	}
}

func contractWith(cc ToolContractConfig) *Touchpoint {
	return &Touchpoint{cfg: &Config{ToolContracts: map[string]ToolContractConfig{"echo.call": cc}}}
}

func TestNewRejectsRelaxedIRContractAtStartup(t *testing.T) {
	srv, _, _ := newEchoServer(t)
	tmp := t.TempDir()
	srcRoot := filepath.Join(tmp, "skills-src")
	skillDir := writeIRSkillFiles(t, srcRoot, "echo.ir", "1.0.0", srv.URL, false)
	keyPath, trustPath := newIRKeyAndTrust(t, tmp)
	packDir := packIRSkill(t, skillDir, filepath.Join(tmp, "out"), keyPath, trustPath, false)
	installSignedPack(t, packDir, srcRoot, "echo.ir", "1.0.0")
	cfg := irTestConfig(t, srcRoot, trustPath, "echo.ir", "1.0.0")
	cfg.ToolContracts = map[string]ToolContractConfig{
		"echo.call": {Permissions: []string{"echo.other"}},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("config validation must only check declared schema: %v", err)
	}
	tp, err := New(cfg)
	if err == nil || !strings.Contains(err.Error(), "cannot drop IR permission") {
		if tp != nil {
			_ = tp.Close()
		}
		t.Fatalf("relaxed ir contract must reject at startup: %v", err)
	}
	if strings.Contains(err.Error(), "echo.other") {
		t.Fatalf("startup error must not echo config values: %v", err)
	}
}

func TestIRContractTighteningOnly(t *testing.T) {
	it := baseIRContractTool()
	empty, err := contractWith(ToolContractConfig{}).buildIRContract(it)
	if err != nil {
		t.Fatalf("empty override must preserve IR contract: %v", err)
	}
	if empty.Sensitivity != "S2" || empty.SideEffect != pb.ToolContract_REVERSIBLE_WRITE || empty.Idempotent ||
		empty.Rollback != "manual" || empty.ToolVersion != "1.0.0" ||
		strings.Join(empty.Permissions, ",") != "echo.read,echo.write" || strings.Join(empty.Tags, ",") != "ir" {
		t.Fatalf("IR contract fields lost without override: %+v", empty)
	}
	tight := contractWith(ToolContractConfig{
		Permissions: []string{"echo.read", "echo.write", "echo.admin"}, Sensitivity: "S3",
		SideEffect: "irreversible_write", Idempotent: boolPointer(false),
		Rollback: "manual rollback", ToolVersion: "1.0.0", Tags: []string{"ir", "v2"},
	})
	c, err := tight.buildIRContract(it)
	if err != nil {
		t.Fatal(err)
	}
	if c.Sensitivity != "S3" || c.SideEffect != pb.ToolContract_IRREVERSIBLE_WRITE || c.Idempotent ||
		c.Rollback != "manual rollback" || c.ToolVersion != "1.0.0" ||
		strings.Join(c.Permissions, ",") != "echo.read,echo.write,echo.admin" ||
		strings.Join(c.Tags, ",") != "ir,v2" {
		t.Fatalf("tightened contract mismatch: %+v", c)
	}
	idemTrue := baseIRContractTool()
	idemTrue.Idempotent = true
	closed, err := contractWith(ToolContractConfig{Idempotent: boolPointer(false)}).buildIRContract(idemTrue)
	if err != nil || closed.Idempotent {
		t.Fatalf("idempotent true->false must tighten: %+v err=%v", closed, err)
	}
	addedVersion := baseIRContractTool()
	addedVersion.ToolVersion = ""
	versioned, err := contractWith(ToolContractConfig{ToolVersion: "1.2.3"}).buildIRContract(addedVersion)
	if err != nil || versioned.ToolVersion != "1.2.3" {
		t.Fatalf("tool_version may be added when IR omitted it: %+v err=%v", versioned, err)
	}
	rejects := []struct {
		name string
		cc   ToolContractConfig
		sub  string
	}{
		{"lower sensitivity", ToolContractConfig{Sensitivity: "S1"}, "cannot lower sensitivity"},
		{"relax side_effect", ToolContractConfig{SideEffect: "read_only"}, "cannot relax side_effect"},
		{"drop permission", ToolContractConfig{Permissions: []string{"echo.read"}}, "cannot drop"},
		{"replace permissions", ToolContractConfig{Permissions: []string{"other.only"}}, "cannot drop"},
		{"wildcard permission", ToolContractConfig{Permissions: []string{"echo.read", "echo.write", "*"}}, "permissions invalid"},
		{"drop tag", ToolContractConfig{Tags: []string{"other"}}, "cannot remove"},
		{"duplicate tag", ToolContractConfig{Tags: []string{"ir", "ir"}}, "duplicate"},
		{"relax idempotent", ToolContractConfig{Idempotent: boolPointer(true)}, "cannot relax idempotent"},
		{"clear rollback to none", ToolContractConfig{Rollback: "none"}, "cannot weaken or clear rollback"},
		{"clear rollback blank", ToolContractConfig{Rollback: "   "}, "cannot weaken or clear rollback"},
		{"change tool_version", ToolContractConfig{ToolVersion: "2.0.0"}, "cannot change tool_version"},
	}
	for _, tc := range rejects {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := contractWith(tc.cc).buildIRContract(baseIRContractTool()); err == nil || !strings.Contains(err.Error(), tc.sub) {
				t.Fatalf("expected rejection containing %q, got %v", tc.sub, err)
			}
		})
	}
}
