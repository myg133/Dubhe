package northbound

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"agentos/core/hub"
)

type BridgeAdmin interface {
	AdminOverview() map[string]any
	CreateInvitation(actor string, ttlMs int64) (map[string]any, error)
	AdminListInvitations() []map[string]any
	DecideJoinRequest(requestID, decision, actor, comment string) (map[string]any, error)
	AdminJoinRequests() []map[string]any
	AdminJoinOut() []map[string]any
	StartJoin(actor string, in hub.JoinStartInput) (map[string]any, error)
	AddPeer(actor string, spec hub.PeerSpec) (map[string]any, error)
	UpdatePeer(actor, peerID string, patch hub.PeerPatch) (map[string]any, error)
	RemovePeer(actor, peerID, reason string) (map[string]any, error)
	SetPeerEnabled(actor, peerID string, enabled bool) (map[string]any, error)
	PeerStatus(peerID string) (map[string]any, bool)
	QuarantinePeer(peerID, actor, reason string) (int, int, error)
	UnquarantinePeer(peerID, actor, reason string) (bool, error)
	Status() map[string]any
	FederationEnabled() bool
	ListCapabilityGrants(peerID, direction, state string) []hub.CapabilityGrant
	CreateCapabilityGrants(actor, peerID string, inputs []hub.CapabilityGrantInput) ([]hub.CapabilityGrant, error)
	UpdateCapabilityGrant(actor, peerID, grantID string, patch hub.CapabilityGrantPatch) (hub.CapabilityGrant, error)
	DecideCapabilityGrant(actor, peerID, grantID, decision, comment string) (hub.CapabilityGrant, error)
	SuspendCapabilityGrant(actor, peerID, grantID, reason string) (hub.CapabilityGrant, error)
	ResumeCapabilityGrant(actor, peerID, grantID string) (hub.CapabilityGrant, error)
	RevokeCapabilityGrant(actor, peerID, grantID, reason string) (hub.CapabilityGrant, error)
	ImportCapabilityGrants(actor, peerID string) (map[string]any, error)
	SetPeerFederationMode(actor, peerID, mode string) (map[string]any, error)
	BatchDecideCapabilityGrants(actor, decision, comment string, items []hub.CapabilityGrantDecisionItem) ([]hub.CapabilityGrant, error)
	PullCapabilityManifestSummary(actor, peerID, skillID, version string) (map[string]any, error)
	RenewCapabilityCard(actor, peerID string) (map[string]any, error)
	RefreshPeerCapabilityCard(actor, peerID string) (map[string]any, error)
	RequestKeyRotation(actor, reason string) (map[string]any, error)
	DecideKeyRotation(actor, rotationID, decision, comment string) (map[string]any, error)
	KeyRotationOverview() map[string]any
}

type bridgeStatusCoder interface {
	HTTPStatus() int
	ErrorCode() string
}

func writeBridgeAdminHubError(w http.ResponseWriter, err error) {
	var sc bridgeStatusCoder
	if errors.As(err, &sc) {
		code := hub.CodeUnsupportedType
		switch sc.HTTPStatus() {
		case http.StatusNotFound:
			code = hub.CodeNotFound
		case http.StatusConflict:
			code = hub.CodeConflict
		case http.StatusForbidden:
			code = hub.CodeForbidden
		case http.StatusTooManyRequests:
			code = hub.CodeRateLimited
		case http.StatusInternalServerError:
			code = hub.CodeInternal
		case http.StatusBadGateway:
			code = hub.CodeStreamUnavailable
		}
		he := hub.NewError(code, err.Error())
		he.Status = sc.HTTPStatus()
		he.ErrAlias = sc.ErrorCode()
		writeHubErrorGeneric(w, he)
		return
	}
	writeHubErrorGeneric(w, hub.NewError(hub.CodeInternal, err.Error()))
}

func writeHubErrorGeneric(w http.ResponseWriter, herr *hub.HubError) {
	status := herr.Status
	if status == 0 {
		status = hub.ErrorStatus(herr.Code)
	}
	if sw, ok := w.(*statusWriter); ok {
		sw.code = herr.Code
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(herr)
}

func (s *Server) bridgeAdminBackend() BridgeAdmin {
	s.extMu.RLock()
	defer s.extMu.RUnlock()
	return s.bridgeAdmin
}

func (s *Server) bridgeAdminPerms(ident hub.Identity) hub.ActionPermissions {
	if cb, ok := s.backend.(hub.ConsoleBackend); ok {
		return cb.Permissions(ident)
	}
	return hub.ActionPermissions{}
}

func (s *Server) bridgeAdminAuth(w http.ResponseWriter, r *http.Request) (hub.Identity, bool) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return hub.Identity{}, false
	}
	return ident, true
}

func requireBridgeOps(w http.ResponseWriter, ident hub.Identity, perms hub.ActionPermissions) bool {
	if !perms.Ops {
		writeHubErrorGeneric(w, hub.Errorf(hub.CodeForbidden, "principal %q lacks ops role for bridge administration", ident.Subject))
		return false
	}
	return true
}

func requireBridgeApprover(w http.ResponseWriter, ident hub.Identity, perms hub.ActionPermissions) bool {
	if !perms.Approver {
		writeHubErrorGeneric(w, hub.Errorf(hub.CodeForbidden, "principal %q is not an eligible approver for bridge join decisions", ident.Subject))
		return false
	}
	return true
}

func (s *Server) handleBridgeKeyRotationAdmin(w http.ResponseWriter, r *http.Request, parts []string) {
	ident, ok := s.bridgeAdminAuth(w, r)
	if !ok {
		return
	}
	admin := s.bridgeAdminBackend()
	if admin == nil {
		writeHubErrorGeneric(w, hub.NewError(hub.CodeNotFound, "bridge is not enabled"))
		return
	}
	perms := s.bridgeAdminPerms(ident)
	if perms.Auditor || perms.ReadOnly {
		writeBridgeGrantForbidden(w, "read-only principal cannot manage bridge key rotation")
		return
	}
	if len(parts) == 1 && r.Method == http.MethodGet {
		s.serveJSON(w, http.StatusOK, admin.KeyRotationOverview())
		return
	}
	if len(parts) == 1 && r.Method == http.MethodPost {
		s.handleBridgeKeyRotationRequest(w, r, ident, perms, admin)
		return
	}
	if len(parts) == 3 && parts[2] == "decision" && r.Method == http.MethodPost {
		s.handleBridgeKeyRotationDecision(w, r, ident, perms, admin, parts[1])
		return
	}
	writeHubErrorGeneric(w, hub.NewError(hub.CodeNotFound, "route not found: "+r.URL.Path))
}

func (s *Server) handleBridgeKeyRotationRequest(w http.ResponseWriter, r *http.Request, ident hub.Identity, perms hub.ActionPermissions, admin BridgeAdmin) {
	if !perms.Ops {
		writeHubErrorGeneric(w, hub.Errorf(hub.CodeForbidden, "ops role is required for bridge key rotation requests"))
		return
	}
	var req struct {
		Reason  string `json:"reason"`
		Confirm bool   `json:"confirm"`
	}
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	if !req.Confirm {
		writeBridgeGrantConfirmRequired(w)
		return
	}
	res, err := admin.RequestKeyRotation(ident.Subject, req.Reason)
	if err != nil {
		writeBridgeAdminHubError(w, err)
		return
	}
	s.serveJSON(w, http.StatusCreated, map[string]any{"ok": true, "rotation": res})
}

func (s *Server) handleBridgeKeyRotationDecision(w http.ResponseWriter, r *http.Request, ident hub.Identity, perms hub.ActionPermissions, admin BridgeAdmin, rotationID string) {
	if !perms.Approver {
		writeHubErrorGeneric(w, hub.Errorf(hub.CodeForbidden, "approver role is required for bridge key rotation decisions"))
		return
	}
	var req struct {
		Decision string `json:"decision"`
		Comment  string `json:"comment"`
		Confirm  bool   `json:"confirm"`
	}
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	if !req.Confirm {
		writeBridgeGrantConfirmRequired(w)
		return
	}
	res, err := admin.DecideKeyRotation(ident.Subject, rotationID, req.Decision, req.Comment)
	if err != nil {
		writeBridgeAdminHubError(w, err)
		return
	}
	s.serveJSON(w, http.StatusOK, map[string]any{"ok": true, "rotation": res})
}

func (s *Server) handleBridgeAdminREST(w http.ResponseWriter, r *http.Request) {
	ident, ok := s.bridgeAdminAuth(w, r)
	if !ok {
		return
	}
	admin := s.bridgeAdminBackend()
	if admin == nil {
		writeHubErrorGeneric(w, hub.NewError(hub.CodeNotFound, "bridge is not enabled"))
		return
	}
	perms := s.bridgeAdminPerms(ident)
	sub := strings.Trim(strings.TrimPrefix(r.URL.Path, "/hub/v1/bridge-admin/"), "/")
	parts := []string{}
	if sub != "" {
		parts = strings.Split(sub, "/")
	}
	switch {
	case len(parts) == 1 && parts[0] == "overview" && r.Method == http.MethodGet:
		ov := admin.AdminOverview()
		ov["can_ops"] = perms.Ops
		ov["can_approve"] = perms.Approver
		s.serveJSON(w, http.StatusOK, ov)
		return
	case len(parts) == 1 && parts[0] == "identity" && r.Method == http.MethodGet:
		s.serveJSON(w, http.StatusOK, admin.AdminOverview()["identity"])
		return
	case len(parts) == 2 && parts[0] == "peers" && r.Method == http.MethodGet:
		item, found := admin.PeerStatus(parts[1])
		if !found {
			writeHubErrorGeneric(w, hub.NewError(hub.CodeNotFound, "bridge peer not found"))
			return
		}
		s.serveJSON(w, http.StatusOK, item)
		return
	case len(parts) == 1 && parts[0] == "peers" && r.Method == http.MethodPost:
		if !requireBridgeOps(w, ident, perms) {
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
		if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
			s.writeHubError(w, herr)
			return
		}
		if !req.Confirm {
			writeHubErrorGeneric(w, hub.NewError(hub.CodeUnsupportedType, "strong confirmation is required (confirm=true)"))
			return
		}
		item, err := admin.AddPeer(ident.Subject, hub.PeerSpec{
			PeerID: req.PeerID, CoreID: req.CoreID, Endpoint: req.Endpoint, PublicKey: req.PublicKey,
			CAFile: req.CAFile, AllowedDepts: req.AllowedDepts, MaxSensitivity: req.MaxSensitivity,
			Note: req.Note, Enabled: req.Enabled,
		})
		if err != nil {
			writeBridgeAdminHubError(w, err)
			return
		}
		s.serveJSON(w, http.StatusCreated, map[string]any{"ok": true, "peer": item})
		return
	case len(parts) == 2 && parts[0] == "peers" && r.Method == http.MethodPatch:
		if !requireBridgeOps(w, ident, perms) {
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
		if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
			s.writeHubError(w, herr)
			return
		}
		if !req.Confirm {
			writeHubErrorGeneric(w, hub.NewError(hub.CodeUnsupportedType, "strong confirmation is required (confirm=true)"))
			return
		}
		item, err := admin.UpdatePeer(ident.Subject, parts[1], hub.PeerPatch{
			CoreID: req.CoreID, Endpoint: req.Endpoint, PublicKey: req.PublicKey, CAFile: req.CAFile,
			AllowedDepts: req.AllowedDepts, MaxSensitivity: req.MaxSensitivity, Note: req.Note, Enabled: req.Enabled,
		})
		if err != nil {
			writeBridgeAdminHubError(w, err)
			return
		}
		s.serveJSON(w, http.StatusOK, map[string]any{"ok": true, "peer": item})
		return
	case len(parts) == 2 && parts[0] == "peers" && r.Method == http.MethodDelete:
		if !requireBridgeOps(w, ident, perms) {
			return
		}
		peerID := strings.TrimSpace(parts[1])
		var req struct {
			Confirm string `json:"confirm"`
			Reason  string `json:"reason"`
		}
		_ = decodeJSONBody(w, r, s.maxMsg, &req)
		confirm := strings.TrimSpace(req.Confirm)
		if q := strings.TrimSpace(r.URL.Query().Get("confirm")); q != "" {
			confirm = q
		}
		if confirm != peerID {
			writeHubErrorGeneric(w, hub.NewError(hub.CodeUnsupportedType, "delete requires confirm equal to peer_id"))
			return
		}
		reason := strings.TrimSpace(req.Reason)
		if q := strings.TrimSpace(r.URL.Query().Get("reason")); q != "" {
			reason = q
		}
		res, err := admin.RemovePeer(ident.Subject, peerID, reason)
		if err != nil {
			writeBridgeAdminHubError(w, err)
			return
		}
		s.serveJSON(w, http.StatusOK, res)
		return
	case len(parts) == 3 && parts[0] == "peers" && (parts[2] == "enable" || parts[2] == "disable") && r.Method == http.MethodPost:
		if !requireBridgeOps(w, ident, perms) {
			return
		}
		var req struct {
			Confirm bool `json:"confirm"`
		}
		if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
			s.writeHubError(w, herr)
			return
		}
		if !req.Confirm {
			writeHubErrorGeneric(w, hub.NewError(hub.CodeUnsupportedType, "strong confirmation is required (confirm=true)"))
			return
		}
		item, err := admin.SetPeerEnabled(ident.Subject, parts[1], parts[2] == "enable")
		if err != nil {
			writeBridgeAdminHubError(w, err)
			return
		}
		s.serveJSON(w, http.StatusOK, map[string]any{"ok": true, "peer": item})
		return
	case len(parts) == 3 && parts[0] == "peers" && (parts[2] == "quarantine" || parts[2] == "unquarantine") && r.Method == http.MethodPost:
		if !requireBridgeOps(w, ident, perms) {
			return
		}
		var req struct {
			Reason string `json:"reason"`
		}
		_ = decodeJSONBody(w, r, s.maxMsg, &req)
		reason := strings.TrimSpace(req.Reason)
		if parts[2] == "quarantine" {
			if reason == "" {
				reason = "operator_quarantine"
			}
			tasks, approvals, err := admin.QuarantinePeer(parts[1], ident.Subject, reason)
			if err != nil {
				writeBridgeAdminHubError(w, err)
				return
			}
			s.serveJSON(w, http.StatusOK, map[string]any{"ok": true, "peer_id": parts[1], "quarantined": true, "canceled_tasks": tasks, "canceled_approvals": approvals})
			return
		}
		if reason == "" {
			reason = "operator_unquarantine"
		}
		released, err := admin.UnquarantinePeer(parts[1], ident.Subject, reason)
		if err != nil {
			writeBridgeAdminHubError(w, err)
			return
		}
		s.serveJSON(w, http.StatusOK, map[string]any{"ok": true, "peer_id": parts[1], "released": released})
		return
	case len(parts) == 1 && parts[0] == "invitations" && r.Method == http.MethodGet:
		s.serveJSON(w, http.StatusOK, map[string]any{"invitations": admin.AdminListInvitations()})
		return
	case len(parts) == 1 && parts[0] == "invitations" && r.Method == http.MethodPost:
		if !requireBridgeOps(w, ident, perms) {
			return
		}
		var req struct {
			TTLMs   int64 `json:"ttl_ms"`
			Confirm bool  `json:"confirm"`
		}
		if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
			s.writeHubError(w, herr)
			return
		}
		if !req.Confirm {
			writeHubErrorGeneric(w, hub.NewError(hub.CodeUnsupportedType, "strong confirmation is required (confirm=true)"))
			return
		}
		res, err := admin.CreateInvitation(ident.Subject, req.TTLMs)
		if err != nil {
			writeBridgeAdminHubError(w, err)
			return
		}
		s.serveJSON(w, http.StatusCreated, res)
		return
	case len(parts) == 1 && parts[0] == "requests" && r.Method == http.MethodGet:
		s.serveJSON(w, http.StatusOK, map[string]any{"requests": admin.AdminJoinRequests(), "joins": admin.AdminJoinOut()})
		return
	case len(parts) == 3 && parts[0] == "requests" && parts[2] == "decision" && r.Method == http.MethodPost:
		if !requireBridgeApprover(w, ident, perms) {
			return
		}
		var req struct {
			Decision string `json:"decision"`
			Comment  string `json:"comment"`
		}
		if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
			s.writeHubError(w, herr)
			return
		}
		res, err := admin.DecideJoinRequest(parts[1], req.Decision, ident.Subject, req.Comment)
		if err != nil {
			writeBridgeAdminHubError(w, err)
			return
		}
		s.serveJSON(w, http.StatusOK, res)
		return
	case len(parts) == 1 && parts[0] == "join" && r.Method == http.MethodGet:
		s.serveJSON(w, http.StatusOK, map[string]any{"joins": admin.AdminJoinOut()})
		return
	case len(parts) == 1 && parts[0] == "join" && r.Method == http.MethodPost:
		if !requireBridgeOps(w, ident, perms) {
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
		if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
			s.writeHubError(w, herr)
			return
		}
		if !req.Confirm {
			writeHubErrorGeneric(w, hub.NewError(hub.CodeUnsupportedType, "strong confirmation is required (confirm=true)"))
			return
		}
		res, err := admin.StartJoin(ident.Subject, hub.JoinStartInput{
			Endpoint: req.Endpoint, InviteCode: req.InviteCode, AllowedDepts: req.AllowedDepts,
			MaxSensitivity: req.MaxSensitivity, Note: req.Note, OriginEndpoint: req.OriginEndpoint,
		})
		if err != nil {
			writeBridgeAdminHubError(w, err)
			return
		}
		s.serveJSON(w, http.StatusAccepted, res)
		return
	}
	writeHubErrorGeneric(w, hub.NewError(hub.CodeNotFound, "route not found: "+r.URL.Path))
}
