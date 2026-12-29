package control

import (
	"net/http"
	"strings"

	"agentos/core/governance"
	"agentos/core/orchestration"
	"agentos/core/store"
	"agentos/shared/identity"
)

func (s *Server) resolveApproverIdentity(r *http.Request, bodyApprover string) (governance.ApproverIdentity, int, string, string) {
	if authz := r.Header.Get("Authorization"); strings.HasPrefix(strings.ToLower(authz), "bearer ") {
		raw := strings.TrimSpace(authz[len("Bearer "):])
		claims, err := s.d.Gov.Identity().VerifyControlToken(raw)
		if err != nil {
			return governance.ApproverIdentity{}, http.StatusUnauthorized, identity.CodeControlTokenInvalid, "invalid IdP bearer token: " + err.Error()
		}
		if bodyApprover != "" && bodyApprover != claims.Subject {
			return governance.ApproverIdentity{}, http.StatusForbidden, "approval_error", "approver does not match IdP token subject"
		}
		chain := claims.EffectiveActChain()
		if len(chain) == 0 {
			chain = []string{claims.Subject}
		}
		if chain[len(chain)-1] != identity.CoreActor {
			chain = append(chain, identity.CoreActor)
		}
		return governance.ApproverIdentity{
			Subject: claims.Subject, Roles: append([]string(nil), claims.Roles...), DeptID: claims.DeptID,
			TokenID: claims.JTI, ActChain: chain, Source: "idp",
		}, 0, "", ""
	}
	p := principalFrom(r)
	if bodyApprover != "" && bodyApprover != p.Subject {
		return governance.ApproverIdentity{}, http.StatusForbidden, "approval_error", "approver must match authenticated principal or present an IdP bearer token"
	}
	return governance.ApproverIdentity{Subject: p.Subject, Roles: append([]string(nil), p.Roles...), Source: p.Method}, 0, "", ""
}

func (s *Server) handleApprovalDecision(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Decision string `json:"decision"`
		Approver string `json:"approver"`
		Comment  string `json:"comment"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	ident, status, code, msg := s.resolveApproverIdentity(r, req.Approver)
	if status != 0 {
		writeErr(w, status, code, msg)
		return
	}
	rec, cred, final, err := s.d.Gov.DecideApprovalAs(id, req.Decision, ident, req.Comment)
	if err != nil {
		msg := err.Error()
		status := http.StatusBadRequest
		switch {
		case strings.Contains(msg, "not found"):
			status = http.StatusNotFound
		case strings.Contains(msg, "not in the allowed"), strings.Contains(msg, "cannot approve"), strings.Contains(msg, "lacks approver role"), strings.Contains(msg, "quarantined"):
			status = http.StatusForbidden
		case strings.Contains(msg, "not pending"), strings.Contains(msg, "expired"), strings.Contains(msg, "already approved"):
			status = http.StatusConflict
		}

		if rec != nil {
			writeJSON(w, status, map[string]any{"error": "approval_error", "message": msg, "approval": rec})
			return
		}
		writeErr(w, status, "approval_error", msg)
		return
	}
	resp := map[string]any{"approval": rec, "final": final}
	if final && s.d.Orch != nil {
		sig := orchestration.ApprovalSignal{
			ApprovalID: rec.ApprovalID,
			Decision:   rec.Status,
			Approvers:  rec.Approvers,
			ArgsDigest: rec.ArgsDigest,
		}
		if rec.Status == governance.ApprovalApproved {
			sig.Decision = "approved"
			if cred == nil {
				c, err := rec.CredentialPB()
				if err == nil {
					cred = c
				}
			}
			if cred != nil {
				raw, err := store.MarshalProto(cred)
				if err == nil {
					sig.CredentialJSON = raw
				}
			}
		} else {
			sig.Decision = "rejected"
		}
		if err := s.d.Orch.SignalApproval(r.Context(), rec.TaskID, sig); err != nil {
			resp["signal_error"] = err.Error()
		} else {
			resp["signaled"] = true
		}
	}
	writeJSON(w, http.StatusOK, resp)
}
