package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"agentos/core/hub"
	"agentos/core/orchestration"
	"agentos/shared/federation"
	"agentos/shared/sign"
)

func writeBridgeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeBridgeError(w http.ResponseWriter, status int, code, message string) {
	writeBridgeJSON(w, status, BridgeError{Code: code, Message: message})
}

func writeBridgeReasonError(w http.ResponseWriter, status int, code, reason, message string) {
	writeBridgeJSON(w, status, BridgeError{Code: code, Reason: reason, Message: message})
}

func bridgeHTTPStatus(code string) int {
	switch code {
	case ErrAuth, ErrPeerUnknown:
		return http.StatusUnauthorized
	case ErrQuarantined, ErrDelegationDenied, ErrCapabilityDenied, ErrCapabilityRequired, ErrHopLimit, ErrEnvelopeSignature, ErrCardInvalid:
		return http.StatusForbidden
	case ErrBadRequest:
		return http.StatusBadRequest
	case ErrConflict, ErrCapabilityMismatch:
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}

func bearerToken(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) < 8 || !strings.EqualFold(auth[:7], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(auth[7:])
}

func (b *Bridge) authenticateInbound(r *http.Request) (*peerRuntime, *TokenClaims, int, string, string) {
	raw := bearerToken(r)
	if raw == "" {
		b.audit("bridge_auth_rejected", "reason=missing_token")
		return nil, nil, http.StatusUnauthorized, ErrAuth, "missing bridge token"
	}
	claims, payloadPart, sig, err := ParseToken(raw)
	if err != nil {
		b.audit("bridge_auth_rejected", "reason=malformed_token")
		return nil, nil, http.StatusUnauthorized, ErrAuth, "invalid bridge token"
	}
	pr := b.findPeerByID(claims.Issuer)
	if pr == nil || !pr.config().IsEnabled() {
		b.audit("bridge_auth_rejected", "reason=unknown_peer")
		return nil, nil, http.StatusUnauthorized, ErrPeerUnknown, "unknown bridge peer"
	}
	if !VerifyTokenSignature(pr.publicKey(), payloadPart, sig) {
		b.auditPeer("bridge_auth_rejected", pr.config().PeerID, "reason=bad_signature")
		return nil, nil, http.StatusUnauthorized, ErrAuth, "bridge token signature invalid"
	}
	if claims.Audience != b.bc.BridgeID {
		b.auditPeer("bridge_auth_rejected", pr.config().PeerID, "reason=audience_mismatch")
		return nil, nil, http.StatusUnauthorized, ErrAuth, "bridge token audience mismatch"
	}
	if claims.Subject == "" || claims.Subject != pr.config().CoreID {
		b.auditPeer("bridge_auth_rejected", pr.config().PeerID, "reason=subject_mismatch")
		return nil, nil, http.StatusUnauthorized, ErrAuth, "bridge token subject mismatch"
	}
	nowMs := b.nowMs()
	if claims.ExpiresAtMs <= nowMs || claims.IssuedAtMs > nowMs+tokenSkewMs {
		b.auditPeer("bridge_auth_rejected", pr.config().PeerID, "reason=time_window")
		return nil, nil, http.StatusUnauthorized, ErrAuth, "bridge token expired or issued in the future"
	}
	pr.mu.Lock()
	if pr.state == PeerStateQuarantined {
		pr.stats.LastRejectedInbound = nowMs
		pr.mu.Unlock()
		b.auditPeer("bridge_rejected_quarantined", pr.config().PeerID, "reason=peer_quarantined")
		return nil, nil, http.StatusForbidden, ErrQuarantined, "bridge peer quarantined"
	}
	pr.mu.Unlock()
	b.mu.Lock()
	for jti, exp := range b.replay {
		if exp <= nowMs {
			delete(b.replay, jti)
		}
	}
	if exp, seen := b.replay[claims.JTI]; seen && exp > nowMs {
		b.mu.Unlock()
		b.auditPeer("bridge_auth_rejected", pr.config().PeerID, "reason=replay")
		return nil, nil, http.StatusUnauthorized, ErrAuth, "bridge token replay"
	}
	b.replay[claims.JTI] = claims.ExpiresAtMs
	b.mu.Unlock()
	return pr, claims, 0, "", ""
}

func (b *Bridge) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if !strings.HasPrefix(path, "/hub/v1/bridge/") {
			writeBridgeError(w, http.StatusNotFound, ErrPeerUnknown, "route not found")
			return
		}
		sub := strings.TrimPrefix(path, "/hub/v1/bridge/")
		if !b.routeBridge(w, r, sub) {
			writeBridgeError(w, http.StatusNotFound, ErrPeerUnknown, "route not found")
		}
	})
}

func (b *Bridge) routeBridge(w http.ResponseWriter, r *http.Request, sub string) bool {
	if r.Method == http.MethodPost {
		return b.routeBridgePost(w, r, sub)
	}
	if r.Method == http.MethodGet {
		return b.routeBridgeGet(w, r, sub)
	}
	return false
}

func (b *Bridge) routeBridgePost(w http.ResponseWriter, r *http.Request, sub string) bool {
	switch sub {
	case "join/request":
		b.handleJoinRequest(w, r)
	case "join/status":
		b.handleJoinStatus(w, r)
	case "hello":
		b.handleHello(w, r)
	case "heartbeat":
		b.handleHeartbeat(w, r)
	case "delegations":
		b.handleDelegationCreate(w, r)
	case "events":
		b.handleEvents(w, r)
	default:
		return false
	}
	return true
}

func (b *Bridge) routeBridgeGet(w http.ResponseWriter, r *http.Request, sub string) bool {
	if strings.HasPrefix(sub, "delegations/") {
		b.handleDelegationStatus(w, r, strings.TrimPrefix(sub, "delegations/"))
		return true
	}
	switch sub {
	case "catalog":
		b.handleCatalog(w, r)
	case "situation/summary":
		b.handleSituationSummary(w, r)
	default:
		return b.routeBridgeCapability(w, r, sub)
	}
	return true
}

func (b *Bridge) routeBridgeCapability(w http.ResponseWriter, r *http.Request, sub string) bool {
	if !b.bc.Federation.Enabled {
		return false
	}
	if strings.HasPrefix(sub, "capabilities/") && strings.HasSuffix(sub, "/manifest") {
		b.handleCapabilityManifest(w, r, sub)
		return true
	}
	if sub == "capability-card" {
		b.handleCapabilityCard(w, r)
		return true
	}
	return false
}

func decodeBridgeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	_ = r.Body.Close()
	if err != nil {
		writeBridgeError(w, http.StatusBadRequest, ErrBadRequest, "read body: "+err.Error())
		return false
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return true
	}
	if err := json.Unmarshal(raw, v); err != nil {
		writeBridgeError(w, http.StatusBadRequest, ErrBadRequest, "invalid json: "+err.Error())
		return false
	}
	return true
}

func (b *Bridge) requirePeer(w http.ResponseWriter, r *http.Request) (*peerRuntime, *TokenClaims, bool) {
	pr, claims, status, code, msg := b.authenticateInbound(r)
	if code != "" {
		writeBridgeError(w, status, code, msg)
		return nil, nil, false
	}
	return pr, claims, true
}

func (b *Bridge) handleHello(w http.ResponseWriter, r *http.Request) {
	pr, claims, ok := b.requirePeer(w, r)
	if !ok {
		return
	}
	var req HelloRequest
	if !decodeBridgeBody(w, r, &req) {
		return
	}
	if req.ProtocolVersion != ProtocolVersion {
		writeBridgeError(w, http.StatusBadRequest, ErrBadRequest, "protocol_version must be "+ProtocolVersion)
		return
	}
	if strings.TrimSpace(req.BridgeID) != "" && req.BridgeID != claims.Issuer {
		writeBridgeError(w, http.StatusBadRequest, ErrBadRequest, "bridge_id mismatch")
		return
	}
	if strings.TrimSpace(req.CoreID) != "" && req.CoreID != claims.Subject {
		writeBridgeError(w, http.StatusBadRequest, ErrBadRequest, "core_id mismatch")
		return
	}
	cp := req.Catalog
	pr.mu.Lock()
	pr.catalog = &cp
	pr.catalogVersion = cp.CatalogVersion
	pr.lastHeartbeatMs = b.nowMs()
	pr.peerCapabilities = append([]string(nil), req.Capabilities...)
	pr.peerCardVersion = req.CardVersion
	pr.peerCardDigest = req.CardDigest
	pr.mu.Unlock()
	b.persistCatalog(pr.config().PeerID, &cp)
	b.setPeerState(pr, PeerStateConnected, "")
	cardVer, cardDig := b.cardRefForPeer(pr.config().PeerID)
	writeBridgeJSON(w, http.StatusOK, HelloResponse{
		Accepted: true, ProtocolVersion: ProtocolVersion, BridgeID: b.bc.BridgeID, CoreID: b.cfg.CoreID,
		ServerTimeMs: b.nowMs(), Catalog: b.Catalog(),
		Capabilities: b.bridgeCapabilities(), CardVersion: cardVer, CardDigest: cardDig,
	})
}

func (b *Bridge) handleHeartbeat(w http.ResponseWriter, r *http.Request) {
	pr, _, ok := b.requirePeer(w, r)
	if !ok {
		return
	}
	var body map[string]any
	if !decodeBridgeBody(w, r, &body) {
		return
	}
	pr.mu.Lock()
	pr.lastHeartbeatMs = b.nowMs()
	pr.mu.Unlock()
	b.setPeerState(pr, PeerStateConnected, "")
	resp := HeartbeatResponse{
		OK: true, ServerTimeMs: b.nowMs(), CatalogVersion: b.Catalog().CatalogVersion, Quarantined: false,
	}
	resp.CardVersion, resp.CardDigest = b.cardRefForPeer(pr.config().PeerID)
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *Bridge) handleCatalog(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := b.requirePeer(w, r); !ok {
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{"catalog": b.Catalog()})
}

func validBridgeID(v string) bool {
	if v == "" || len(v) > 128 {
		return false
	}
	for _, r := range v {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' || r == ':' {
			continue
		}
		return false
	}
	return true
}

func sensitivityRank(v string) int {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "S0":
		return 0
	case "S1":
		return 1
	case "S2":
		return 2
	case "S3":
		return 3
	default:
		return 3
	}
}

func normalizeSensitivity(v string) string {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "S0":
		return "S0"
	case "S1":
		return "S1"
	case "S2":
		return "S2"
	case "S3":
		return "S3"
	default:
		return "S3"
	}
}

func (b *Bridge) delegateSkillAllowed(skill string) bool {
	skill = strings.TrimSpace(skill)
	for _, s := range b.bc.DelegateAllowedSkills {
		if strings.TrimSpace(s) == skill {
			return true
		}
	}
	return false
}

func (b *Bridge) handleDelegationCreate(w http.ResponseWriter, r *http.Request) {
	pr, claims, ok := b.requirePeer(w, r)
	if !ok {
		return
	}
	var req DelegationRequest
	if !decodeBridgeBody(w, r, &req) {
		return
	}
	req.DelegationID = strings.TrimSpace(req.DelegationID)
	req.TargetSkill = strings.TrimSpace(req.TargetSkill)
	req.Intent = strings.TrimSpace(req.Intent)
	if !validBridgeID(req.DelegationID) || req.TargetSkill == "" || req.Intent == "" ||
		strings.TrimSpace(req.RequesterSubject) == "" || strings.TrimSpace(req.RequesterDept) == "" {
		writeBridgeError(w, http.StatusBadRequest, ErrBadRequest, "delegation_id, target_skill, intent, requester_subject and requester_dept are required")
		return
	}
	if len(req.Intent) > 16384 {
		writeBridgeError(w, http.StatusBadRequest, ErrBadRequest, "intent too large")
		return
	}
	if strings.TrimSpace(req.OriginBridgeID) != "" && req.OriginBridgeID != claims.Issuer {
		writeBridgeError(w, http.StatusBadRequest, ErrBadRequest, "origin_bridge_id mismatch")
		return
	}
	if strings.TrimSpace(req.OriginCoreID) != "" && req.OriginCoreID != claims.Subject {
		writeBridgeError(w, http.StatusBadRequest, ErrBadRequest, "origin_core_id mismatch")
		return
	}
	req.MaxSensitivity = normalizeSensitivity(req.MaxSensitivity)
	schema := strings.TrimSpace(req.Schema)
	if schema == federation.SchemaDelegationV2 {
		b.handleDelegationCreateV2(w, r, pr, claims, &req)
		return
	}
	if schema != "" {
		writeBridgeError(w, http.StatusBadRequest, ErrBadRequest, "unsupported delegation schema")
		return
	}
	b.handleDelegationCreateV1(w, r, pr, claims, req)
}

func (b *Bridge) handleDelegationCreateV1(w http.ResponseWriter, r *http.Request, pr *peerRuntime, claims *TokenClaims, req DelegationRequest) {
	rawReq, _ := json.Marshal(req)
	digest, _ := sign.DigestJSON(rawReq)
	if b.delegationInReplay(w, pr.config().PeerID, &req, digest) {
		return
	}
	if status, code, reason, ok := b.admitDelegationV1(pr.config().PeerID, &req); !ok {
		b.rejectDelegationV1(w, pr, &req, status, code, reason)
		return
	}
	ctxMap := req.Context
	if ctxMap == nil {
		ctxMap = map[string]any{}
	}
	maxSens := req.MaxSensitivity
	if sensitivityRank(b.bc.DelegateMaxSensitivity) < sensitivityRank(maxSens) {
		maxSens = b.bc.DelegateMaxSensitivity
	}
	ident := hub.Identity{
		Subject: "bridge:" + pr.config().PeerID, DeptID: b.bc.DelegateDept, Roles: []string{"requester"},
		Scope: append([]string(nil), b.bc.DelegateScope...), MaxSensitivity: maxSens,
		ActChain: []string{req.RequesterSubject, "bridge:" + pr.config().PeerID, "agentos-core"},
	}
	b.mu.Lock()
	submit := b.submitIntent
	b.mu.Unlock()
	if submit == nil {
		writeBridgeError(w, http.StatusInternalServerError, ErrInternal, "delegation intake unavailable")
		return
	}
	hint := &hub.TaskHint{SkillID: req.TargetSkill, SkillVersion: req.TargetVersion, Context: ctxMap}
	if strings.TrimSpace(b.bc.DelegateModelTier) != "" {
		hint.ModelTier = b.bc.DelegateModelTier
	}
	res, herr := submit(context.Background(), ident, hub.IntentRequest{
		Text: req.Intent, IdempotencyKey: "bridge:" + pr.config().PeerID + ":" + req.DelegationID, TaskHint: hint, TraceID: req.TraceID,
	})
	if herr != nil {
		status, code := delegationV1SubmitFailure(herr)
		b.rejectDelegationV1(w, pr, &req, status, code, "intake failed: "+herr.Message)
		return
	}
	key := "bridge:deleg_in:" + pr.config().PeerID + ":" + req.DelegationID
	rec := delegInRecord{
		DelegationID: req.DelegationID, PeerID: pr.config().PeerID, TaskID: res.TaskID, Digest: digest,
		Skill: req.TargetSkill, Intent: truncate(req.Intent, 256), Requester: req.RequesterSubject, CreatedAtMs: b.nowMs(),
	}
	if err := b.kvPutJSON(key, rec); err != nil {
		writeBridgeError(w, http.StatusInternalServerError, ErrInternal, "persist delegation failed")
		return
	}
	pr.mu.Lock()
	pr.stats.DelegationsIn++
	pr.mu.Unlock()
	b.auditPeer("bridge_delegation_accepted", pr.config().PeerID, "delegation_id="+req.DelegationID+" task_id="+res.TaskID+" skill="+req.TargetSkill+" trace_id="+truncate(req.TraceID, 64))
	status := res.Status
	if status == "" {
		status = b.taskStatusString(res.TaskID)
	}
	writeBridgeJSON(w, http.StatusOK, DelegationResponse{
		Accepted: true, DelegationID: req.DelegationID, TaskID: res.TaskID, Status: status, AcceptedAtMs: rec.CreatedAtMs,
	})
}

func (b *Bridge) admitDelegationV1(peerID string, req *DelegationRequest) (int, string, string, bool) {
	if allowed, code, reason := b.delegateSkillAllowedForPeer(peerID, req.TargetSkill, req.TargetVersion, req.RequesterDept, req.MaxSensitivity); !allowed {
		return http.StatusForbidden, code, reason, false
	}
	if sensitivityRank(req.MaxSensitivity) > sensitivityRank(b.bc.DelegateMaxSensitivity) {
		return http.StatusForbidden, ErrDelegationDenied, "delegation sensitivity exceeds delegate_max_sensitivity", false
	}
	if strings.TrimSpace(b.bc.DelegateDept) == "" || len(b.bc.DelegateScope) == 0 {
		return http.StatusForbidden, ErrDelegationDenied, "delegation receiver not configured", false
	}
	return 0, "", "", true
}

func (b *Bridge) rejectDelegationV1(w http.ResponseWriter, pr *peerRuntime, req *DelegationRequest, status int, code, reason string) {
	pr.mu.Lock()
	pr.stats.DelegationsRejected++
	pr.mu.Unlock()
	b.auditPeer("bridge_delegation_rejected", pr.config().PeerID, "delegation_id="+req.DelegationID+" skill="+req.TargetSkill+" reason="+reason)
	writeBridgeError(w, status, code, reason)
}

func delegationV1SubmitFailure(herr *hub.HubError) (int, string) {
	switch herr.Code {
	case hub.CodeForbidden:
		return http.StatusForbidden, ErrDelegationDenied
	case hub.CodeUnsupportedType:
		return http.StatusBadRequest, ErrBadRequest
	case hub.CodeRateLimited:
		return http.StatusTooManyRequests, ErrInternal
	}
	return http.StatusInternalServerError, ErrInternal
}

func (b *Bridge) taskStatusString(taskID string) string {
	if b.state == nil {
		return ""
	}
	if t, ok, err := b.state.GetTask(taskID); err == nil && ok && t != nil {
		return t.Status
	}
	return ""
}

func (b *Bridge) buildDelegationStatus(rec delegInRecord) DelegationStatus {
	out := DelegationStatus{
		DelegationID: rec.DelegationID, TaskID: rec.TaskID, Status: "unknown", Outcome: "pending",
		Approvals: []DelegationApproval{}, Receipts: []DelegationReceipt{},
		CorrelationID: rec.CorrelationID, HopIndex: rec.HopIndex, RootCoreID: rec.RootCoreID, CapabilityRef: rec.CapabilityRef,
	}
	t, ok, err := b.state.GetTask(rec.TaskID)
	if err != nil || !ok || t == nil {
		out.Reason = "task_not_found"
		out.Outcome = "unknown"
		return out
	}
	out.Status = t.Status
	out.Summary = truncate(t.ModelSummary, 512)
	out.Terminal = t.IsTerminal()
	switch t.Status {
	case orchestration.TaskSucceeded:
		out.Outcome = "succeeded"
	case orchestration.TaskFailed, orchestration.TaskRejected, orchestration.TaskCanceled:
		out.Outcome = "failed"
	default:
		out.Outcome = "pending"
	}
	out.Reason = delegationStatusReason(rec, out.Status, out.Terminal, out.Outcome, t.Reason)
	for _, st := range t.Steps {
		if st == nil || st.ReceiptID == "" {
			continue
		}
		rc := DelegationReceipt{ReceiptID: st.ReceiptID, ToolName: st.ToolName, Decision: st.Decision, Outcome: st.Outcome}
		if b.gw != nil && st.IdempotencyKey != "" {
			if stored, found := b.gw.LookupStoredReceipt(st.IdempotencyKey); found && stored != nil {
				rc.ResultDigest = stored.ResultDigest
			}
		}
		out.Receipts = append(out.Receipts, rc)
	}
	if approvals, aerr := b.gov.ListApprovals(""); aerr == nil {
		for _, a := range approvals {
			if a == nil || a.TaskID != rec.TaskID {
				continue
			}
			out.Approvals = append(out.Approvals, DelegationApproval{
				ApprovalID: a.ApprovalID, Status: a.Status, ToolName: a.ToolName, DecidedAtMs: a.DecidedAtMs,
			})
		}
	}
	return out
}

func (b *Bridge) handleDelegationStatus(w http.ResponseWriter, r *http.Request, delegationID string) {
	pr, _, ok := b.requirePeer(w, r)
	if !ok {
		return
	}
	delegationID = strings.TrimSpace(delegationID)
	if !validBridgeID(delegationID) {
		writeBridgeError(w, http.StatusBadRequest, ErrBadRequest, "invalid delegation_id")
		return
	}
	key := "bridge:deleg_in:" + pr.config().PeerID + ":" + delegationID
	raw, found := b.kvGet(key)
	if !found {
		writeBridgeError(w, http.StatusNotFound, ErrPeerUnknown, "delegation not found")
		return
	}
	var rec delegInRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		writeBridgeError(w, http.StatusInternalServerError, ErrInternal, "delegation record unreadable")
		return
	}
	writeBridgeJSON(w, http.StatusOK, b.buildDelegationStatus(rec))
}

func (b *Bridge) handleEvents(w http.ResponseWriter, r *http.Request) {
	pr, _, ok := b.requirePeer(w, r)
	if !ok {
		return
	}
	var req CrossBatchRequest
	if !decodeBridgeBody(w, r, &req) {
		return
	}
	if req.ToSeq < req.FromSeq || req.ToSeq-req.FromSeq > 1000 {
		writeBridgeError(w, http.StatusBadRequest, ErrBadRequest, "invalid batch cursor range")
		return
	}
	if len(req.Events) > 200 {
		writeBridgeError(w, http.StatusBadRequest, ErrBadRequest, "batch too large")
		return
	}
	maxRank := sensitivityRank(pr.config().MaxSensitivity)
	allowedDepts := map[string]bool{}
	for _, d := range pr.config().AllowedDepts {
		allowedDepts[strings.TrimSpace(d)] = true
	}
	resp := CrossBatchResponse{AckSeq: req.ToSeq}
	var accepted, duplicates, blockedSens, blockedDept int
	nowMs := b.nowMs()
	for _, ev := range req.Events {
		if ev.Seq == 0 || ev.Seq > req.ToSeq {
			writeBridgeError(w, http.StatusBadRequest, ErrBadRequest, "event seq out of batch range")
			return
		}
		sens := normalizeSensitivity(ev.Sensitivity)
		if sensitivityRank(sens) > maxRank {
			blockedSens++
			continue
		}
		dept := strings.TrimSpace(ev.DeptID)
		if dept == "" || !allowedDepts[dept] {
			blockedDept++
			continue
		}
		key := fmt.Sprintf("bridge:inbox:%s:%020d", pr.config().PeerID, ev.Seq)
		if _, exists := b.kvGet(key); exists {
			duplicates++
			continue
		}
		rec := map[string]any{
			"peer_id": pr.config().PeerID, "origin_core_id": req.OriginCoreID, "seq": ev.Seq,
			"received_at_ms": nowMs, "event": ev,
		}
		if err := b.kvPutJSON(key, rec); err != nil {
			writeBridgeError(w, http.StatusInternalServerError, ErrInternal, "persist inbox event failed")
			return
		}
		pr.mu.Lock()
		pr.inboxCount++
		pr.mu.Unlock()
		accepted++
	}
	resp.Accepted, resp.Duplicates, resp.BlockedSensitivity, resp.BlockedDept = accepted, duplicates, blockedSens, blockedDept
	pr.mu.Lock()
	pr.stats.InboxAccepted += int64(accepted)
	pr.stats.InboxDuplicates += int64(duplicates)
	pr.stats.InboxBlockedSens += int64(blockedSens)
	pr.stats.InboxBlockedDept += int64(blockedDept)
	pr.mu.Unlock()
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *Bridge) handleSituationSummary(w http.ResponseWriter, r *http.Request) {
	pr, _, ok := b.requirePeer(w, r)
	if !ok {
		return
	}
	writeBridgeJSON(w, http.StatusOK, b.buildSituationSummary(pr))
}
