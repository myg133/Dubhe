package northbound

import (
	"net/http"
	"strings"

	"agentos/core/hub"
)

func isBridgeGrantAdminPath(path string) bool {
	const prefix = "/hub/v1/bridge-admin/"
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	rest := strings.Trim(strings.TrimPrefix(path, prefix), "/")
	if rest == "key-rotation" || strings.HasPrefix(rest, "key-rotation/") {
		return true
	}
	if rest == "capability-grants" || strings.HasPrefix(rest, "capability-grants/") {
		return true
	}
	if strings.HasPrefix(rest, "peers/") && strings.Contains(rest, "/capability-grants") {
		return true
	}
	if strings.HasPrefix(rest, "peers/") && strings.Contains(rest, "/capability-manifests") {
		return true
	}
	if strings.HasPrefix(rest, "peers/") && strings.Contains(rest, "/capability-card") {
		return true
	}
	return strings.HasPrefix(rest, "peers/") && strings.HasSuffix(rest, "/federation-mode")
}

func bridgeGrantRequestAllowed(ident hub.Identity, perms hub.ActionPermissions) bool {
	if perms.Ops {
		return true
	}
	for _, role := range ident.Roles {
		if role == "domain_owner" || role == "*" {
			return true
		}
	}
	return false
}

func bridgeGrantManageAllowed(ident hub.Identity, perms hub.ActionPermissions) bool {
	return bridgeGrantRequestAllowed(ident, perms) || perms.Approver
}

func writeBridgeGrantForbidden(w http.ResponseWriter, msg string) {
	writeHubErrorGeneric(w, hub.Errorf(hub.CodeForbidden, "%s", msg))
}

func writeBridgeGrantConfirmRequired(w http.ResponseWriter) {
	writeHubErrorGeneric(w, hub.NewError(hub.CodeUnsupportedType, "strong confirmation is required (confirm=true)"))
}

func (s *Server) bridgeGrantAdminContext(w http.ResponseWriter, r *http.Request) (hub.Identity, hub.ActionPermissions, BridgeAdmin, bool) {
	ident, ok := s.bridgeAdminAuth(w, r)
	if !ok {
		return hub.Identity{}, hub.ActionPermissions{}, nil, false
	}
	admin := s.bridgeAdminBackend()
	if admin == nil {
		writeHubErrorGeneric(w, hub.NewError(hub.CodeNotFound, "bridge is not enabled"))
		return hub.Identity{}, hub.ActionPermissions{}, nil, false
	}
	if !admin.FederationEnabled() {
		writeHubErrorGeneric(w, hub.NewError(hub.CodeUnsupportedType, "bridge federation is not enabled"))
		return hub.Identity{}, hub.ActionPermissions{}, nil, false
	}
	perms := s.bridgeAdminPerms(ident)
	if perms.Auditor || perms.ReadOnly {
		writeBridgeGrantForbidden(w, "read-only principal cannot access capability grants")
		return hub.Identity{}, hub.ActionPermissions{}, nil, false
	}
	return ident, perms, admin, true
}

func (s *Server) handleBridgeGrantAdmin(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/hub/v1/bridge-admin/"), "/")
	parts := []string{}
	if rest != "" {
		parts = strings.Split(rest, "/")
	}
	if len(parts) == 0 {
		writeHubErrorGeneric(w, hub.NewError(hub.CodeNotFound, "route not found: "+r.URL.Path))
		return
	}
	if parts[0] == "key-rotation" {
		s.handleBridgeKeyRotationAdmin(w, r, parts)
		return
	}
	ident, perms, admin, ok := s.bridgeGrantAdminContext(w, r)
	if !ok {
		return
	}
	if parts[0] == "capability-grants" {
		s.handleBridgeGrantCollection(w, r, ident, perms, admin, parts)
		return
	}
	if len(parts) >= 3 && parts[0] == "peers" {
		s.handleBridgeGrantPeerPath(w, r, ident, perms, admin, parts)
		return
	}
	writeHubErrorGeneric(w, hub.NewError(hub.CodeNotFound, "route not found: "+r.URL.Path))
}

func (s *Server) handleBridgeGrantCollection(w http.ResponseWriter, r *http.Request, ident hub.Identity, perms hub.ActionPermissions, admin BridgeAdmin, parts []string) {
	if len(parts) == 1 && r.Method == http.MethodGet {
		s.handleBridgeGrantAdminListAll(w, r, ident, perms, admin)
		return
	}
	if len(parts) == 2 && parts[1] == "batch-decision" && r.Method == http.MethodPost {
		s.handleBridgeGrantAdminBatchDecision(w, r, ident, perms, admin)
		return
	}
	writeHubErrorGeneric(w, hub.NewError(hub.CodeNotFound, "route not found: "+r.URL.Path))
}

func (s *Server) handleBridgeGrantPeerPath(w http.ResponseWriter, r *http.Request, ident hub.Identity, perms hub.ActionPermissions, admin BridgeAdmin, parts []string) {
	if len(parts) == 3 && parts[2] == "federation-mode" && r.Method == http.MethodPost {
		s.handleBridgeGrantAdminMode(w, r, ident, perms, admin, parts[1])
		return
	}
	if parts[2] == "capability-grants" || parts[2] == "capability-manifests" || parts[2] == "capability-card" {
		s.routeBridgeGrantAdminPeer(w, r, ident, perms, admin, parts)
		return
	}
	writeHubErrorGeneric(w, hub.NewError(hub.CodeNotFound, "route not found: "+r.URL.Path))
}

func (s *Server) routeBridgeGrantAdminPeer(w http.ResponseWriter, r *http.Request, ident hub.Identity, perms hub.ActionPermissions, admin BridgeAdmin, parts []string) {
	peerID := parts[1]
	if len(parts) == 3 {
		s.routeBridgeGrantPeerRoot(w, r, ident, perms, admin, peerID)
		return
	}
	if len(parts) == 4 {
		s.routeBridgeGrantPeerSub(w, r, ident, perms, admin, peerID, parts)
		return
	}
	if len(parts) == 5 && r.Method == http.MethodPost {
		s.handleBridgeGrantAdminAction(w, r, ident, perms, admin, peerID, parts[3], parts[4])
		return
	}
	writeHubErrorGeneric(w, hub.NewError(hub.CodeNotFound, "route not found: "+r.URL.Path))
}

func (s *Server) routeBridgeGrantPeerRoot(w http.ResponseWriter, r *http.Request, ident hub.Identity, perms hub.ActionPermissions, admin BridgeAdmin, peerID string) {
	if r.Method == http.MethodGet {
		s.handleBridgeGrantAdminListPeer(w, r, ident, perms, admin, peerID)
		return
	}
	if r.Method == http.MethodPost {
		s.handleBridgeGrantAdminCreate(w, r, ident, perms, admin, peerID)
		return
	}
	writeHubErrorGeneric(w, hub.NewError(hub.CodeNotFound, "route not found: "+r.URL.Path))
}

func (s *Server) routeBridgeGrantPeerSub(w http.ResponseWriter, r *http.Request, ident hub.Identity, perms hub.ActionPermissions, admin BridgeAdmin, peerID string, parts []string) {
	if r.Method == http.MethodPatch {
		s.handleBridgeGrantAdminUpdate(w, r, ident, perms, admin, peerID, parts[3])
		return
	}
	if r.Method != http.MethodPost {
		writeHubErrorGeneric(w, hub.NewError(hub.CodeNotFound, "route not found: "+r.URL.Path))
		return
	}
	if parts[2] == "capability-grants" && parts[3] == "import" {
		s.handleBridgeGrantAdminImport(w, r, ident, perms, admin, peerID)
		return
	}
	if parts[2] == "capability-manifests" && parts[3] == "pull" {
		s.handleBridgeManifestPull(w, r, ident, perms, admin, peerID)
		return
	}
	if parts[2] == "capability-card" && (parts[3] == "renew" || parts[3] == "refresh") {
		s.handleBridgeCapabilityCardAction(w, r, ident, perms, admin, peerID, parts[3])
		return
	}
	writeHubErrorGeneric(w, hub.NewError(hub.CodeNotFound, "route not found: "+r.URL.Path))
}

func (s *Server) handleBridgeGrantAdminListAll(w http.ResponseWriter, r *http.Request, ident hub.Identity, perms hub.ActionPermissions, admin BridgeAdmin) {
	if !bridgeGrantManageAllowed(ident, perms) {
		writeBridgeGrantForbidden(w, "ops, domain_owner or approver role is required")
		return
	}
	q := r.URL.Query()
	peerID := strings.TrimSpace(q.Get("peer_id"))
	if peerID != "" {
		if _, found := admin.PeerStatus(peerID); !found {
			writeHubErrorGeneric(w, hub.NewError(hub.CodeNotFound, "bridge peer not found"))
			return
		}
	}
	grants := admin.ListCapabilityGrants(peerID, strings.TrimSpace(q.Get("direction")), strings.TrimSpace(q.Get("state")))
	s.serveJSON(w, http.StatusOK, map[string]any{"ok": true, "grants": grants})
}

func (s *Server) handleBridgeGrantAdminListPeer(w http.ResponseWriter, r *http.Request, ident hub.Identity, perms hub.ActionPermissions, admin BridgeAdmin, peerID string) {
	if !bridgeGrantManageAllowed(ident, perms) {
		writeBridgeGrantForbidden(w, "ops, domain_owner or approver role is required")
		return
	}
	if _, found := admin.PeerStatus(peerID); !found {
		writeHubErrorGeneric(w, hub.NewError(hub.CodeNotFound, "bridge peer not found"))
		return
	}
	q := r.URL.Query()
	grants := admin.ListCapabilityGrants(peerID, strings.TrimSpace(q.Get("direction")), strings.TrimSpace(q.Get("state")))
	s.serveJSON(w, http.StatusOK, map[string]any{"ok": true, "peer_id": peerID, "grants": grants})
}

func (s *Server) handleBridgeGrantAdminCreate(w http.ResponseWriter, r *http.Request, ident hub.Identity, perms hub.ActionPermissions, admin BridgeAdmin, peerID string) {
	if !bridgeGrantRequestAllowed(ident, perms) {
		writeBridgeGrantForbidden(w, "ops or domain_owner role is required for capability grant requests")
		return
	}
	var req struct {
		Confirm bool                       `json:"confirm"`
		Items   []hub.CapabilityGrantInput `json:"items"`
	}
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	if !req.Confirm {
		writeBridgeGrantConfirmRequired(w)
		return
	}
	grants, err := admin.CreateCapabilityGrants(ident.Subject, peerID, req.Items)
	if err != nil {
		writeBridgeAdminHubError(w, err)
		return
	}
	s.serveJSON(w, http.StatusCreated, map[string]any{"ok": true, "grants": grants})
}

func (s *Server) handleBridgeGrantAdminUpdate(w http.ResponseWriter, r *http.Request, ident hub.Identity, perms hub.ActionPermissions, admin BridgeAdmin, peerID, grantID string) {
	if !bridgeGrantRequestAllowed(ident, perms) {
		writeBridgeGrantForbidden(w, "ops or domain_owner role is required for capability grant requests")
		return
	}
	var req struct {
		Confirm bool `json:"confirm"`
		hub.CapabilityGrantPatch
	}
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	if !req.Confirm {
		writeBridgeGrantConfirmRequired(w)
		return
	}
	grant, err := admin.UpdateCapabilityGrant(ident.Subject, peerID, grantID, req.CapabilityGrantPatch)
	if err != nil {
		writeBridgeAdminHubError(w, err)
		return
	}
	s.serveJSON(w, http.StatusOK, map[string]any{"ok": true, "grant": grant})
}

func (s *Server) handleBridgeGrantAdminAction(w http.ResponseWriter, r *http.Request, ident hub.Identity, perms hub.ActionPermissions, admin BridgeAdmin, peerID, grantID, action string) {
	switch action {
	case "approve", "reject":
		s.handleBridgeGrantAdminDecision(w, r, ident, perms, admin, peerID, grantID, action)
	case "suspend", "resume", "revoke":
		s.handleBridgeGrantAdminStateAction(w, r, ident, perms, admin, peerID, grantID, action)
	default:
		writeHubErrorGeneric(w, hub.NewError(hub.CodeNotFound, "route not found: "+r.URL.Path))
	}
}

func (s *Server) handleBridgeGrantAdminDecision(w http.ResponseWriter, r *http.Request, ident hub.Identity, perms hub.ActionPermissions, admin BridgeAdmin, peerID, grantID, action string) {
	if !perms.Approver {
		writeBridgeGrantForbidden(w, "approver role is required for capability grant decisions")
		return
	}
	var req struct {
		Confirm bool   `json:"confirm"`
		Comment string `json:"comment"`
		Reason  string `json:"reason"`
	}
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	if !req.Confirm {
		writeBridgeGrantConfirmRequired(w)
		return
	}
	comment := strings.TrimSpace(req.Comment)
	if comment == "" {
		comment = strings.TrimSpace(req.Reason)
	}
	decision := "approved"
	if action == "reject" {
		decision = "rejected"
	}
	grant, err := admin.DecideCapabilityGrant(ident.Subject, peerID, grantID, decision, comment)
	if err != nil {
		writeBridgeAdminHubError(w, err)
		return
	}
	s.serveJSON(w, http.StatusOK, map[string]any{"ok": true, "grant": grant})
}

func (s *Server) handleBridgeGrantAdminStateAction(w http.ResponseWriter, r *http.Request, ident hub.Identity, perms hub.ActionPermissions, admin BridgeAdmin, peerID, grantID, action string) {
	if !bridgeGrantManageAllowed(ident, perms) {
		writeBridgeGrantForbidden(w, "ops, domain_owner or approver role is required")
		return
	}
	var req struct {
		Confirm bool   `json:"confirm"`
		Reason  string `json:"reason"`
	}
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	if !req.Confirm {
		writeBridgeGrantConfirmRequired(w)
		return
	}
	var grant hub.CapabilityGrant
	var err error
	if action == "suspend" {
		grant, err = admin.SuspendCapabilityGrant(ident.Subject, peerID, grantID, strings.TrimSpace(req.Reason))
	} else if action == "resume" {
		grant, err = admin.ResumeCapabilityGrant(ident.Subject, peerID, grantID)
	} else {
		grant, err = admin.RevokeCapabilityGrant(ident.Subject, peerID, grantID, strings.TrimSpace(req.Reason))
	}
	if err != nil {
		writeBridgeAdminHubError(w, err)
		return
	}
	s.serveJSON(w, http.StatusOK, map[string]any{"ok": true, "grant": grant})
}

func (s *Server) handleBridgeGrantAdminImport(w http.ResponseWriter, r *http.Request, ident hub.Identity, perms hub.ActionPermissions, admin BridgeAdmin, peerID string) {
	if !bridgeGrantRequestAllowed(ident, perms) {
		writeBridgeGrantForbidden(w, "ops or domain_owner role is required for capability grant requests")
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
		writeBridgeGrantConfirmRequired(w)
		return
	}
	res, err := admin.ImportCapabilityGrants(ident.Subject, peerID)
	if err != nil {
		writeBridgeAdminHubError(w, err)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleBridgeGrantAdminBatchDecision(w http.ResponseWriter, r *http.Request, ident hub.Identity, perms hub.ActionPermissions, admin BridgeAdmin) {
	if !perms.Approver {
		writeBridgeGrantForbidden(w, "approver role is required for capability grant decisions")
		return
	}
	var req struct {
		Confirm  bool                              `json:"confirm"`
		Decision string                            `json:"decision"`
		Comment  string                            `json:"comment"`
		Reason   string                            `json:"reason"`
		Items    []hub.CapabilityGrantDecisionItem `json:"items"`
	}
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	if !req.Confirm {
		writeBridgeGrantConfirmRequired(w)
		return
	}
	comment := strings.TrimSpace(req.Comment)
	if comment == "" {
		comment = strings.TrimSpace(req.Reason)
	}
	grants, err := admin.BatchDecideCapabilityGrants(ident.Subject, req.Decision, comment, req.Items)
	if err != nil {
		writeBridgeAdminHubError(w, err)
		return
	}
	s.serveJSON(w, http.StatusOK, map[string]any{"ok": true, "grants": grants})
}

func (s *Server) handleBridgeManifestPull(w http.ResponseWriter, r *http.Request, ident hub.Identity, perms hub.ActionPermissions, admin BridgeAdmin, peerID string) {
	if !bridgeGrantManageAllowed(ident, perms) {
		writeBridgeGrantForbidden(w, "ops, domain_owner or approver role is required")
		return
	}
	var req struct {
		SkillID string `json:"skill_id"`
		Version string `json:"version"`
	}
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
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
	view, err := admin.PullCapabilityManifestSummary(ident.Subject, peerID, skillID, version)
	if err != nil {
		writeBridgeAdminHubError(w, err)
		return
	}
	s.serveJSON(w, http.StatusOK, map[string]any{"ok": true, "peer_id": peerID, "summary": view})
}

func (s *Server) handleBridgeCapabilityCardAction(w http.ResponseWriter, r *http.Request, ident hub.Identity, perms hub.ActionPermissions, admin BridgeAdmin, peerID, action string) {
	if !bridgeGrantManageAllowed(ident, perms) {
		writeBridgeGrantForbidden(w, "ops, domain_owner or approver role is required")
		return
	}
	if action == "renew" {
		var req struct {
			Confirm bool `json:"confirm"`
		}
		if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
			s.writeHubError(w, herr)
			return
		}
		if !req.Confirm {
			writeBridgeGrantConfirmRequired(w)
			return
		}
		view, err := admin.RenewCapabilityCard(ident.Subject, peerID)
		if err != nil {
			writeBridgeAdminHubError(w, err)
			return
		}
		s.serveJSON(w, http.StatusOK, map[string]any{"ok": true, "capability_card": view})
		return
	}
	_ = decodeJSONBody(w, r, s.maxMsg, &struct{}{})
	view, err := admin.RefreshPeerCapabilityCard(peerID)
	if err != nil {
		writeBridgeAdminHubError(w, err)
		return
	}
	s.serveJSON(w, http.StatusOK, map[string]any{"ok": true, "capability_card": view})
}

func (s *Server) handleBridgeGrantAdminMode(w http.ResponseWriter, r *http.Request, ident hub.Identity, perms hub.ActionPermissions, admin BridgeAdmin, peerID string) {
	if !bridgeGrantManageAllowed(ident, perms) {
		writeBridgeGrantForbidden(w, "ops, domain_owner or approver role is required")
		return
	}
	var req struct {
		Confirm bool   `json:"confirm"`
		Mode    string `json:"mode"`
		Reason  string `json:"reason"`
	}
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	if !req.Confirm {
		writeBridgeGrantConfirmRequired(w)
		return
	}
	res, err := admin.SetPeerFederationMode(ident.Subject, peerID, req.Mode)
	if err != nil {
		writeBridgeAdminHubError(w, err)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}
