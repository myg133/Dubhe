package bridge

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"agentos/core/hub"
	"agentos/shared/federation"
	"agentos/shared/sign"
)

type v2Reject struct {
	Status int
	Code   string
	Reason string
}

func envelopeDigest(req *DelegationRequest) (string, error) {
	cp := *req
	cp.OriginSignature = nil
	raw, err := json.Marshal(cp)
	if err != nil {
		return "", err
	}
	return sign.DigestJSON(raw)
}

func signDelegationEnvelope(kp *sign.KeyPair, bridgeID string, req *DelegationRequest) error {
	digest, err := envelopeDigest(req)
	if err != nil {
		return err
	}
	sig := kp.Sign([]byte(digest))
	req.OriginSignature = &federation.EnvelopeSignature{Alg: "ed25519", KeyID: bridgeID, Value: base64.StdEncoding.EncodeToString(sig)}
	return nil
}

func verifyDelegationEnvelope(pr *peerRuntime, claims *TokenClaims, req *DelegationRequest) (bool, string) {
	sig := req.OriginSignature
	if sig == nil {
		return false, "signature_missing"
	}
	if strings.ToLower(strings.TrimSpace(sig.Alg)) != "ed25519" {
		return false, "signature_alg_invalid"
	}
	keyID := strings.TrimSpace(sig.KeyID)
	if keyID == "" {
		return false, "signature_key_missing"
	}
	if claims != nil && strings.TrimSpace(claims.Issuer) != "" && keyID != claims.Issuer {
		return false, "signature_key_mismatch"
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sig.Value))
	if err != nil || len(raw) != ed25519.SignatureSize {
		return false, "signature_malformed"
	}
	digest, err := envelopeDigest(req)
	if err != nil {
		return false, "signature_digest_failed"
	}
	if pr == nil || !sign.Verify(pr.publicKey(), []byte(digest), raw) {
		return false, "signature_invalid"
	}
	return true, ""
}

func validFederationRefField(v string) bool {
	v = strings.TrimSpace(v)
	if v == "" || len(v) > 256 {
		return false
	}
	for _, r := range v {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func validateV2Identity(claims *TokenClaims, req *DelegationRequest) *v2Reject {
	if strings.TrimSpace(req.OriginCoreID) != claims.Subject || strings.TrimSpace(req.OriginBridgeID) != claims.Issuer {
		return &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: "origin_identity_mismatch"}
	}
	if !federation.ValidCorrelationID(req.CorrelationID) {
		return &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: "invalid_correlation_id"}
	}
	if strings.TrimSpace(req.FederatedSubject) != "bridge-peer/"+claims.Subject {
		return &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: "invalid_federated_subject"}
	}
	ref := req.OriginTaskRef
	if ref == nil || strings.TrimSpace(ref.CoreID) != claims.Subject ||
		!validFederationRefField(ref.TaskID) || !validFederationRefField(ref.RunID) ||
		!validFederationRefField(ref.StepID) || !validFederationRefField(ref.IdempotencyKey) {
		return &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: "invalid_origin_task_ref"}
	}
	return nil
}

func validateV2CapabilityRef(req *DelegationRequest) *v2Reject {
	capRef := req.CapabilityRef
	if capRef == nil {
		return &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: "capability_ref_missing"}
	}
	domain := strings.TrimSpace(capRef.Domain)
	skill := strings.TrimSpace(capRef.SkillID)
	version := strings.TrimSpace(capRef.Version)
	if !validGrantToken(domain) || strings.ContainsAny(domain, "*?") {
		return &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: "invalid_capability_ref"}
	}
	if skill != req.TargetSkill || version == "" || version != strings.TrimSpace(req.TargetVersion) {
		return &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: "invalid_capability_ref"}
	}
	if _, ok := parseSemVersion(version); !ok {
		return &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: "invalid_capability_ref"}
	}
	if capRef.ManifestDigest != "" && !validGrantDigest(capRef.ManifestDigest) {
		return &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: "invalid_capability_ref"}
	}
	if capRef.CardDigest != "" && !validGrantDigest(capRef.CardDigest) {
		return &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: "invalid_capability_ref"}
	}
	return nil
}

func validateV2Budget(req *DelegationRequest) *v2Reject {
	if req.Budget == nil {
		return nil
	}
	owner := strings.ToLower(strings.TrimSpace(req.Budget.Owner))
	if owner != "" && owner != "target_core" && owner != "origin_core" {
		return &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: "invalid_budget"}
	}
	if req.Budget.MaxSteps < 0 || req.Budget.MaxSteps > 100 {
		return &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: "invalid_budget"}
	}
	return nil
}

func validateV2Hop(req *DelegationRequest, hardMaxHops int, allowSubConfig bool, originCoreID string) (string, *v2Reject) {
	hop := req.Hop
	if hop == nil {
		return "", &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: "invalid_hop"}
	}
	hopIndex, maxHops := hop.HopIndex, hop.MaxHops
	if hopIndex == 0 {
		hopIndex = 1
	}
	if maxHops == 0 {
		maxHops = 1
	}
	if hopIndex < 1 || maxHops < 1 || maxHops > hardMaxHops || hopIndex > maxHops {
		return "", &v2Reject{Status: http.StatusForbidden, Code: ErrHopLimit, Reason: "hop_limit_exceeded"}
	}
	if bad := validateV2HopPath(hop, hopIndex, originCoreID); bad != "" {
		return "", &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: bad}
	}
	if hop.AllowSubdelegation && (!allowSubConfig || hopIndex >= maxHops) {
		return "", &v2Reject{Status: http.StatusForbidden, Code: ErrHopLimit, Reason: "subdelegation_not_allowed"}
	}
	return strings.TrimSpace(hop.Path[0].CoreID), nil
}

func validateV2HopPath(hop *federation.HopChain, hopIndex int, originCoreID string) string {
	if len(hop.Path) == 0 || len(hop.Path) != hopIndex {
		return "path_invalid"
	}
	seen := map[string]bool{}
	for _, e := range hop.Path {
		core := strings.TrimSpace(e.CoreID)
		if core == "" || !validBridgeID(core) || seen[core] {
			return "path_invalid"
		}
		seen[core] = true
	}
	if strings.TrimSpace(hop.Path[len(hop.Path)-1].CoreID) != originCoreID {
		return "path_invalid"
	}
	return ""
}

func validateInboundDeclaration(decl []hub.CapabilityGrant) ([]hub.CapabilityGrant, *v2Reject) {
	if len(decl) > 100 {
		return nil, &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: "invalid_inbound_declaration"}
	}
	out := make([]hub.CapabilityGrant, 0, len(decl))
	for _, g := range decl {
		if normalizeGrantDirection(g.Direction) != GrantDirectionInbound {
			return nil, &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: "invalid_inbound_declaration"}
		}
		if !validGrantToken(strings.TrimSpace(g.Domain)) || !validGrantToken(strings.TrimSpace(g.SkillID)) {
			return nil, &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: "invalid_inbound_declaration"}
		}
		if _, err := parseVersionConstraint(strings.TrimSpace(g.VersionConstraint)); err != nil {
			return nil, &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: "invalid_inbound_declaration"}
		}
		st := strings.ToLower(strings.TrimSpace(g.State))
		if st != GrantStateActive && st != GrantStateSuspended {
			return nil, &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: "invalid_inbound_declaration"}
		}
		if !validSensitivityValue(strings.ToUpper(strings.TrimSpace(g.MaxSensitivity))) {
			return nil, &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: "invalid_inbound_declaration"}
		}
		g.Direction = GrantDirectionInbound
		g.State = st
		g.Domain = strings.TrimSpace(g.Domain)
		g.SkillID = strings.TrimSpace(g.SkillID)
		g.VersionConstraint = strings.TrimSpace(g.VersionConstraint)
		g.MaxSensitivity = strings.ToUpper(strings.TrimSpace(g.MaxSensitivity))
		out = append(out, g)
	}
	return out, nil
}

func (b *Bridge) delegationInReplay(w http.ResponseWriter, peerID string, req *DelegationRequest, digest string) bool {
	key := "bridge:deleg_in:" + peerID + ":" + req.DelegationID
	raw, found := b.kvGet(key)
	if !found {
		return false
	}
	var existing delegInRecord
	if json.Unmarshal([]byte(raw), &existing) != nil {
		return false
	}
	if existing.Digest != digest {
		writeBridgeError(w, http.StatusConflict, ErrConflict, "delegation_id reused with different payload")
		return true
	}
	resp := DelegationResponse{
		Accepted: true, DelegationID: existing.DelegationID, TaskID: existing.TaskID,
		Status: b.taskStatusString(existing.TaskID), AcceptedAtMs: existing.CreatedAtMs,
		CorrelationID: existing.CorrelationID, CapabilityRef: existing.CapabilityRef,
	}
	writeBridgeJSON(w, http.StatusOK, resp)
	return true
}

func (b *Bridge) rejectDelegationV2(w http.ResponseWriter, pr *peerRuntime, req *DelegationRequest, rej *v2Reject) {
	pr.mu.Lock()
	pr.stats.DelegationsRejected++
	pr.mu.Unlock()
	detail := "delegation_id=" + req.DelegationID + " skill=" + req.TargetSkill + " reason=" + rej.Reason
	if req.CorrelationID != "" {
		detail += " correlation_id=" + req.CorrelationID
	}
	b.auditPeerCorrelation("bridge_delegation_rejected", pr.config().PeerID, req.CorrelationID, detail)
	writeBridgeReasonError(w, rej.Status, rej.Code, rej.Reason, rej.Reason)
}

func (b *Bridge) resolveConnectedGrantDecision(peerID, direction, domain, skillID, version, requesterDept, maxSensitivity string) (GrantDecision, *hub.CapabilityGrant, *hub.CapabilityGrant) {
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	if !b.bc.Federation.Enabled {
		return GrantDecision{Allowed: true, Mode: FederationModeLegacy, Reason: "federation_disabled"}, nil, nil
	}
	if b.peerByID(peerID) == nil {
		return GrantDecision{Allowed: false, Mode: FederationModeGrants, Reason: "peer_unknown"}, nil, nil
	}
	if !b.peerGrantsMode(peerID) {
		return GrantDecision{Allowed: true, Mode: FederationModeLegacy, Reason: "peer_legacy"}, nil, nil
	}
	b.ensureGrantsLoadedLocked()
	now := b.nowMs()
	local := b.filterGrantsLocked(peerID, direction)
	peerDecl := append([]hub.CapabilityGrant(nil), b.peerDeclared[peerID]...)
	decision := evaluateGrantsAND(local, peerDecl, direction, domain, skillID, version, requesterDept, maxSensitivity, now)
	localGrant := findGrantByID(local, decision.LocalGrantID)
	peerGrant := findGrantByID(peerDecl, decision.PeerGrantID)
	return decision, localGrant, peerGrant
}

func findGrantByID(grants []hub.CapabilityGrant, id string) *hub.CapabilityGrant {
	if id == "" {
		return nil
	}
	for i := range grants {
		if grants[i].GrantID == id {
			cp := grants[i]
			return &cp
		}
	}
	return nil
}

func effectiveDelegationSensitivity(reqMax string, localGrant, peerGrant *hub.CapabilityGrant, delegateMax, peerMax string) string {
	best := strings.ToUpper(strings.TrimSpace(reqMax))
	if !validSensitivityValue(best) {
		best = "S3"
	}
	candidates := []string{delegateMax, peerMax}
	if localGrant != nil {
		candidates = append(candidates, localGrant.MaxSensitivity)
	}
	if peerGrant != nil {
		candidates = append(candidates, peerGrant.MaxSensitivity)
	}
	for _, v := range candidates {
		v = strings.ToUpper(strings.TrimSpace(v))
		if validSensitivityValue(v) && sensitivityRank(v) < sensitivityRank(best) {
			best = v
		}
	}
	return best
}

func buildFederationActChain(requester string, hop *federation.HopChain, directPeerID string) []string {
	chain := []string{strings.TrimSpace(requester)}
	if hop != nil {
		for _, e := range hop.Path {
			chain = append(chain, "bridge-peer/"+strings.TrimSpace(e.CoreID))
		}
	}
	chain = append(chain, "bridge:"+directPeerID, "agentos-core")
	return chain
}

func (b *Bridge) manifestRefMismatch(capRef *federation.CapabilityRef, localGrant *hub.CapabilityGrant) bool {
	if localGrant != nil && localGrant.ManifestDigest != "" && capRef.ManifestDigest != localGrant.ManifestDigest {
		return true
	}
	if capRef.ManifestDigest == "" {
		return false
	}
	live, ok := b.liveManifestDigest(capRef.SkillID, capRef.Version)
	return !ok || live != capRef.ManifestDigest
}

func mapV2DecisionReason(reason string) string {
	r := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(reason), "local_"), "peer_")
	if r == "" {
		return "capability_denied"
	}
	return r
}

func (b *Bridge) handleDelegationCreateV2(w http.ResponseWriter, r *http.Request, pr *peerRuntime, claims *TokenClaims, req *DelegationRequest) {
	peerID := pr.config().PeerID
	if !b.bc.Federation.Enabled || !b.peerGrantsMode(peerID) {
		b.rejectDelegationV2(w, pr, req, &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: "schema_not_supported"})
		return
	}
	if ok, why := verifyDelegationEnvelope(pr, claims, req); !ok {
		b.rejectDelegationV2(w, pr, req, &v2Reject{Status: http.StatusForbidden, Code: ErrEnvelopeSignature, Reason: why})
		return
	}
	rawReq, _ := json.Marshal(req)
	digest, _ := sign.DigestJSON(rawReq)
	if b.delegationInReplay(w, peerID, req, digest) {
		return
	}
	if rej := validateV2Identity(claims, req); rej != nil {
		b.rejectDelegationV2(w, pr, req, rej)
		return
	}
	if rej := validateV2CapabilityRef(req); rej != nil {
		b.rejectDelegationV2(w, pr, req, rej)
		return
	}
	if rej := validateV2Budget(req); rej != nil {
		b.rejectDelegationV2(w, pr, req, rej)
		return
	}
	rootCore, rej := validateV2Hop(req, b.bc.Federation.DefaultMaxHops, b.bc.Federation.AllowSubdelegation, claims.Subject)
	if rej != nil {
		b.rejectDelegationV2(w, pr, req, rej)
		return
	}
	decl, rej := validateInboundDeclaration(req.InboundDeclaration)
	if rej != nil {
		b.rejectDelegationV2(w, pr, req, rej)
		return
	}
	b.SetPeerDeclaredGrants(peerID, decl)
	capRef := req.CapabilityRef
	decision, localGrant, peerGrant := b.resolveConnectedGrantDecision(peerID, GrantDirectionOutbound, capRef.Domain, capRef.SkillID, capRef.Version, req.RequesterDept, req.MaxSensitivity)
	if !decision.Allowed {
		b.rejectDelegationV2(w, pr, req, &v2Reject{Status: http.StatusForbidden, Code: ErrCapabilityDenied, Reason: mapV2DecisionReason(decision.Reason)})
		return
	}
	if localGrant == nil {
		b.rejectDelegationV2(w, pr, req, &v2Reject{Status: http.StatusForbidden, Code: ErrCapabilityDenied, Reason: "capability_not_exposed"})
		return
	}
	if b.manifestRefMismatch(capRef, localGrant) {
		b.rejectDelegationV2(w, pr, req, &v2Reject{Status: http.StatusConflict, Code: ErrCapabilityMismatch, Reason: "manifest_mismatch"})
		return
	}
	b.delegationV2Submit(w, pr, req, localGrant, peerGrant, rootCore, digest)
}

func (b *Bridge) delegationV2Submit(w http.ResponseWriter, pr *peerRuntime, req *DelegationRequest, localGrant, peerGrant *hub.CapabilityGrant, rootCore, digest string) {
	peerID := pr.config().PeerID
	effSens := effectiveDelegationSensitivity(req.MaxSensitivity, localGrant, peerGrant, b.bc.DelegateMaxSensitivity, pr.config().MaxSensitivity)
	localDept := strings.TrimSpace(localGrant.LocalDept)
	if localDept == "" {
		localDept = strings.TrimSpace(b.bc.DelegateDept)
	}
	ident := hub.Identity{
		Subject: "bridge:" + peerID, DeptID: localDept, Roles: []string{"guest-requester"},
		Scope: append([]string(nil), b.bc.DelegateScope...), MaxSensitivity: effSens,
		ActChain:      buildFederationActChain(req.RequesterSubject, req.Hop, peerID),
		CorrelationID: req.CorrelationID, OriginTaskRef: req.OriginTaskRef,
	}
	b.mu.Lock()
	submit := b.submitIntent
	b.mu.Unlock()
	if submit == nil {
		writeBridgeReasonError(w, http.StatusInternalServerError, ErrInternal, "intake_unavailable", "intake_unavailable")
		return
	}
	ctxMap := req.Context
	if ctxMap == nil {
		ctxMap = map[string]any{}
	}
	hint := &hub.TaskHint{SkillID: req.TargetSkill, SkillVersion: req.TargetVersion, Context: ctxMap}
	if strings.TrimSpace(b.bc.DelegateModelTier) != "" {
		hint.ModelTier = b.bc.DelegateModelTier
	}
	fedCtx := &federation.TaskContext{
		CorrelationID: req.CorrelationID, RootCoreID: rootCore, OriginTaskRef: req.OriginTaskRef,
		FederatedSubject: req.FederatedSubject, HopIndex: req.Hop.HopIndex, MaxHops: req.Hop.MaxHops,
		AllowSubdelegation: req.Hop.AllowSubdelegation && b.bc.Federation.AllowSubdelegation,
		Path:               append([]federation.HopEntry(nil), req.Hop.Path...),
		Inbound:            true,
	}
	res, herr := submit(context.Background(), ident, hub.IntentRequest{
		Text: req.Intent, IdempotencyKey: "bridge:" + peerID + ":" + req.DelegationID,
		TaskHint: hint, TraceID: req.TraceID, Federation: fedCtx,
	})
	if herr != nil {
		rej := &v2Reject{Status: http.StatusInternalServerError, Code: ErrInternal, Reason: "intake_failed"}
		if herr.Code == hub.CodeForbidden {
			rej = &v2Reject{Status: http.StatusForbidden, Code: ErrCapabilityDenied, Reason: "intake_denied"}
		} else if herr.Code == hub.CodeUnsupportedType || herr.Code == hub.CodeRateLimited {
			rej = &v2Reject{Status: http.StatusBadRequest, Code: ErrBadRequest, Reason: "intake_rejected"}
		}
		b.rejectDelegationV2(w, pr, req, rej)
		return
	}
	key := "bridge:deleg_in:" + peerID + ":" + req.DelegationID
	rec := delegInRecord{
		DelegationID: req.DelegationID, PeerID: peerID, TaskID: res.TaskID, Digest: digest,
		Skill: req.TargetSkill, Intent: truncate(req.Intent, 256), Requester: req.RequesterSubject, CreatedAtMs: b.nowMs(),
		Schema: federation.SchemaDelegationV2, CorrelationID: req.CorrelationID, RootCoreID: rootCore,
		HopIndex: req.Hop.HopIndex, CapabilityRef: req.CapabilityRef,
	}
	if err := b.kvPutJSON(key, rec); err != nil {
		writeBridgeReasonError(w, http.StatusInternalServerError, ErrInternal, "persist_failed", "persist_failed")
		return
	}
	pr.mu.Lock()
	pr.stats.DelegationsIn++
	pr.mu.Unlock()
	b.auditPeerCorrelation("bridge_delegation_accepted", peerID, req.CorrelationID,
		"delegation_id="+req.DelegationID+" task_id="+res.TaskID+" skill="+req.TargetSkill+" correlation_id="+req.CorrelationID+" hop_index="+strconv.Itoa(req.Hop.HopIndex)+" trace_id="+truncate(req.TraceID, 64))
	status := res.Status
	if status == "" {
		status = b.taskStatusString(res.TaskID)
	}
	writeBridgeJSON(w, http.StatusOK, DelegationResponse{
		Accepted: true, DelegationID: req.DelegationID, TaskID: res.TaskID, Status: status, AcceptedAtMs: rec.CreatedAtMs,
		CorrelationID: req.CorrelationID,
		Principal:     &DelegationPrincipal{Subject: ident.Subject, Roles: append([]string(nil), ident.Roles...), DeptID: ident.DeptID, MaxSensitivity: ident.MaxSensitivity},
		CapabilityRef: req.CapabilityRef,
	})
}

func delegationStatusReason(rec delegInRecord, status string, terminal bool, outcome, reason string) string {
	if rec.Schema != federation.SchemaDelegationV2 || !terminal || outcome != "failed" || reason == "" {
		return reason
	}
	return sanitizeV2FailureReason(reason)
}

func sanitizeV2FailureReason(reason string) string {
	r := strings.ToLower(strings.TrimSpace(reason))
	switch {
	case strings.Contains(r, "approval"):
		return "approval_rejected"
	case strings.Contains(r, "estop"):
		return "estop_active"
	case strings.Contains(r, "takeover"):
		return "takeover_active"
	case strings.Contains(r, "capability"):
		return "capability_revoked"
	case strings.Contains(r, "budget"):
		return "budget_exceeded"
	case strings.Contains(r, "quarantin"):
		return "target_unavailable"
	default:
		return "execution_failed"
	}
}
