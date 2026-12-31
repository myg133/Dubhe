package control

import (
	"errors"
	"net/http"
	"strings"

	"agentos/core/bridge"
	"agentos/core/hub"
	"agentos/shared/identity"
)

type BridgeAdminController interface {
	AdminIdentity() map[string]any
	AdminOverview() map[string]any
	CreateInvitation(actor string, ttlMs int64) (map[string]any, error)
	AdminListInvitations() []map[string]any
	DecideJoinRequest(requestID, decision, actor, comment string) (map[string]any, error)
	AdminJoinRequests() []map[string]any
	AdminJoinOut() []map[string]any
	StartJoin(actor string, in bridge.JoinStartInput) (map[string]any, error)
	AddPeer(actor string, spec bridge.PeerSpec) (map[string]any, error)
	UpdatePeer(actor, peerID string, patch bridge.PeerPatch) (map[string]any, error)
	RemovePeer(actor, peerID, reason string) (map[string]any, error)
	SetPeerEnabled(actor, peerID string, enabled bool) (map[string]any, error)
	PeerStatus(peerID string) (map[string]any, bool)
	FederationEnabled() bool
	ListCapabilityGrants(peerID, direction, state string) []bridge.CapabilityGrant
	CreateCapabilityGrants(actor, peerID string, inputs []bridge.CapabilityGrantInput) ([]bridge.CapabilityGrant, error)
	UpdateCapabilityGrant(actor, peerID, grantID string, patch bridge.CapabilityGrantPatch) (bridge.CapabilityGrant, error)
	DecideCapabilityGrant(actor, peerID, grantID, decision, comment string) (bridge.CapabilityGrant, error)
	SuspendCapabilityGrant(actor, peerID, grantID, reason string) (bridge.CapabilityGrant, error)
	ResumeCapabilityGrant(actor, peerID, grantID string) (bridge.CapabilityGrant, error)
	RevokeCapabilityGrant(actor, peerID, grantID, reason string) (bridge.CapabilityGrant, error)
	ImportCapabilityGrants(actor, peerID string) (map[string]any, error)
	SetPeerFederationMode(actor, peerID, mode string) (map[string]any, error)
	BatchDecideCapabilityGrants(actor, decision, comment string, items []hub.CapabilityGrantDecisionItem) ([]bridge.CapabilityGrant, error)
	PullCapabilityManifestSummary(actor, peerID, skillID, version string) (map[string]any, error)
	RenewCapabilityCard(actor, peerID string) (map[string]any, error)
	RefreshPeerCapabilityCard(actor, peerID string) (map[string]any, error)
	RequestKeyRotation(actor, reason string) (map[string]any, error)
	DecideKeyRotation(actor, rotationID, decision, comment string) (map[string]any, error)
	KeyRotationOverview() map[string]any
}

type statusCoder interface {
	HTTPStatus() int
	ErrorCode() string
}

func writeBridgeAdminError(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	var sc statusCoder
	if errors.As(err, &sc) {
		writeErr(w, sc.HTTPStatus(), sc.ErrorCode(), err.Error())
		return
	}
	writeErr(w, http.StatusInternalServerError, "internal", err.Error())
}

func (s *Server) bridgeAdmin(w http.ResponseWriter) (BridgeAdminController, bool) {
	if s.d.BridgeAdmin == nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "bridge is not enabled")
		return nil, false
	}
	return s.d.BridgeAdmin, true
}

func requireConfirmFlag(w http.ResponseWriter, confirm bool) bool {
	if !confirm {
		writeErr(w, http.StatusBadRequest, "confirmation_required", "strong confirmation is required (confirm=true)")
		return false
	}
	return true
}

func (s *Server) handleBridgeIdentity(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	adm, ok := s.bridgeAdmin(w)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, adm.AdminIdentity())
}

func (s *Server) handleBridgePeerList(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	adm, ok := s.bridgeAdmin(w)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, adm.AdminOverview())
}

func (s *Server) handleBridgePeerGet(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	adm, ok := s.bridgeAdmin(w)
	if !ok {
		return
	}
	item, found := adm.PeerStatus(r.PathValue("id"))
	if !found {
		writeErr(w, http.StatusNotFound, "not_found", "bridge peer not found")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) handleBridgePeerAdd(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	adm, ok := s.bridgeAdmin(w)
	if !ok {
		return
	}
	var req struct {
		PeerID         string   `json:"peer_id"`
		CoreID         string   `json:"core_id"`
		Endpoint       string   `json:"endpoint"`
		PublicKey      string   `json:"public_key"`
		CAFile         string   `json:"ca_file"`
		AllowedDepts   []string `json:"allowed_depts"`
		MaxSensitivity string   `json:"max_sensitivity"`
		Note           string   `json:"note"`
		Enabled        *bool    `json:"enabled"`
		Confirm        bool     `json:"confirm"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !requireConfirmFlag(w, req.Confirm) {
		return
	}
	actor := principalFrom(r).Subject
	spec := bridge.PeerSpec{
		PeerID: req.PeerID, CoreID: req.CoreID, Endpoint: req.Endpoint, PublicKey: req.PublicKey,
		CAFile: req.CAFile, AllowedDepts: req.AllowedDepts, MaxSensitivity: req.MaxSensitivity,
		Note: req.Note, Enabled: req.Enabled,
	}
	item, err := adm.AddPeer(actor, spec)
	if err != nil {
		writeBridgeAdminError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "peer": item})
}

func (s *Server) handleBridgePeerUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	adm, ok := s.bridgeAdmin(w)
	if !ok {
		return
	}
	var req struct {
		CoreID         *string   `json:"core_id"`
		Endpoint       *string   `json:"endpoint"`
		PublicKey      *string   `json:"public_key"`
		CAFile         *string   `json:"ca_file"`
		AllowedDepts   *[]string `json:"allowed_depts"`
		MaxSensitivity *string   `json:"max_sensitivity"`
		Note           *string   `json:"note"`
		Enabled        *bool     `json:"enabled"`
		Confirm        bool      `json:"confirm"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !requireConfirmFlag(w, req.Confirm) {
		return
	}
	patch := bridge.PeerPatch{
		CoreID: req.CoreID, Endpoint: req.Endpoint, PublicKey: req.PublicKey, CAFile: req.CAFile,
		AllowedDepts: req.AllowedDepts, MaxSensitivity: req.MaxSensitivity, Note: req.Note, Enabled: req.Enabled,
	}
	actor := principalFrom(r).Subject
	item, err := adm.UpdatePeer(actor, r.PathValue("id"), patch)
	if err != nil {
		writeBridgeAdminError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "peer": item})
}

func (s *Server) handleBridgePeerDelete(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	adm, ok := s.bridgeAdmin(w)
	if !ok {
		return
	}
	peerID := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		Confirm string `json:"confirm"`
		Reason  string `json:"reason"`
	}
	_ = decodeBody(r, &req)
	confirm := strings.TrimSpace(req.Confirm)
	if q := strings.TrimSpace(r.URL.Query().Get("confirm")); q != "" {
		confirm = q
	}
	if confirm != peerID {
		writeErr(w, http.StatusBadRequest, "confirmation_required", "delete requires confirm equal to peer_id")
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if q := strings.TrimSpace(r.URL.Query().Get("reason")); q != "" {
		reason = q
	}
	actor := principalFrom(r).Subject
	res, err := adm.RemovePeer(actor, peerID, reason)
	if err != nil {
		writeBridgeAdminError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleBridgePeerEnable(w http.ResponseWriter, r *http.Request) {
	s.handleBridgePeerToggle(w, r, true)
}

func (s *Server) handleBridgePeerDisable(w http.ResponseWriter, r *http.Request) {
	s.handleBridgePeerToggle(w, r, false)
}

func (s *Server) handleBridgePeerToggle(w http.ResponseWriter, r *http.Request, enabled bool) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	adm, ok := s.bridgeAdmin(w)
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
	actor := principalFrom(r).Subject
	item, err := adm.SetPeerEnabled(actor, r.PathValue("id"), enabled)
	if err != nil {
		writeBridgeAdminError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "peer": item})
}

func (s *Server) handleBridgeInviteCreate(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	adm, ok := s.bridgeAdmin(w)
	if !ok {
		return
	}
	var req struct {
		TTLMs   int64 `json:"ttl_ms"`
		Confirm bool  `json:"confirm"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !requireConfirmFlag(w, req.Confirm) {
		return
	}
	actor := principalFrom(r).Subject
	res, err := adm.CreateInvitation(actor, req.TTLMs)
	if err != nil {
		writeBridgeAdminError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (s *Server) handleBridgeInviteList(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	adm, ok := s.bridgeAdmin(w)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"invitations": adm.AdminListInvitations()})
}

func (s *Server) handleBridgeRequestList(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	adm, ok := s.bridgeAdmin(w)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"requests": adm.AdminJoinRequests(), "joins": adm.AdminJoinOut()})
}

func (s *Server) handleBridgeRequestDecision(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if hasAnyRole(p.Roles, s.rolePolicy().Auditor) {
		writeErr(w, http.StatusForbidden, identity.CodeRoleForbidden, "auditor is read-only")
		return
	}
	if s.d.Gov == nil || !s.d.Gov.ApproverAllowed(p.Subject, p.Roles) {
		writeErr(w, http.StatusForbidden, identity.CodeRoleForbidden, "approver role is required for bridge join decisions")
		return
	}
	adm, ok := s.bridgeAdmin(w)
	if !ok {
		return
	}
	var req struct {
		Decision string `json:"decision"`
		Comment  string `json:"comment"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := adm.DecideJoinRequest(r.PathValue("id"), req.Decision, p.Subject, req.Comment)
	if err != nil {
		writeBridgeAdminError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleBridgeJoinStart(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	adm, ok := s.bridgeAdmin(w)
	if !ok {
		return
	}
	var req struct {
		Endpoint       string   `json:"endpoint"`
		InviteCode     string   `json:"invite_code"`
		AllowedDepts   []string `json:"allowed_depts"`
		MaxSensitivity string   `json:"max_sensitivity"`
		Note           string   `json:"note"`
		OriginEndpoint string   `json:"origin_endpoint"`
		Confirm        bool     `json:"confirm"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !requireConfirmFlag(w, req.Confirm) {
		return
	}
	actor := principalFrom(r).Subject
	res, err := adm.StartJoin(actor, bridge.JoinStartInput{
		Endpoint: req.Endpoint, InviteCode: req.InviteCode, AllowedDepts: req.AllowedDepts,
		MaxSensitivity: req.MaxSensitivity, Note: req.Note, OriginEndpoint: req.OriginEndpoint,
	})
	if err != nil {
		writeBridgeAdminError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

func (s *Server) handleBridgeJoinList(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	adm, ok := s.bridgeAdmin(w)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"joins": adm.AdminJoinOut()})
}

type BridgeController interface {
	QuarantinePeer(peerID, actor, reason string) (int, int, error)
	UnquarantinePeer(peerID, actor, reason string) (bool, error)
	Status() map[string]any
}

func (s *Server) handleBridgeStatus(w http.ResponseWriter, r *http.Request) {
	if s.d.Bridge == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "peers": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, s.d.Bridge.Status())
}

func (s *Server) handleBridgeQuarantine(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	if s.d.Bridge == nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "bridge is not enabled")
		return
	}
	peerID := r.PathValue("id")
	var req struct {
		Reason string `json:"reason"`
	}
	_ = decodeBody(r, &req)
	actor := principalFrom(r).Subject
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "operator_quarantine"
	}
	tasks, approvals, err := s.d.Bridge.QuarantinePeer(peerID, actor, reason)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "peer_id": peerID, "quarantined": true, "canceled_tasks": tasks, "canceled_approvals": approvals})
}

func (s *Server) handleBridgeUnquarantine(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	if s.d.Bridge == nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "bridge is not enabled")
		return
	}
	peerID := r.PathValue("id")
	var req struct {
		Reason string `json:"reason"`
	}
	_ = decodeBody(r, &req)
	actor := principalFrom(r).Subject
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "operator_unquarantine"
	}
	released, err := s.d.Bridge.UnquarantinePeer(peerID, actor, reason)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "peer_id": peerID, "released": released})
}
