package touchpoint

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPEPLocalAuditFailureErrorClassification(t *testing.T) {
	cases := []struct {
		name           string
		raw            string
		wantReason     string
		wantSideEffect bool
		wantDesc       string
	}{
		{name: "pre_exec", raw: "local_audit_failed", wantReason: "local_audit_failed", wantSideEffect: false, wantDesc: "local_audit_failed:not_executed"},
		{name: "after_exec", raw: "local_audit_failed_after_exec", wantReason: "local_audit_failed_after_exec", wantSideEffect: true, wantDesc: "local_audit_failed_after_exec:may_have_side_effect"},
		{name: "generic", raw: "boom: details", wantReason: "tool_error: boom: details", wantSideEffect: false, wantDesc: ""},
	}
	for i, tc := range cases {
		tp, s, coreKP := newTestTouchpoint(t)
		_, ticket := s.CreateAlert("db down", 1, "db")
		errText := tc.raw
		mcpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID int64 `json:"id"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad", 400)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"content": []map[string]any{{"type": "text", "text": errText}}, "isError": true},
			})
		}))
		t.Cleanup(mcpSrv.Close)
		tp.mcp = NewMCPClient(mcpSrv.URL, 3000)
		idem := "idem-audit-" + string(rune('a'+i))
		note := "note-" + string(rune('a'+i))
		params := ackParams(ticket.ID, note)
		approval := makeApproval(t, coreKP, "alerting.ack_ticket", idem, params, []string{"approver-a"}, time.Minute)
		tok := makeToken(t, coreKP, "tp-pep", []string{"alerting.ticket.ack"}, "S1", time.Minute)
		cmd := writeCommand(tok, ticket.ID, note, idem, approval)
		r := tp.pepExecute(context.Background(), cmd)
		verifyReceipt(t, tp, r)
		if r.Reason != tc.wantReason || r.SideEffect != tc.wantSideEffect || r.SideEffectDesc != tc.wantDesc {
			t.Fatalf("%s: receipt reason=%q side_effect=%v desc=%q, want reason=%q side_effect=%v desc=%q", tc.name, r.Reason, r.SideEffect, r.SideEffectDesc, tc.wantReason, tc.wantSideEffect, tc.wantDesc)
		}
		if r.Outcome != "failed" || r.Decision != "allowed" {
			t.Fatalf("%s: outcome=%s decision=%s", tc.name, r.Outcome, r.Decision)
		}
	}
}

func TestPEPToolErrorJSONCodeClassification(t *testing.T) {
	reason, sideEffect, desc := pepToolError(`{"error":"local_audit_failed_after_exec","message":"detail"}`)
	if reason != "local_audit_failed_after_exec" || !sideEffect || !strings.Contains(desc, "may_have_side_effect") {
		t.Fatalf("json code classification unexpected: %s %v %s", reason, sideEffect, desc)
	}
	reason, sideEffect, _ = pepToolError(`{"code":"local_audit_failed"}`)
	if reason != "local_audit_failed" || sideEffect {
		t.Fatalf("json pre-exec classification unexpected: %s %v", reason, sideEffect)
	}
}
