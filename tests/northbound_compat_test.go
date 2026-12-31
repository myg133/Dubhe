package tests

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/audit"
	"agentos/core/hub"
	"agentos/core/orchestration"
	"agentos/core/registry"
	"agentos/northbound"
	"agentos/northbound/adapters/a2a"
	"agentos/northbound/adapters/im"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func r04AuditCount(t *testing.T, a *app.App) int {
	t.Helper()
	recs, err := a.Audit.List(0)
	if err != nil {
		t.Fatal(err)
	}
	return len(recs)
}

func r04RestHeaders(t *testing.T, base string, tlsCfg *tls.Config, method, path, token string, headers map[string]string, body any) (map[string]any, http.Header, int) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, base+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	if tlsCfg != nil {
		client.Transport = &http.Transport{TLSClientConfig: tlsCfg}
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out, resp.Header, resp.StatusCode
}

func r04SendRaw(t *testing.T, conn *northbound.WSConn, env map[string]any) {
	t.Helper()
	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteText(raw); err != nil {
		t.Fatal(err)
	}
}

func r04AsInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	default:
		return -1
	}
}

func TestR04CorrelationIDCompatibility(t *testing.T) {
	_, hubSrv, stub, tlsCfg, base := newTestHubServer(t, nil)
	seedStubTokens(stub)
	hubSrv.SetA2A(a2a.New(hubSrv))
	bridge := im.NewBridge(base, im.DiscardOutbound())
	t.Cleanup(bridge.Close)
	hubSrv.SetIMWebhook(bridge)
	traceID := "0123456789abcdef0123456789abcdef"

	t.Run("rest_headers_and_error_body", func(t *testing.T) {
		headers := map[string]string{"traceparent": "00-" + traceID + "-0123456789abcdef-01"}
		resp, hdr, status := r04RestHeaders(t, base, tlsCfg, http.MethodGet, "/hub/v1/tasks/task-missing", "alice-token", headers, nil)
		if status != 404 {
			t.Fatalf("missing task status=%d want 404 body=%v", status, resp)
		}
		if hdr.Get("X-Correlation-Id") != traceID || hdr.Get("X-Trace-Id") != traceID {
			t.Fatalf("response correlation headers unexpected: correlation=%q trace=%q", hdr.Get("X-Correlation-Id"), hdr.Get("X-Trace-Id"))
		}
		if resp["correlation_id"] != traceID {
			t.Fatalf("error body correlation_id=%v want %s", resp["correlation_id"], traceID)
		}
		if resp["error"] != hub.CodeTaskNotFound || resp["code"] != hub.CodeTaskNotFound || resp["message"] == "" {
			t.Fatalf("error body legacy fields changed: %v", resp)
		}
		if resp["http_status"] != float64(404) || resp["retryable"] != false {
			t.Fatalf("error body status/retryable changed: %v", resp)
		}
		okResp, okHdr, okStatus := r04RestHeaders(t, base, tlsCfg, http.MethodGet, "/hub/v1/tasks", "alice-token", headers, nil)
		if okStatus != 200 || okResp["tasks"] == nil {
			t.Fatalf("legacy tasks response unexpected: %d %v", okStatus, okResp)
		}
		if okHdr.Get("X-Correlation-Id") != traceID || okHdr.Get("X-Correlation-Id") != okHdr.Get("X-Trace-Id") {
			t.Fatalf("success response correlation header mismatch: %v", okHdr)
		}
	})

	t.Run("ws_envelope_and_error_payload", func(t *testing.T) {
		conn := rawWSCall(t, base, tlsCfg, "")
		r04SendRaw(t, conn, map[string]any{
			"v": "hub.v1", "id": "r04-hello", "type": "client.hello", "ts_ms": time.Now().UnixMilli(),
			"trace_id": "trace-r04-ws",
			"payload": map[string]any{
				"client_id": "r04-client", "client_type": "web", "idp_token": "alice-token",
				"capabilities": map[string]any{"streaming": true, "approval_ui": true, "push": true, "async": true, "max_message_bytes": 65536},
			},
		})
		welcome := rawReadEnv(t, conn, 3*time.Second)
		if welcome["type"] != "server.welcome" || welcome["trace_id"] != "trace-r04-ws" || welcome["correlation_id"] != "trace-r04-ws" {
			t.Fatalf("welcome envelope correlation unexpected: %v", welcome)
		}
		r04SendRaw(t, conn, map[string]any{
			"v": "hub.v1", "id": "r04-bad-sub", "type": "subscription.set", "ts_ms": time.Now().UnixMilli(),
			"trace_id": "trace-r04-ws-2",
			"payload":  map[string]any{"topics": []string{"bogus"}, "filters": map[string]any{}},
		})
		errEnv := rawReadEnv(t, conn, 3*time.Second)
		if errEnv["type"] != "error" || errEnv["trace_id"] != "trace-r04-ws-2" || errEnv["correlation_id"] != "trace-r04-ws-2" {
			t.Fatalf("ws error envelope correlation unexpected: %v", errEnv)
		}
		payload, _ := errEnv["payload"].(map[string]any)
		if payload["correlation_id"] != "trace-r04-ws-2" || payload["code"] != hub.CodeUnsupportedType || payload["error"] != hub.CodeUnsupportedType {
			t.Fatalf("ws error payload correlation/code unexpected: %v", payload)
		}
		if payload["message"] == "" || payload["http_status"] != float64(400) || payload["retryable"] != false {
			t.Fatalf("ws error payload legacy fields changed: %v", payload)
		}
	})

	t.Run("a2a_and_im_adapter_errors_keep_legacy_fields", func(t *testing.T) {
		headers := map[string]string{"traceparent": "00-" + traceID + "-0123456789abcdef-01"}
		resp, hdr, status := r04RestHeaders(t, base, tlsCfg, http.MethodPost, "/hub/v1/adapters/im/webhook", "alice-token", headers, map[string]any{"type": "connect"})
		if status != 400 || resp["code"] != hub.CodeUnsupportedType || resp["error"] != hub.CodeUnsupportedType {
			t.Fatalf("im adapter error response unexpected: %d %v", status, resp)
		}
		if resp["chat_id"] != nil || resp["http_status"] != float64(400) || resp["retryable"] != false {
			t.Fatalf("im adapter legacy fields changed: %v", resp)
		}
		if hdr.Get("X-Correlation-Id") != traceID || resp["correlation_id"] != traceID {
			t.Fatalf("im adapter error correlation unexpected: header=%q body=%v", hdr.Get("X-Correlation-Id"), resp)
		}
		rpcResp, rpcHdr, rpcStatus := r04RestHeaders(t, base, tlsCfg, http.MethodPost, "/hub/v1/a2a", "alice-token", headers, map[string]any{
			"jsonrpc": "2.0", "id": "r04-rpc", "method": "GetTask", "params": map[string]any{"id": "task-missing"},
		})
		if rpcStatus != 200 || rpcHdr.Get("X-Correlation-Id") != traceID {
			t.Fatalf("a2a error status/header unexpected: %d %v", rpcStatus, rpcHdr)
		}
		rpcErr := asMap(rpcResp["error"])
		rpcData := asMap(rpcErr["data"])
		if rpcData["correlation_id"] != traceID || rpcData["task_id"] != "task-missing" {
			t.Fatalf("a2a error data correlation unexpected: %v", rpcErr)
		}
	})
}

func r04Skill(id, name, version, sens string, perms []string) *pb.SkillIndex {
	return &pb.SkillIndex{
		SkillId: id, Name: name, Version: version, Purpose: name + " purpose",
		System: "svc", Permissions: perms, Sensitivity: sens,
		BoundMcpServer: "svc", BoundTools: []string{"svc.read_item"},
		Digest: "sha256:" + id,
	}
}

func r04Tool(name, sens string, perms []string, sideEffect pb.ToolContract_SideEffect) *pb.ToolContract {
	return &pb.ToolContract{
		Name: name, Description: name + " description", InputSchema: `{"type":"object"}`,
		SideEffect: sideEffect, Permissions: perms, Sensitivity: sens, Idempotent: true, Rollback: "none",
	}
}

func r04RegisterTP(t *testing.T, a *app.App, tpID, ownerDept string, connected bool, skills []*pb.SkillIndex, tools []*pb.ToolContract) {
	t.Helper()
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	m := &pb.CapabilityManifest{
		TouchpointId: tpID, OwnerDept: ownerDept, Scope: "dept-private", ProtocolVersion: "tp.v1",
		Description: "r04 capabilities test touchpoint", Tools: tools, Skills: skills,
		Events:        []*pb.EventSource{{Source: "src-" + tpID, SchemaId: "src.event", SchemaVersion: "1"}},
		Connection:    &pb.ConnectionInfo{Transport: "grpc-bidi-stream"},
		GeneratedAtMs: time.Now().UnixMilli(),
	}
	if err := sign.PrepareManifest(kp, m); err != nil {
		t.Fatal(err)
	}
	tmap := map[string]*pb.ToolContract{}
	for _, tc := range tools {
		tmap[tc.Name] = tc
	}
	info := &registry.TouchpointInfo{
		TouchpointID: tpID, OwnerDept: ownerDept, Scope: "dept-private", PublicKey: kp.Public,
		Manifest: m, ManifestVersion: "v1", Tools: tmap, Skills: m.Skills, EventSources: m.Events,
		Connected: connected, RegisteredAtMs: time.Now().UnixMilli(),
	}
	if err := a.Registry.Register(info); err != nil {
		t.Fatal(err)
	}
}

func r04FindEntry(list []any, key, value string) map[string]any {
	for _, item := range list {
		m := asMap(item)
		if asStr(m[key]) == value {
			return m
		}
	}
	return nil
}

func r04FindTP(resp map[string]any, tpID string) map[string]any {
	return r04FindEntry(asList(resp["capabilities"]), "touchpoint_id", tpID)
}

func TestR04CapabilitiesReadOnlyTrimmed(t *testing.T) {
	a, signToken, _ := startMS07App(t, nil)
	base := "http://" + a.NorthboundAddr()
	aliceTok := signToken("alice", "it-ops", []string{"requester"}, []string{"svc.read"}, "S1", "jti-r04-cap-alice")
	bobTok := signToken("bob", "it-ops", []string{"approver"}, []string{"svc.read", "svc.write"}, "S2", "jti-r04-cap-bob")
	carolTok := signToken("carol", "other-dept", []string{"viewer"}, []string{"svc.read"}, "S1", "jti-r04-cap-carol")
	opsTok := signToken("ops", "it-ops", []string{"platform_ops", "oncall"}, []string{"*"}, "S3", "jti-r04-cap-ops")

	readTool := r04Tool("svc.read_item", "S1", []string{"svc.read"}, pb.ToolContract_READ_ONLY)
	mainSkills := []*pb.SkillIndex{
		r04Skill("skill-read", "Skill Read", "1.0.0", "S1", []string{"svc.read"}),
		r04Skill("skill-write", "Skill Write", "1.0.0", "S1", []string{"svc.write"}),
		r04Skill("skill-secret", "Skill Secret", "1.0.0", "S2", []string{"svc.read"}),
		r04Skill("skill-admin", "Skill Admin", "1.0.0", "S1", []string{"admin.write"}),
		r04Skill("skill-s3", "Skill S3", "1.0.0", "S3", []string{"svc.read"}),
	}
	mainSkills[0].HistoryVersions = []string{"0.9.0"}
	mainSkills[0].Category = "triage"
	mainSkills[0].Tags = []string{"read"}
	mainSkills[0].Triggers = []string{"alert"}
	mainTools := []*pb.ToolContract{
		readTool,
		r04Tool("svc.write_item", "S1", []string{"svc.write"}, pb.ToolContract_REVERSIBLE_WRITE),
		r04Tool("tool-secret", "S2", []string{"svc.read"}, pb.ToolContract_READ_ONLY),
		r04Tool("tool-admin", "S1", []string{"admin.write"}, pb.ToolContract_READ_ONLY),
		r04Tool("tool-s3", "S3", []string{"svc.read"}, pb.ToolContract_READ_ONLY),
	}
	r04RegisterTP(t, a, "tp-main", "it-ops", true, mainSkills, mainTools)
	r04RegisterTP(t, a, "tp-other", "other-dept", true,
		[]*pb.SkillIndex{r04Skill("dept-skill", "Dept Skill", "1.0.0", "S0", []string{"svc.read"})},
		[]*pb.ToolContract{r04Tool("dept-tool", "S0", []string{"svc.read"}, pb.ToolContract_READ_ONLY)})
	r04RegisterTP(t, a, "tp-offline", "it-ops", false,
		[]*pb.SkillIndex{r04Skill("offline-skill", "Offline Skill", "1.0.0", "S0", []string{"svc.read"})},
		[]*pb.ToolContract{r04Tool("offline-tool", "S0", []string{"svc.read"}, pb.ToolContract_READ_ONLY)})

	auditBefore := r04AuditCount(t, a)
	aliceResp, aliceHdr, aliceStatus := r04RestHeaders(t, base, nil, http.MethodGet, "/hub/v1/capabilities", aliceTok, map[string]string{"traceparent": "00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-0123456789abcdef-01"}, nil)
	if aliceStatus != 200 {
		t.Fatalf("alice capabilities status=%d body=%v", aliceStatus, aliceResp)
	}
	if aliceHdr.Get("X-Correlation-Id") != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || aliceHdr.Get("X-Correlation-Id") != aliceHdr.Get("X-Trace-Id") {
		t.Fatalf("capabilities correlation header unexpected: %v", aliceHdr)
	}
	if r04FindTP(aliceResp, "tp-other") != nil || r04FindTP(aliceResp, "tp-offline") != nil {
		t.Fatalf("cross-dept/offline touchpoints must be excluded for alice: %v", aliceResp)
	}
	aliceTP := r04FindTP(aliceResp, "tp-main")
	if aliceTP == nil {
		t.Fatalf("alice must see same-dept online touchpoint: %v", aliceResp)
	}
	aliceSkills := asList(aliceTP["skills"])
	aliceTools := asList(aliceTP["tools"])
	if len(aliceSkills) != 3 || len(aliceTools) != 3 {
		t.Fatalf("alice trimmed counts unexpected: skills=%v tools=%v", aliceSkills, aliceTools)
	}
	readSkill := r04FindEntry(aliceSkills, "skill_id", "skill-read")
	if readSkill == nil || readSkill["trimmed"] != nil || readSkill["purpose"] != "Skill Read purpose" || readSkill["digest"] == nil || readSkill["category"] != "triage" {
		t.Fatalf("full skill fields unexpected: %v", readSkill)
	}
	if r04FindEntry(aliceSkills, "skill_id", "skill-write") != nil || r04FindEntry(aliceSkills, "skill_id", "skill-admin") != nil {
		t.Fatalf("unauthorized skills must be excluded: %v", aliceSkills)
	}
	secretSkill := r04FindEntry(aliceSkills, "skill_id", "skill-secret")
	if secretSkill == nil || secretSkill["trimmed"] != true || secretSkill["purpose"] != nil || secretSkill["digest"] != nil {
		t.Fatalf("S2 skill must be trimmed for S1 caller: %v", secretSkill)
	}
	s3Skill := r04FindEntry(aliceSkills, "skill_id", "skill-s3")
	if s3Skill == nil || s3Skill["trimmed"] != true || s3Skill["purpose"] != nil {
		t.Fatalf("S3 skill must be trimmed for S1 caller: %v", s3Skill)
	}
	readToolItem := r04FindEntry(aliceTools, "name", "svc.read_item")
	if readToolItem == nil || readToolItem["trimmed"] != nil || readToolItem["side_effect"] != "READ_ONLY" || readToolItem["input_schema"] == nil {
		t.Fatalf("full tool fields unexpected: %v", readToolItem)
	}
	if r04FindEntry(aliceTools, "name", "svc.write_item") != nil || r04FindEntry(aliceTools, "name", "tool-admin") != nil {
		t.Fatalf("unauthorized tools must be excluded: %v", aliceTools)
	}
	toolSecret := r04FindEntry(aliceTools, "name", "tool-secret")
	if toolSecret == nil || toolSecret["trimmed"] != true || toolSecret["description"] != nil {
		t.Fatalf("S2 tool must be trimmed for S1 caller: %v", toolSecret)
	}
	counts := asMap(aliceResp["counts"])
	if r04AsInt(counts["touchpoints"]) != 1 || r04AsInt(counts["skills"]) != 3 || r04AsInt(counts["tools"]) != 3 ||
		r04AsInt(counts["trimmed_skills"]) != 2 || r04AsInt(counts["trimmed_tools"]) != 2 {
		t.Fatalf("alice counts unexpected: %v", counts)
	}
	rawAlice, _ := json.Marshal(aliceResp)
	if strings.Contains(string(rawAlice), "history_versions") || strings.Contains(string(rawAlice), "0.9.0") {
		t.Fatalf("capabilities must not expose historical versions: %s", string(rawAlice))
	}
	if aliceResp["read_only"] != true || aliceResp["source"] != "runtime_registry" {
		t.Fatalf("capabilities must be marked read-only runtime registry view: %v", aliceResp)
	}

	skillsOnly, _, st := r04RestHeaders(t, base, nil, http.MethodGet, "/hub/v1/capabilities?type=skill", aliceTok, nil, nil)
	if st != 200 || r04FindTP(skillsOnly, "tp-main") == nil {
		t.Fatalf("type=skill failed: %d %v", st, skillsOnly)
	}
	if _, hasTools := r04FindTP(skillsOnly, "tp-main")["tools"]; hasTools {
		t.Fatalf("type=skill must not include tools section: %v", skillsOnly)
	}
	if r04AsInt(asMap(skillsOnly["counts"])["tools"]) != 0 {
		t.Fatalf("type=skill tool count must be zero: %v", skillsOnly["counts"])
	}
	toolsOnly, _, st := r04RestHeaders(t, base, nil, http.MethodGet, "/hub/v1/capabilities?type=tool", aliceTok, nil, nil)
	if st != 200 || r04FindTP(toolsOnly, "tp-main") == nil {
		t.Fatalf("type=tool failed: %d %v", st, toolsOnly)
	}
	if _, hasSkills := r04FindTP(toolsOnly, "tp-main")["skills"]; hasSkills {
		t.Fatalf("type=tool must not include skills section: %v", toolsOnly)
	}
	filtered, _, st := r04RestHeaders(t, base, nil, http.MethodGet, "/hub/v1/capabilities?q=secret", aliceTok, nil, nil)
	if st != 200 {
		t.Fatalf("q filter failed: %d %v", st, filtered)
	}
	ft := r04FindTP(filtered, "tp-main")
	if len(asList(ft["skills"])) != 1 || len(asList(ft["tools"])) != 1 {
		t.Fatalf("q=secret must match only secret skill/tool: %v", ft)
	}
	filteredUpper, _, st := r04RestHeaders(t, base, nil, http.MethodGet, "/hub/v1/capabilities?q=READ", aliceTok, nil, nil)
	if st != 200 {
		t.Fatalf("case-insensitive q filter failed: %d %v", st, filteredUpper)
	}
	ftUpper := r04FindTP(filteredUpper, "tp-main")
	if r04FindEntry(asList(ftUpper["skills"]), "skill_id", "skill-read") == nil || r04FindEntry(asList(ftUpper["tools"]), "name", "svc.read_item") == nil {
		t.Fatalf("q filter must match id/name/bound tools: %v", ftUpper)
	}

	bad, _, st := r04RestHeaders(t, base, nil, http.MethodGet, "/hub/v1/capabilities?type=bogus", aliceTok, nil, nil)
	if st != 400 || bad["code"] != hub.CodeUnsupportedType || bad["correlation_id"] == "" {
		t.Fatalf("invalid type must be 400 ERR_CN_UNSUPPORTED_TYPE with correlation_id: %d %v", st, bad)
	}
	unauth, _, st := r04RestHeaders(t, base, nil, http.MethodGet, "/hub/v1/capabilities", "", nil, nil)
	if st != 401 || unauth["code"] != hub.CodeAuthInvalid || unauth["correlation_id"] == "" {
		t.Fatalf("unauthenticated capabilities must be 401 with correlation_id: %d %v", st, unauth)
	}

	bobResp, _, st := r04RestHeaders(t, base, nil, http.MethodGet, "/hub/v1/capabilities", bobTok, nil, nil)
	if st != 200 {
		t.Fatalf("bob capabilities failed: %d %v", st, bobResp)
	}
	bobTP := r04FindTP(bobResp, "tp-main")
	if bobTP == nil {
		t.Fatalf("bob must see tp-main: %v", bobResp)
	}
	bobSkillSecret := r04FindEntry(asList(bobTP["skills"]), "skill_id", "skill-secret")
	if bobSkillSecret == nil || bobSkillSecret["trimmed"] != nil || bobSkillSecret["purpose"] != "Skill Secret purpose" {
		t.Fatalf("S2 skill must be full for S2 caller: %v", bobSkillSecret)
	}
	bobSkillS3 := r04FindEntry(asList(bobTP["skills"]), "skill_id", "skill-s3")
	if bobSkillS3 == nil || bobSkillS3["trimmed"] != true {
		t.Fatalf("S3 skill must be trimmed for S2 caller: %v", bobSkillS3)
	}
	bobToolSecret := r04FindEntry(asList(bobTP["tools"]), "name", "tool-secret")
	if bobToolSecret == nil || bobToolSecret["trimmed"] != nil || bobToolSecret["description"] != "tool-secret description" {
		t.Fatalf("S2 tool must be full for S2 caller: %v", bobToolSecret)
	}
	bobCounts := asMap(bobResp["counts"])
	if r04AsInt(bobCounts["skills"]) != 4 || r04AsInt(bobCounts["tools"]) != 4 || r04AsInt(bobCounts["trimmed_skills"]) != 1 || r04AsInt(bobCounts["trimmed_tools"]) != 1 {
		t.Fatalf("bob counts unexpected: %v", bobCounts)
	}

	carolResp, _, st := r04RestHeaders(t, base, nil, http.MethodGet, "/hub/v1/capabilities", carolTok, nil, nil)
	if st != 200 {
		t.Fatalf("carol capabilities failed: %d %v", st, carolResp)
	}
	if r04FindTP(carolResp, "tp-main") != nil || r04FindTP(carolResp, "tp-other") == nil {
		t.Fatalf("carol must see only own department touchpoint: %v", carolResp)
	}
	carolTP := r04FindTP(carolResp, "tp-other")
	if r04FindEntry(asList(carolTP["skills"]), "skill_id", "dept-skill") == nil || r04FindEntry(asList(carolTP["tools"]), "name", "dept-tool") == nil {
		t.Fatalf("carol own department capabilities unexpected: %v", carolTP)
	}

	opsResp, _, st := r04RestHeaders(t, base, nil, http.MethodGet, "/hub/v1/capabilities", opsTok, nil, nil)
	if st != 200 {
		t.Fatalf("ops capabilities failed: %d %v", st, opsResp)
	}
	if r04FindTP(opsResp, "tp-main") == nil || r04FindTP(opsResp, "tp-other") == nil || r04FindTP(opsResp, "tp-offline") != nil {
		t.Fatalf("ops must see both depts but not offline touchpoint: %v", opsResp)
	}
	opsCounts := asMap(opsResp["counts"])
	if r04AsInt(opsCounts["touchpoints"]) != 2 || r04AsInt(opsCounts["skills"]) != 6 || r04AsInt(opsCounts["tools"]) != 6 ||
		r04AsInt(opsCounts["trimmed_skills"]) != 0 || r04AsInt(opsCounts["trimmed_tools"]) != 0 {
		t.Fatalf("ops counts unexpected: %v", opsCounts)
	}
	rawOps, _ := json.Marshal(opsResp)
	if strings.Contains(string(rawOps), `"trimmed":true`) {
		t.Fatalf("S3 privileged caller must not receive trimmed entries: %s", string(rawOps))
	}

	auditAfter := r04AuditCount(t, a)
	if auditAfter != auditBefore+10 {
		t.Fatalf("capabilities queries must write nine read audits and the 401 denial audit: before=%d after=%d", auditBefore, auditAfter)
	}
	allRecs, err := a.Audit.List(0)
	if err != nil {
		t.Fatal(err)
	}
	newRecs := allRecs[auditBefore:]
	allowedReads := 0
	deniedReads := 0
	var deniedRec audit.Record
	for _, rec := range newRecs {
		if rec.EventType != audit.TypeAuth {
			t.Fatalf("capabilities query wrote unexpected audit type: %+v", rec)
		}
		detail := map[string]any{}
		if uerr := json.Unmarshal([]byte(rec.Detail), &detail); uerr != nil || detail["path"] != "/hub/v1/capabilities" {
			t.Fatalf("capabilities audit detail unexpected: %q err=%v", rec.Detail, uerr)
		}
		switch rec.Decision {
		case "allowed":
			allowedReads++
			if detail["method"] != http.MethodGet || detail["principal"] == "" || rec.RequesterID == "" || rec.Principal == nil || rec.Principal.AgentID != "northbound" {
				t.Fatalf("capabilities read audit unexpected: %+v detail=%v", rec, detail)
			}
		case "denied":
			deniedReads++
			deniedRec = rec
			if detail["code"] != hub.CodeAuthInvalid || detail["principal"] != "" || detail["method"] != http.MethodGet {
				t.Fatalf("capabilities 401 audit detail unexpected: %q", rec.Detail)
			}
		default:
			t.Fatalf("capabilities audit decision unexpected: %+v", rec)
		}
	}
	if allowedReads != 9 || deniedReads != 1 {
		t.Fatalf("capabilities audit counts unexpected: allowed=%d denied=%d", allowedReads, deniedReads)
	}
	if deniedRec.Decision != "denied" || deniedRec.RequesterID != "" || deniedRec.Principal == nil || deniedRec.Principal.AgentID != "northbound" {
		t.Fatalf("capabilities 401 denial record unexpected: %+v", deniedRec)
	}
	deny, _, st := r04RestHeaders(t, base, nil, http.MethodPost, "/hub/v1/intents", aliceTok, nil, map[string]any{
		"text": "try forbidden skill", "idempotency_key": "r04-cap-admission",
		"task_hint": map[string]any{"skill_id": "skill-write", "touchpoint_id": "tp-main"},
	})
	if st != 403 || deny["code"] != hub.CodeForbidden {
		t.Fatalf("capabilities query must not grant admission: %d %v", st, deny)
	}
}

func TestR04EventResumeCursor(t *testing.T) {
	a, signToken, _ := startMS07App(t, nil)
	base := "http://" + a.NorthboundAddr()
	aliceTok := signToken("alice", "it-ops", []string{"requester"}, []string{"svc.read"}, "S1", "jti-r04-ev-alice")
	opsTok := signToken("ops", "it-ops", []string{"platform_ops", "oncall"}, []string{"*"}, "S3", "jti-r04-ev-ops")
	tpKP, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	ms07RegisterTouchpoint(t, a, "tp-r04", tpKP)
	now := time.Now().UnixMilli()
	payload1, _ := json.Marshal(map[string]any{"id": "r04-1"})
	payload2, _ := json.Marshal(map[string]any{"id": "r04-2", "secret": "R04_SECRET"})
	payload3, _ := json.Marshal(map[string]any{"id": "r04-3"})
	events := []*pb.Event{
		{EventId: "r04-ev-1", TouchpointId: "tp-r04", Source: "src", SchemaId: "src.event", SchemaVersion: "1", Cursor: 1, DedupKey: "r04-d1", Priority: pb.Event_HIGH, Sensitivity: "S1", OccurredAtMs: now, Payload: payload1, TraceId: "trace-r04-1", EntityId: "e1", EventType: "src.created"},
		{EventId: "r04-ev-2", TouchpointId: "tp-r04", Source: "src", SchemaId: "src.event", SchemaVersion: "1", Cursor: 2, DedupKey: "r04-d2", Priority: pb.Event_HIGH, Sensitivity: "S2", OccurredAtMs: now, Payload: payload2, TraceId: "trace-r04-2", EntityId: "e2", EventType: "src.created"},
		{EventId: "r04-ev-3", TouchpointId: "tp-r04", Source: "src", SchemaId: "src.event", SchemaVersion: "1", Cursor: 3, DedupKey: "r04-d3", Priority: pb.Event_HIGH, Sensitivity: "S1", OccurredAtMs: now, Payload: payload3, TraceId: "trace-r04-3", EntityId: "e3", EventType: "src.created"},
	}
	for _, ev := range events {
		if _, aerr := a.Store.AppendEvent(ev.TouchpointId, ev, now, 60000); aerr != nil {
			t.Fatal(aerr)
		}
	}

	byAfter, _, st := r04RestHeaders(t, base, nil, http.MethodGet, "/hub/v1/events?after_seq=1&limit=50", aliceTok, nil, nil)
	if st != 200 {
		t.Fatalf("events after_seq failed: %d %v", st, byAfter)
	}
	listAfter := asList(byAfter["events"])
	if len(listAfter) != 2 || r04AsInt(asMap(listAfter[0])["seq"]) != 2 || r04AsInt(asMap(listAfter[1])["seq"]) != 3 {
		t.Fatalf("after_seq=1 window unexpected: %v", listAfter)
	}
	if asMap(listAfter[0])["trimmed"] != true || asMap(listAfter[0])["payload"] != nil {
		t.Fatalf("S2 event must stay trimmed for S1 caller: %v", listAfter[0])
	}
	if r04AsInt(byAfter["after_seq"]) != 1 {
		t.Fatalf("after_seq echo unexpected: %v", byAfter)
	}

	byHeader, hdr, st := r04RestHeaders(t, base, nil, http.MethodGet, "/hub/v1/events?limit=50", aliceTok, map[string]string{"Last-Event-ID": "1"}, nil)
	if st != 200 {
		t.Fatalf("events Last-Event-ID failed: %d %v", st, byHeader)
	}
	if hdr.Get("X-Correlation-Id") == "" || hdr.Get("X-Correlation-Id") != hdr.Get("X-Trace-Id") {
		t.Fatalf("events correlation header unexpected: %v", hdr)
	}
	listHeader := asList(byHeader["events"])
	if len(listHeader) != 2 || r04AsInt(asMap(listHeader[0])["seq"]) != 2 || r04AsInt(asMap(listHeader[1])["seq"]) != 3 {
		t.Fatalf("Last-Event-ID=1 window unexpected: %v", listHeader)
	}
	if asMap(listHeader[0])["event_id"] != asMap(listAfter[0])["event_id"] || asMap(listHeader[1])["event_id"] != asMap(listAfter[1])["event_id"] {
		t.Fatalf("Last-Event-ID and after_seq windows differ: header=%v after=%v", listHeader, listAfter)
	}

	byHeader2, _, st := r04RestHeaders(t, base, nil, http.MethodGet, "/hub/v1/events?limit=50", aliceTok, map[string]string{"Last-Event-ID": "2"}, nil)
	if st != 200 {
		t.Fatalf("events Last-Event-ID=2 failed: %d %v", st, byHeader2)
	}
	listHeader2 := asList(byHeader2["events"])
	if len(listHeader2) != 1 || r04AsInt(asMap(listHeader2[0])["seq"]) != 3 {
		t.Fatalf("Last-Event-ID=2 window unexpected: %v", listHeader2)
	}

	precedence, _, st := r04RestHeaders(t, base, nil, http.MethodGet, "/hub/v1/events?after_seq=2&limit=50", aliceTok, map[string]string{"Last-Event-ID": "0"}, nil)
	if st != 200 || len(asList(precedence["events"])) != 1 || r04AsInt(asMap(asList(precedence["events"])[0])["seq"]) != 3 {
		t.Fatalf("after_seq must take precedence over Last-Event-ID: %d %v", st, precedence)
	}

	oldClient, _, st := r04RestHeaders(t, base, nil, http.MethodGet, "/hub/v1/events?limit=50", aliceTok, nil, nil)
	if st != 200 || len(asList(oldClient["events"])) != 3 || r04AsInt(oldClient["after_seq"]) != 0 {
		t.Fatalf("old client without cursor must keep default window: %d %v", st, oldClient)
	}

	opsHeader, _, st := r04RestHeaders(t, base, nil, http.MethodGet, "/hub/v1/events?limit=50", opsTok, map[string]string{"Last-Event-ID": "1"}, nil)
	if st != 200 {
		t.Fatalf("ops events failed: %d %v", st, opsHeader)
	}
	opsList := asList(opsHeader["events"])
	if len(opsList) != 2 || asMap(opsList[0])["trimmed"] != nil || asMap(opsList[0])["payload"] == nil {
		t.Fatalf("S3 caller must still see full S2 event: %v", opsList)
	}

	badHeader, _, st := r04RestHeaders(t, base, nil, http.MethodGet, "/hub/v1/events", aliceTok, map[string]string{"Last-Event-ID": "abc"}, nil)
	if st != 400 || badHeader["code"] != hub.CodeUnsupportedType || badHeader["correlation_id"] == "" {
		t.Fatalf("invalid Last-Event-ID must be 400 with correlation_id: %d %v", st, badHeader)
	}
	badQuery, _, st := r04RestHeaders(t, base, nil, http.MethodGet, "/hub/v1/events?after_seq=oops", aliceTok, nil, nil)
	if st != 400 || badQuery["code"] != hub.CodeUnsupportedType {
		t.Fatalf("invalid after_seq must be 400: %d %v", st, badQuery)
	}
	unauth, _, st := r04RestHeaders(t, base, nil, http.MethodGet, "/hub/v1/events", "", nil, nil)
	if st != 401 || unauth["code"] != hub.CodeAuthInvalid || unauth["correlation_id"] == "" {
		t.Fatalf("unauthenticated events must be 401 with correlation_id: %d %v", st, unauth)
	}
}

func TestR04WebSocketAndNotificationsResume(t *testing.T) {
	_, _, stub, tlsCfg, base := newTestHubServer(t, nil)
	seedStubTokens(stub)
	alice := mustDialClient(t, base, tlsCfg, "alice-token", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, herr := alice.SubmitIntent(ctx, hub.IntentRequest{Text: "r04 pull first", IdempotencyKey: "r04-pull-1"}); herr != nil {
		t.Fatalf("first intent failed: %v", herr)
	}
	var firstEvents []northbound.PullEvent
	var firstLatest int64
	waitUntil(t, 3*time.Second, "first pull events dispatched", func() bool {
		evs, latest, herr := alice.Pull(ctx, 0)
		if herr != nil {
			return false
		}
		if len(evs) == 0 {
			return false
		}
		firstEvents = evs
		firstLatest = latest
		return true
	})
	if firstEvents[0].Seq != 1 {
		t.Fatalf("pull seq must start at 1: %+v", firstEvents)
	}
	if _, herr := alice.SubmitIntent(ctx, hub.IntentRequest{Text: "r04 pull second", IdempotencyKey: "r04-pull-2"}); herr != nil {
		t.Fatalf("second intent failed: %v", herr)
	}
	var resumed []northbound.PullEvent
	waitUntil(t, 3*time.Second, "second pull events dispatched", func() bool {
		evs, _, herr := alice.Pull(ctx, firstLatest)
		if herr != nil || len(evs) == 0 {
			return false
		}
		resumed = evs
		return true
	})
	if resumed[0].Seq != firstLatest+1 {
		t.Fatalf("since_seq resume must start after cursor: latest=%d got=%+v", firstLatest, resumed)
	}
	again, _, herr := alice.Pull(ctx, firstLatest)
	if herr != nil || len(again) != len(resumed) || again[0].Seq != resumed[0].Seq {
		t.Fatalf("same cursor pull must be stable: %+v vs %+v", again, resumed)
	}

	aliasReply, herr := alice.Request(ctx, northbound.TypeSubscriptionPull, map[string]any{"after_seq": firstLatest})
	if herr != nil {
		t.Fatalf("after_seq alias pull failed: %v", herr)
	}
	aliasPayload := map[string]any{}
	if err := northbound.DecodePayload(aliasReply, &aliasPayload); err != nil {
		t.Fatal(err)
	}
	aliasEvents := asList(aliasPayload["events"])
	if len(aliasEvents) != len(resumed) || r04AsInt(asMap(aliasEvents[0])["seq"]) != r04AsInt(resumed[0].Seq) {
		t.Fatalf("after_seq alias must return same window: %v vs %+v", aliasEvents, resumed)
	}

	oldPullReply, herr := alice.Request(ctx, northbound.TypeSubscriptionPull, map[string]any{})
	if herr != nil {
		t.Fatalf("old client pull without cursor failed: %v", herr)
	}
	oldPullPayload := map[string]any{}
	if err := northbound.DecodePayload(oldPullReply, &oldPullPayload); err != nil {
		t.Fatal(err)
	}
	if len(asList(oldPullPayload["events"])) < len(resumed)+len(firstEvents) {
		t.Fatalf("pull without cursor must return full queue: %v", oldPullPayload)
	}

	notif, _, st := r04RestHeaders(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?since_seq="+itoa64(firstLatest)+"&session_id="+alice.SessionID, "alice-token", nil, nil)
	if st != 200 {
		t.Fatalf("notifications since_seq failed: %d %v", st, notif)
	}
	notifEvents := asList(notif["events"])
	if len(notifEvents) != len(resumed) || r04AsInt(asMap(notifEvents[0])["seq"]) != r04AsInt(resumed[0].Seq) {
		t.Fatalf("notifications since_seq must match WS pull: %v vs %+v", notifEvents, resumed)
	}
	notifHeader, _, st := r04RestHeaders(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?session_id="+alice.SessionID, "alice-token", map[string]string{"Last-Event-ID": itoa64(firstLatest)}, nil)
	if st != 200 {
		t.Fatalf("notifications Last-Event-ID failed: %d %v", st, notifHeader)
	}
	notifHeaderEvents := asList(notifHeader["events"])
	if len(notifHeaderEvents) != len(resumed) || r04AsInt(asMap(notifHeaderEvents[0])["seq"]) != r04AsInt(resumed[0].Seq) {
		t.Fatalf("notifications Last-Event-ID must match since_seq: %v vs %+v", notifHeaderEvents, resumed)
	}
	notifAfter, _, st := r04RestHeaders(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?after_seq="+itoa64(firstLatest)+"&session_id="+alice.SessionID, "alice-token", nil, nil)
	if st != 200 || len(asList(notifAfter["events"])) != len(resumed) {
		t.Fatalf("notifications after_seq alias must match since_seq: %d %v", st, notifAfter)
	}
	badNotif, _, st := r04RestHeaders(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?session_id="+alice.SessionID, "alice-token", map[string]string{"Last-Event-ID": "bad"}, nil)
	if st != 400 || badNotif["code"] != hub.CodeUnsupportedType {
		t.Fatalf("invalid notifications cursor must be 400: %d %v", st, badNotif)
	}
}

func itoa64(v int64) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func TestR04IntentConversationIDOptional(t *testing.T) {
	a, signToken, _ := startMS07App(t, nil)
	base := "http://" + a.NorthboundAddr()
	aliceTok := signToken("alice", "it-ops", []string{"requester"}, []string{"svc.read"}, "S1", "jti-r04-conv-alice")
	tpKP, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	ms07RegisterTouchpoint(t, a, "tp-r04c", tpKP)
	hint := map[string]any{"skill_id": "skill-1", "touchpoint_id": "tp-r04c"}

	oldResp, _, st := r04RestHeaders(t, base, nil, http.MethodPost, "/hub/v1/intents", aliceTok, nil, map[string]any{
		"text": "triage alert", "idempotency_key": "r04-conv-old", "task_hint": hint,
	})
	if st != 200 || oldResp["task_id"] == "" {
		t.Fatalf("old client intent without conversation_id failed: %d %v", st, oldResp)
	}
	if _, has := oldResp["conversation_id"]; has {
		t.Fatalf("old client response must stay unchanged: %v", oldResp)
	}
	reqs := a.Recording.Requests()
	oldReq := reqs[len(reqs)-1]
	if oldReq.ConversationID != "" {
		t.Fatalf("old client must not set conversation_id: %+v", oldReq)
	}
	if _, has := oldReq.EventContext["conversation_id"]; has {
		t.Fatalf("old client event context must not gain conversation_id: %+v", oldReq.EventContext)
	}

	newResp, _, st := r04RestHeaders(t, base, nil, http.MethodPost, "/hub/v1/intents", aliceTok, nil, map[string]any{
		"text": "triage alert grouped", "idempotency_key": "r04-conv-new", "conversation_id": "conv-r04-123", "task_hint": hint,
	})
	if st != 200 || newResp["task_id"] == "" {
		t.Fatalf("new client intent with conversation_id failed: %d %v", st, newResp)
	}
	reqs = a.Recording.Requests()
	newReq := reqs[len(reqs)-1]
	if newReq.ConversationID != "conv-r04-123" || newReq.EventContext["conversation_id"] != "conv-r04-123" {
		t.Fatalf("conversation_id must propagate to task start and event context: %+v", newReq)
	}
	countAfterNew := len(a.Recording.Requests())

	retryOld, _, st := r04RestHeaders(t, base, nil, http.MethodPost, "/hub/v1/intents", aliceTok, nil, map[string]any{
		"text": "triage alert grouped", "idempotency_key": "r04-conv-new", "task_hint": hint,
	})
	if st != 200 || retryOld["task_id"] != newResp["task_id"] {
		t.Fatalf("idempotency must stay keyed by sub+idempotency_key regardless of conversation_id: %d %v", st, retryOld)
	}
	if len(a.Recording.Requests()) != countAfterNew {
		t.Fatalf("idempotent retry must not start a new task")
	}

	conflict, _, st := r04RestHeaders(t, base, nil, http.MethodPost, "/hub/v1/intents", aliceTok, nil, map[string]any{
		"text": "different content", "idempotency_key": "r04-conv-new", "task_hint": hint,
	})
	if st != 409 || conflict["code"] != hub.CodeIdempotencyConflict {
		t.Fatalf("same key different content must stay 409: %d %v", st, conflict)
	}

	longConv, _, st := r04RestHeaders(t, base, nil, http.MethodPost, "/hub/v1/intents", aliceTok, nil, map[string]any{
		"text": "too long conv", "idempotency_key": "r04-conv-long", "conversation_id": strings.Repeat("c", 257), "task_hint": hint,
	})
	if st != 400 || longConv["code"] != hub.CodeUnsupportedType {
		t.Fatalf("overlong conversation_id must be 400 ERR_CN_UNSUPPORTED_TYPE: %d %v", st, longConv)
	}

	client := mustDialClient(t, base, nil, aliceTok, fullCaps())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, herr := client.SubmitIntent(ctx, hub.IntentRequest{Text: "ws old intent", IdempotencyKey: "r04-conv-ws-old", TaskHint: &hub.TaskHint{SkillID: "skill-1", TouchpointID: "tp-r04c"}}); herr != nil {
		t.Fatalf("old ws client intent failed: %v", herr)
	}
	reqs = a.Recording.Requests()
	wsOld := reqs[len(reqs)-1]
	if wsOld.ConversationID != "" {
		t.Fatalf("old ws client must not set conversation_id: %+v", wsOld)
	}
	if _, has := wsOld.EventContext["conversation_id"]; has {
		t.Fatalf("old ws client event context must not gain conversation_id: %+v", wsOld.EventContext)
	}
	if _, herr := client.SubmitIntent(ctx, hub.IntentRequest{Text: "ws new intent", IdempotencyKey: "r04-conv-ws-new", ConversationID: "conv-ws-9", TaskHint: &hub.TaskHint{SkillID: "skill-1", TouchpointID: "tp-r04c"}}); herr != nil {
		t.Fatalf("new ws client intent with conversation_id failed: %v", herr)
	}
	reqs = a.Recording.Requests()
	wsNew := reqs[len(reqs)-1]
	if wsNew.ConversationID != "conv-ws-9" || wsNew.EventContext["conversation_id"] != "conv-ws-9" {
		t.Fatalf("ws conversation_id must propagate: %+v", wsNew)
	}

	now := time.Now().UnixMilli()
	task := &orchestration.TaskState{
		TaskID: "task-r04-conv", RunID: "run-1", WorkflowID: "wf-r04-conv", Status: orchestration.TaskReceived,
		TriggerID: "northbound", PolicyVersion: "northbound-v1", DeptID: "it-ops", Requester: "alice",
		MaxSensitivity: "S1", IntentSummary: "grouped", ConversationID: "conv-r04-123", Steps: []*orchestration.StepState{},
		ApprovalIDs: []string{}, ReceiptIDs: []string{}, CreatedAtMs: now, UpdatedAtMs: now,
	}
	if err := a.State.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	view, st := restCall(t, base, nil, http.MethodGet, "/hub/v1/tasks/task-r04-conv", aliceTok, nil)
	if st != 200 || view["conversation_id"] != "conv-r04-123" {
		t.Fatalf("task view must expose optional conversation_id for grouping: %d %v", st, view)
	}
	oldTask := &orchestration.TaskState{
		TaskID: "task-r04-conv-old", RunID: "run-1", WorkflowID: "wf-r04-conv-old", Status: orchestration.TaskReceived,
		TriggerID: "northbound", PolicyVersion: "northbound-v1", DeptID: "it-ops", Requester: "alice",
		MaxSensitivity: "S1", IntentSummary: "single turn", Steps: []*orchestration.StepState{},
		ApprovalIDs: []string{}, ReceiptIDs: []string{}, CreatedAtMs: now, UpdatedAtMs: now,
	}
	if err := a.State.CreateTask(oldTask); err != nil {
		t.Fatal(err)
	}
	oldView, st := restCall(t, base, nil, http.MethodGet, "/hub/v1/tasks/task-r04-conv-old", aliceTok, nil)
	if st != 200 {
		t.Fatalf("old task view failed: %d %v", st, oldView)
	}
	if _, has := oldView["conversation_id"]; has {
		t.Fatalf("task without conversation_id must not gain the field: %v", oldView)
	}
}
