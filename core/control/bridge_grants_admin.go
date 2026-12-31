package control

import (
	"net/http"
	"strings"

	"agentos/core/bridge"
	"agentos/core/hub"
	"agentos/shared/identity"
)

func (s *Server) bridgeGrantController(w http.ResponseWriter) (BridgeAdminController, bool) {
	if s.d.BridgeAdmin == nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "bridge is not enabled")
		return nil, false
	}
	if !s.d.BridgeAdmin.FederationEnabled() {
		writeErr(w, http.StatusBadRequest, "bad_request", "bridge federation is not enabled")
		return nil, false
	}
	return s.d.BridgeAdmin, true
}

func (s *Server) bridgeGrantActor(w http.ResponseWriter, r *http.Request) (Principal, bool) {
	p := principalFrom(r)
	if hasAnyRole(p.Roles, s.rolePolicy().Auditor) {
		writeErr(w, http.StatusForbidden, identity.CodeRoleForbidden, "auditor is read-only")
		return Principal{}, false
	}
	return p, true
}

func (s *Server) bridgeGrantCanRequest(p Principal) bool {
	roles := append(append([]string{}, s.rolePolicy().Ops...), "domain_owner")
	return hasAnyRole(p.Roles, roles)
}

func (s *Server) bridgeGrantCanApprove(p Principal) bool {
	return s.d.Gov != nil && s.d.Gov.ApproverAllowed(p.Subject, p.Roles)
}

func (s *Server) requireBridgeGrantRequestRole(w http.ResponseWriter, p Principal) bool {
	if !s.bridgeGrantCanRequest(p) {
		writeErr(w, http.StatusForbidden, identity.CodeRoleForbidden, "ops or domain_owner role is required for capability grant requests")
		return false
	}
	return true
}

func (s *Server) requireBridgeGrantApproverRole(w http.ResponseWriter, p Principal) bool {
	if !s.bridgeGrantCanApprove(p) {
		writeErr(w, http.StatusForbidden, identity.CodeRoleForbidden, "approver role is required for capability grant decisions")
		return false
	}
	return true
}

func (s *Server) requireBridgeGrantManageRole(w http.ResponseWriter, p Principal) bool {
	if s.bridgeGrantCanRequest(p) || s.bridgeGrantCanApprove(p) {
		return true
	}
	writeErr(w, http.StatusForbidden, identity.CodeRoleForbidden, "ops, domain_owner or approver role is required")
	return false
}

func (s *Server) handleBridgeGrantListAll(w http.ResponseWriter, r *http.Request) {
	p, ok := s.bridgeGrantActor(w, r)
	if !ok {
		return
	}
	if !s.requireBridgeGrantManageRole(w, p) {
		return
	}
	adm, ok := s.bridgeGrantController(w)
	if !ok {
		return
	}
	q := r.URL.Query()
	grants := adm.ListCapabilityGrants(strings.TrimSpace(q.Get("peer_id")), strings.TrimSpace(q.Get("direction")), strings.TrimSpace(q.Get("state")))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "grants": grants})
}

func (s *Server) handleBridgeGrantListPeer(w http.ResponseWriter, r *http.Request) {
	p, ok := s.bridgeGrantActor(w, r)
	if !ok {
		return
	}
	if !s.requireBridgeGrantManageRole(w, p) {
		return
	}
	adm, ok := s.bridgeGrantController(w)
	if !ok {
		return
	}
	peerID := strings.TrimSpace(r.PathValue("id"))
	if _, found := adm.PeerStatus(peerID); !found {
		writeErr(w, http.StatusNotFound, "not_found", "bridge peer not found")
		return
	}
	q := r.URL.Query()
	grants := adm.ListCapabilityGrants(peerID, strings.TrimSpace(q.Get("direction")), strings.TrimSpace(q.Get("state")))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "peer_id": peerID, "grants": grants})
}

func (s *Server) handleBridgeGrantCreate(w http.ResponseWriter, r *http.Request) {
	p, ok := s.bridgeGrantActor(w, r)
	if !ok {
		return
	}
	if !s.requireBridgeGrantRequestRole(w, p) {
		return
	}
	adm, ok := s.bridgeGrantController(w)
	if !ok {
		return
	}
	var req struct {
		Confirm bool                          `json:"confirm"`
		Items   []bridge.CapabilityGrantInput `json:"items"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !requireConfirmFlag(w, req.Confirm) {
		return
	}
	grants, err := adm.CreateCapabilityGrants(p.Subject, strings.TrimSpace(r.PathValue("id")), req.Items)
	if err != nil {
		writeBridgeAdminError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "grants": grants})
}

func (s *Server) handleBridgeGrantUpdate(w http.ResponseWriter, r *http.Request) {
	p, ok := s.bridgeGrantActor(w, r)
	if !ok {
		return
	}
	if !s.requireBridgeGrantRequestRole(w, p) {
		return
	}
	adm, ok := s.bridgeGrantController(w)
	if !ok {
		return
	}
	var req struct {
		Confirm bool `json:"confirm"`
		bridge.CapabilityGrantPatch
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !requireConfirmFlag(w, req.Confirm) {
		return
	}
	grant, err := adm.UpdateCapabilityGrant(p.Subject, strings.TrimSpace(r.PathValue("id")), strings.TrimSpace(r.PathValue("grant_id")), req.CapabilityGrantPatch)
	if err != nil {
		writeBridgeAdminError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "grant": grant})
}

func (s *Server) handleBridgeGrantDecision(w http.ResponseWriter, r *http.Request, decision string) {
	p, ok := s.bridgeGrantActor(w, r)
	if !ok {
		return
	}
	if !s.requireBridgeGrantApproverRole(w, p) {
		return
	}
	adm, ok := s.bridgeGrantController(w)
	if !ok {
		return
	}
	var req struct {
		Confirm bool   `json:"confirm"`
		Comment string `json:"comment"`
		Reason  string `json:"reason"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !requireConfirmFlag(w, req.Confirm) {
		return
	}
	comment := strings.TrimSpace(req.Comment)
	if comment == "" {
		comment = strings.TrimSpace(req.Reason)
	}
	grant, err := adm.DecideCapabilityGrant(p.Subject, strings.TrimSpace(r.PathValue("id")), strings.TrimSpace(r.PathValue("grant_id")), decision, comment)
	if err != nil {
		writeBridgeAdminError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "grant": grant})
}

func (s *Server) handleBridgeGrantApprove(w http.ResponseWriter, r *http.Request) {
	s.handleBridgeGrantDecision(w, r, "approved")
}

func (s *Server) handleBridgeGrantReject(w http.ResponseWriter, r *http.Request) {
	s.handleBridgeGrantDecision(w, r, "rejected")
}

func (s *Server) handleBridgeGrantStateChange(w http.ResponseWriter, r *http.Request, action string) {
	p, ok := s.bridgeGrantActor(w, r)
	if !ok {
		return
	}
	if !s.requireBridgeGrantManageRole(w, p) {
		return
	}
	adm, ok := s.bridgeGrantController(w)
	if !ok {
		return
	}
	var req struct {
		Confirm bool   `json:"confirm"`
		Reason  string `json:"reason"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !requireConfirmFlag(w, req.Confirm) {
		return
	}
	peerID := strings.TrimSpace(r.PathValue("id"))
	grantID := strings.TrimSpace(r.PathValue("grant_id"))
	var grant bridge.CapabilityGrant
	var err error
	switch action {
	case "suspend":
		grant, err = adm.SuspendCapabilityGrant(p.Subject, peerID, grantID, strings.TrimSpace(req.Reason))
	case "resume":
		grant, err = adm.ResumeCapabilityGrant(p.Subject, peerID, grantID)
	default:
		grant, err = adm.RevokeCapabilityGrant(p.Subject, peerID, grantID, strings.TrimSpace(req.Reason))
	}
	if err != nil {
		writeBridgeAdminError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "grant": grant})
}

func (s *Server) handleBridgeGrantSuspend(w http.ResponseWriter, r *http.Request) {
	s.handleBridgeGrantStateChange(w, r, "suspend")
}

func (s *Server) handleBridgeGrantResume(w http.ResponseWriter, r *http.Request) {
	s.handleBridgeGrantStateChange(w, r, "resume")
}

func (s *Server) handleBridgeGrantRevoke(w http.ResponseWriter, r *http.Request) {
	s.handleBridgeGrantStateChange(w, r, "revoke")
}

func (s *Server) handleBridgeGrantImport(w http.ResponseWriter, r *http.Request) {
	p, ok := s.bridgeGrantActor(w, r)
	if !ok {
		return
	}
	if !s.requireBridgeGrantRequestRole(w, p) {
		return
	}
	adm, ok := s.bridgeGrantController(w)
	if !ok {
		return
	}
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !requireConfirmFlag(w, req.Confirm) {
		return
	}
	res, err := adm.ImportCapabilityGrants(p.Subject, strings.TrimSpace(r.PathValue("id")))
	if err != nil {
		writeBridgeAdminError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleBridgeGrantBatchDecision(w http.ResponseWriter, r *http.Request) {
	p, ok := s.bridgeGrantActor(w, r)
	if !ok {
		return
	}
	if !s.requireBridgeGrantApproverRole(w, p) {
		return
	}
	adm, ok := s.bridgeGrantController(w)
	if !ok {
		return
	}
	var req struct {
		Confirm  bool                              `json:"confirm"`
		Decision string                            `json:"decision"`
		Comment  string                            `json:"comment"`
		Reason   string                            `json:"reason"`
		Items    []hub.CapabilityGrantDecisionItem `json:"items"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !requireConfirmFlag(w, req.Confirm) {
		return
	}
	comment := strings.TrimSpace(req.Comment)
	if comment == "" {
		comment = strings.TrimSpace(req.Reason)
	}
	grants, err := adm.BatchDecideCapabilityGrants(p.Subject, req.Decision, comment, req.Items)
	if err != nil {
		writeBridgeAdminError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "grants": grants})
}

func (s *Server) handleBridgeManifestPull(w http.ResponseWriter, r *http.Request) {
	p, ok := s.bridgeGrantActor(w, r)
	if !ok {
		return
	}
	if !s.requireBridgeGrantManageRole(w, p) {
		return
	}
	adm, ok := s.bridgeGrantController(w)
	if !ok {
		return
	}
	var req struct {
		SkillID string `json:"skill_id"`
		Version string `json:"version"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	skillID := strings.TrimSpace(req.SkillID)
	if skillID == "" {
		skillID = strings.TrimSpace(r.URL.Query().Get("skill_id"))
	}
	version := strings.TrimSpace(req.Version)
	if version == "" {
		version = strings.TrimSpace(r.URL.Query().Get("version"))
	}
	view, err := adm.PullCapabilityManifestSummary(p.Subject, strings.TrimSpace(r.PathValue("id")), skillID, version)
	if err != nil {
		writeBridgeAdminError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "summary": view})
}

func (s *Server) handleBridgeCapabilityCardRenew(w http.ResponseWriter, r *http.Request) {
	p, ok := s.bridgeGrantActor(w, r)
	if !ok {
		return
	}
	if !s.requireBridgeGrantManageRole(w, p) {
		return
	}
	adm, ok := s.bridgeGrantController(w)
	if !ok {
		return
	}
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !requireConfirmFlag(w, req.Confirm) {
		return
	}
	view, err := adm.RenewCapabilityCard(p.Subject, strings.TrimSpace(r.PathValue("id")))
	if err != nil {
		writeBridgeAdminError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "capability_card": view})
}

func (s *Server) handleBridgeCapabilityCardRefresh(w http.ResponseWriter, r *http.Request) {
	p, ok := s.bridgeGrantActor(w, r)
	if !ok {
		return
	}
	if !s.requireBridgeGrantManageRole(w, p) {
		return
	}
	adm, ok := s.bridgeGrantController(w)
	if !ok {
		return
	}
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !requireConfirmFlag(w, req.Confirm) {
		return
	}
	view, err := adm.RefreshPeerCapabilityCard(p.Subject, strings.TrimSpace(r.PathValue("id")))
	if err != nil {
		writeBridgeAdminError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "capability_card": view})
}

func (s *Server) handleBridgeKeyRotationGet(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	adm, ok := s.bridgeAdmin(w)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, adm.KeyRotationOverview())
}

func (s *Server) handleBridgeKeyRotationRequest(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	adm, ok := s.bridgeAdmin(w)
	if !ok {
		return
	}
	var req struct {
		Reason  string `json:"reason"`
		Confirm bool   `json:"confirm"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !requireConfirmFlag(w, req.Confirm) {
		return
	}
	p := principalFrom(r)
	res, err := adm.RequestKeyRotation(p.Subject, strings.TrimSpace(req.Reason))
	if err != nil {
		writeBridgeAdminError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "rotation": res})
}

func (s *Server) handleBridgeKeyRotationDecision(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if hasAnyRole(p.Roles, s.rolePolicy().Auditor) {
		writeErr(w, http.StatusForbidden, identity.CodeRoleForbidden, "auditor is read-only")
		return
	}
	if s.d.Gov == nil || !s.d.Gov.ApproverAllowed(p.Subject, p.Roles) {
		writeErr(w, http.StatusForbidden, identity.CodeRoleForbidden, "approver role is required for key rotation decisions")
		return
	}
	adm, ok := s.bridgeAdmin(w)
	if !ok {
		return
	}
	var req struct {
		Confirm  bool   `json:"confirm"`
		Decision string `json:"decision"`
		Comment  string `json:"comment"`
		Reason   string `json:"reason"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !requireConfirmFlag(w, req.Confirm) {
		return
	}
	comment := strings.TrimSpace(req.Comment)
	if comment == "" {
		comment = strings.TrimSpace(req.Reason)
	}
	res, err := adm.DecideKeyRotation(p.Subject, strings.TrimSpace(r.PathValue("rotation_id")), req.Decision, comment)
	if err != nil {
		writeBridgeAdminError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rotation": res})
}

func (s *Server) handleBridgeGrantMode(w http.ResponseWriter, r *http.Request) {
	p, ok := s.bridgeGrantActor(w, r)
	if !ok {
		return
	}
	if !s.requireBridgeGrantManageRole(w, p) {
		return
	}
	adm, ok := s.bridgeGrantController(w)
	if !ok {
		return
	}
	var req struct {
		Confirm bool   `json:"confirm"`
		Mode    string `json:"mode"`
		Reason  string `json:"reason"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !requireConfirmFlag(w, req.Confirm) {
		return
	}
	res, err := adm.SetPeerFederationMode(p.Subject, strings.TrimSpace(r.PathValue("id")), req.Mode)
	if err != nil {
		writeBridgeAdminError(w, err)
		return
	}
	if strings.TrimSpace(req.Reason) != "" {
		res["reason"] = strings.TrimSpace(req.Reason)
	}
	writeJSON(w, http.StatusOK, res)
}
