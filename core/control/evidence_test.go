package control

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/evidence"
	"agentos/core/store"
)

func TestControlEvidenceEntryReturnsStoredBundleAndAudits(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "evidence-control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	au := audit.New(st)
	ev := evidence.New(cfg, st, au)
	rec := evidence.StoredEvidence{
		EvidenceID: "evd-000000000077", TaskID: "task-1", TouchpointID: "tp-1",
		BundleJSON:  `{"evidence_id":"evd-000000000077","stop_reason":"done"}`,
		CreatedAtMs: 1, ExpiresAtMs: 2,
	}
	blob, _ := json.Marshal(rec)
	if err := st.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BEvidence)).Put([]byte(rec.EvidenceID), blob)
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTOS_TEST_EVIDENCE_TOKEN", "test-evidence-token")
	srv, err := New(Deps{
		Cfg: &config.Config{
			AdminTokenEnv: "AGENTOS_TEST_EVIDENCE_TOKEN",
			Security: config.SecurityConfig{Control: config.ControlSecurity{
				TokenRoles: []string{"auditor"},
			}},
		},
		Audit: au, Store: st, Evidence: ev,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/evidence/"+rec.EvidenceID, nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("X-Admin-Token", "test-evidence-token")
	resp := httptest.NewRecorder()
	srv.Handler().ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.Code, resp.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["evidence_id"] != rec.EvidenceID || body["bundle"] == nil {
		t.Fatalf("unexpected response: %v", body)
	}
	recs, _ := au.List(0)
	accessed := false
	for _, r := range recs {
		if r.EventType == audit.TypeEvidence && r.Decision == "evidence_accessed" && r.EvidenceID == rec.EvidenceID {
			accessed = true
		}
	}
	if !accessed {
		t.Fatal("evidence access audit record missing")
	}
	missing := httptest.NewRequest(http.MethodGet, "/api/evidence/evd-missing", nil)
	missing.RemoteAddr = "127.0.0.1:12345"
	missing.Header.Set("X-Admin-Token", "test-evidence-token")
	resp2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(resp2, missing)
	if resp2.Code != http.StatusNotFound {
		t.Fatalf("missing evidence status=%d", resp2.Code)
	}
}
