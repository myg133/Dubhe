package bridge

import (
	"encoding/json"
	"strings"

	"agentos/core/hub"
	"agentos/core/orchestration"
	"agentos/shared/federation"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func intArg(args map[string]any, key string) (int, bool) {
	v, ok := args[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		iv, err := n.Int64()
		if err == nil {
			return int(iv), true
		}
	}
	return 0, false
}

func stringArg(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

func exactConstraintVersion(constraint string) string {
	c := strings.TrimSpace(constraint)
	c = strings.TrimPrefix(c, "=")
	if c == "" {
		return ""
	}
	if _, ok := parseSemVersion(c); ok {
		return c
	}
	return ""
}

func (b *Bridge) resolveCallerInboundGrant(peerID, skill, version, dept, maxSens string, args map[string]any) (hub.CapabilityGrant, string, string) {
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	if !b.bc.Federation.Enabled || !b.peerGrantsMode(peerID) {
		return hub.CapabilityGrant{}, "", "capability_required"
	}
	b.ensureGrantsLoadedLocked()
	grants := b.filterGrantsLocked(peerID, GrantDirectionInbound)
	skill = strings.TrimSpace(skill)
	resolved := strings.TrimSpace(version)
	if resolved == "" {
		resolved = exactInboundVersion(grants, skill)
	}
	if resolved == "" {
		return hub.CapabilityGrant{}, "", "version_not_allowed"
	}
	return b.matchCallerInboundGrant(grants, skill, resolved, dept, maxSens, args)
}

func exactInboundVersion(grants []hub.CapabilityGrant, skill string) string {
	for _, g := range grants {
		if g.SkillID == skill {
			if v := exactConstraintVersion(g.VersionConstraint); v != "" {
				return v
			}
		}
	}
	return ""
}

func (b *Bridge) matchCallerInboundGrant(grants []hub.CapabilityGrant, skill, resolved, dept, maxSens string, args map[string]any) (hub.CapabilityGrant, string, string) {
	now := b.nowMs()
	bestReason := "capability_not_found"
	bestPriority := 99
	for _, g := range grants {
		if g.SkillID != skill {
			continue
		}
		if argDomain := stringArg(args, "domain"); argDomain != "" && argDomain != g.Domain {
			continue
		}
		ok, why := grantMatches(g, GrantDirectionInbound, resolved, dept, maxSens, now)
		if ok && b.effectiveGrantState(g, now) == g.State {
			return g, resolved, ""
		}
		if !ok {
			if p := grantReasonPriority(g, now); why != "" && p < bestPriority {
				bestReason, bestPriority = why, p
			}
		}
	}
	return hub.CapabilityGrant{}, "", bestReason
}

func (b *Bridge) activeInboundDeclarations(peerID string) []hub.CapabilityGrant {
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	if !b.bc.Federation.Enabled {
		return nil
	}
	b.ensureGrantsLoadedLocked()
	now := b.nowMs()
	out := []hub.CapabilityGrant{}
	for _, g := range b.filterGrantsLocked(peerID, GrantDirectionInbound) {
		st := b.effectiveGrantState(g, now)
		if st != GrantStateActive && st != GrantStateSuspended {
			continue
		}
		g.State = st
		g.Direction = GrantDirectionInbound
		g.PeerID = peerID
		out = append(out, g)
		if len(out) >= 100 {
			break
		}
	}
	return out
}

func (b *Bridge) buildV2Hop(parent *federation.TaskContext, args map[string]any, grant hub.CapabilityGrant, peerID string) (*federation.HopChain, string) {
	hard := b.bc.Federation.DefaultMaxHops
	if hard < 1 {
		hard = 1
	}
	if parent != nil {
		targetCore := ""
		if pr := b.findPeerByID(peerID); pr != nil {
			targetCore = strings.TrimSpace(pr.config().CoreID)
		}
		return b.subdelegationHop(parent, targetCore, hard)
	}
	return b.rootHop(args, grant, hard)
}

func (b *Bridge) subdelegationHop(parent *federation.TaskContext, targetCore string, hard int) (*federation.HopChain, string) {
	if !b.bc.Federation.AllowSubdelegation {
		return nil, "subdelegation_not_allowed"
	}
	if !parent.AllowSubdelegation || parent.HopIndex < 1 || parent.HopIndex >= parent.MaxHops {
		return nil, "hop_limit_exceeded"
	}
	next := parent.HopIndex + 1
	if next > hard || next > parent.MaxHops {
		return nil, "hop_limit_exceeded"
	}
	if b.hopPathLoops(parent.Path, targetCore) {
		return nil, "path_loop"
	}
	path := append(append([]federation.HopEntry(nil), parent.Path...), federation.HopEntry{CoreID: b.cfg.CoreID, BridgeID: b.bc.BridgeID})
	return &federation.HopChain{HopIndex: next, MaxHops: parent.MaxHops, AllowSubdelegation: parent.AllowSubdelegation && next < parent.MaxHops, Path: path}, ""
}

func (b *Bridge) hopPathLoops(path []federation.HopEntry, targetCore string) bool {
	for _, e := range path {
		if e.CoreID == b.cfg.CoreID || (targetCore != "" && e.CoreID == targetCore) {
			return true
		}
	}
	return false
}

func (b *Bridge) rootHop(args map[string]any, grant hub.CapabilityGrant, hard int) (*federation.HopChain, string) {
	maxHops := 1
	if v, ok := intArg(args, "max_hops"); ok {
		maxHops = v
	}
	allowSub, _ := args["allow_subdelegation"].(bool)
	if maxHops < 1 || maxHops > hard {
		return nil, "hop_limit_exceeded"
	}
	if maxHops > 1 && !rootHopSubAllowed(b, grant, allowSub, maxHops) {
		return nil, "hop_limit_exceeded"
	}
	return &federation.HopChain{HopIndex: 1, MaxHops: maxHops, AllowSubdelegation: allowSub && maxHops > 1, Path: []federation.HopEntry{{CoreID: b.cfg.CoreID, BridgeID: b.bc.BridgeID}}}, ""
}

func rootHopSubAllowed(b *Bridge, grant hub.CapabilityGrant, allowSub bool, maxHops int) bool {
	if !allowSub || !grant.AllowSubdelegation || !b.bc.Federation.AllowSubdelegation {
		return false
	}
	return maxHops <= grant.MaxHops && grant.MaxHops >= 2
}

func (b *Bridge) peerCardRefForDelegation(peerID string) (int64, string) {
	nowMs := b.nowMs()
	b.capMu.Lock()
	st := PeerCardState{}
	if b.peerCards != nil && b.peerCards[peerID] != nil {
		st = *b.peerCards[peerID]
	}
	b.capMu.Unlock()
	if st.Verified && st.Version > 0 && st.ExpiresAtMs > nowMs {
		return st.Version, st.Digest
	}
	card, err := b.FetchCapabilityCard(peerID)
	if err != nil || card == nil {
		return 0, ""
	}
	return card.CardVersion, card.CardDigest
}

func (b *Bridge) resolveV2ManifestDigest(peerID string, grant hub.CapabilityGrant, version string, args map[string]any) (string, string) {
	digest := stringArg(args, "manifest_digest")
	if digest == "" {
		digest = grant.ManifestDigest
	}
	if digest == "" && b.bc.Federation.Enabled {
		m, err := b.FetchCapabilityManifest(peerID, grant.SkillID, version)
		if err == nil && m != nil && m.ManifestDigest != "" {
			digest = m.ManifestDigest
		} else if err != nil && manifestPullReason(err) != "capability_unavailable" {
			return "", "manifest_unavailable"
		}
	}
	if digest != "" && !validGrantDigest(digest) {
		return "", "invalid_capability_ref"
	}
	return digest, ""
}

func (b *Bridge) resolveV2CardRef(peerID string, args map[string]any) (string, int, string) {
	cardDigest := stringArg(args, "card_digest")
	cardVersion, _ := intArg(args, "card_version")
	if (cardDigest == "" || cardVersion == 0) && b.bc.Federation.Enabled {
		ver, dig := b.peerCardRefForDelegation(peerID)
		if cardDigest == "" {
			cardDigest = dig
		}
		if cardVersion == 0 {
			cardVersion = int(ver)
		}
	}
	if cardDigest != "" && !validGrantDigest(cardDigest) {
		return "", 0, "invalid_capability_ref"
	}
	return cardDigest, cardVersion, ""
}

func (b *Bridge) buildV2CapabilityRef(peerID string, grant hub.CapabilityGrant, version string, args map[string]any) (*federation.CapabilityRef, string) {
	if argDomain := stringArg(args, "domain"); argDomain != "" && argDomain != grant.Domain {
		return nil, "capability_mismatch"
	}
	manifestDigest, reason := b.resolveV2ManifestDigest(peerID, grant, version, args)
	if reason != "" {
		return nil, reason
	}
	cardDigest, cardVersion, reason := b.resolveV2CardRef(peerID, args)
	if reason != "" {
		return nil, reason
	}
	return &federation.CapabilityRef{
		Domain: grant.Domain, SkillID: grant.SkillID, Version: version,
		ManifestDigest: manifestDigest, CardDigest: cardDigest, CardVersion: int64(cardVersion),
	}, ""
}

func (b *Bridge) buildV2Budget(grant hub.CapabilityGrant, args map[string]any) (*federation.Budget, string) {
	owner := stringArg(args, "budget_owner")
	if owner == "" && grant.Budget != nil {
		owner = grant.Budget.Owner
	}
	owner = strings.ToLower(strings.TrimSpace(owner))
	if owner == "" {
		owner = "target_core"
	}
	if owner != "target_core" && owner != "origin_core" {
		return nil, "invalid_budget"
	}
	maxSteps := 0
	if grant.Budget != nil {
		maxSteps = grant.Budget.MaxSteps
	}
	if v, ok := intArg(args, "max_steps"); ok {
		maxSteps = v
	}
	if maxSteps < 0 || maxSteps > 100 {
		return nil, "invalid_budget"
	}
	return &federation.Budget{Owner: owner, MaxSteps: maxSteps}, ""
}

func (b *Bridge) buildV2DelegationRequest(cmd *pb.Command, args map[string]any, outRec *delegOutRecord) (*DelegationRequest, string) {
	parentCtx := b.taskFederationParent(cmd.TaskId)
	corrID, originRef, rootCore := b.v2OriginIdentity(cmd, parentCtx)
	outRec.CorrelationID = corrID
	grant, version, reason := b.resolveCallerInboundGrant(outRec.PeerID, outRec.TargetSkill, outRec.TargetVersion, outRec.DeptID, outRec.MaxSensitivity, args)
	if reason != "" {
		return nil, reason
	}
	if reason := b.peerCardBlockReason(outRec.PeerID); reason != "" {
		return nil, reason
	}
	hop, hopReason := b.buildV2Hop(parentCtx, args, grant, outRec.PeerID)
	if hopReason != "" {
		return nil, hopReason
	}
	capRef, capReason := b.buildV2CapabilityRef(outRec.PeerID, grant, version, args)
	if capReason != "" {
		return nil, capReason
	}
	budget, budgetReason := b.buildV2Budget(grant, args)
	if budgetReason != "" {
		return nil, budgetReason
	}
	effSens := effectiveDelegationSensitivity(outRec.MaxSensitivity, &grant, nil, b.bc.DelegateMaxSensitivity, "")
	req := &DelegationRequest{
		DelegationID: outRec.DelegationID, OriginCoreID: b.cfg.CoreID, OriginBridgeID: b.bc.BridgeID,
		TargetSkill: outRec.TargetSkill, TargetVersion: version, Intent: outRec.Intent, Context: outRec.Context,
		RequesterSubject: outRec.Requester, RequesterDept: outRec.DeptID, MaxSensitivity: effSens,
		TraceID: outRec.TraceID, Schema: federation.SchemaDelegationV2, CorrelationID: corrID,
		FederatedSubject: "bridge-peer/" + b.cfg.CoreID, OriginTaskRef: originRef,
		CapabilityRef: capRef, Budget: budget, Hop: hop,
		InboundDeclaration: b.activeInboundDeclarations(outRec.PeerID),
	}
	if err := signDelegationEnvelope(b.keyPair(), b.bc.BridgeID, req); err != nil {
		return nil, "envelope_sign_failed"
	}
	outRec.RootCoreID = rootCore
	outRec.HopIndex = hop.HopIndex
	outRec.CapabilityRef = capRef
	return req, ""
}

func (b *Bridge) taskFederationParent(taskID string) *federation.TaskContext {
	if b.state == nil || strings.TrimSpace(taskID) == "" {
		return nil
	}
	task, ok, err := b.state.GetTask(taskID)
	if err != nil || !ok || task == nil || task.Federation == nil || !task.Federation.Inbound || task.Federation.CorrelationID == "" {
		return nil
	}
	return task.Federation
}

func (b *Bridge) v2OriginIdentity(cmd *pb.Command, parent *federation.TaskContext) (string, *federation.OriginTaskRef, string) {
	ref := &federation.OriginTaskRef{
		CoreID: b.cfg.CoreID, TaskID: cmd.TaskId, RunID: cmd.RunId, StepID: cmd.StepId, IdempotencyKey: cmd.IdempotencyKey,
	}
	if parent != nil {
		return parent.CorrelationID, ref, parent.RootCoreID
	}
	return federation.DeriveCorrelationID(b.cfg.CoreID, cmd.TaskId, cmd.RunId, cmd.StepId, cmd.IdempotencyKey), ref, b.cfg.CoreID
}

func (b *Bridge) prepareDelegateRequest(cmd *pb.Command, args map[string]any, outRec *delegOutRecord) (*DelegationRequest, string) {
	if len(outRec.EnvelopeJSON) > 0 {
		var cached DelegationRequest
		if err := json.Unmarshal(outRec.EnvelopeJSON, &cached); err == nil {
			outRec.Schema = cached.Schema
			outRec.CorrelationID = cached.CorrelationID
			if cached.Hop != nil {
				outRec.HopIndex = cached.Hop.HopIndex
			}
			if cached.CapabilityRef != nil {
				outRec.CapabilityRef = cached.CapabilityRef
			}
			if cached.Hop != nil && len(cached.Hop.Path) > 0 {
				outRec.RootCoreID = cached.Hop.Path[0].CoreID
			}
			return &cached, ""
		}
	}
	if b.peerGrantsMode(outRec.PeerID) {
		return b.buildV2DelegationRequest(cmd, args, outRec)
	}
	return &DelegationRequest{
		DelegationID: outRec.DelegationID, OriginCoreID: b.cfg.CoreID, OriginBridgeID: b.bc.BridgeID,
		TargetSkill: outRec.TargetSkill, TargetVersion: outRec.TargetVersion, Intent: outRec.Intent,
		Context: outRec.Context, RequesterSubject: outRec.Requester, RequesterDept: outRec.DeptID,
		MaxSensitivity: outRec.MaxSensitivity, TraceID: outRec.TraceID,
	}, ""
}

func (b *Bridge) persistV2Envelope(cmd *pb.Command, req *DelegationRequest, outRec *delegOutRecord) error {
	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}
	outRec.Schema = federation.SchemaDelegationV2
	outRec.CorrelationID = req.CorrelationID
	outRec.EnvelopeJSON = raw
	if err := b.saveOutRecord(outRec); err != nil {
		return err
	}
	b.recordOutboundTaskFederation(cmd, req)
	return nil
}

func (b *Bridge) recordOutboundTaskFederation(cmd *pb.Command, req *DelegationRequest) {
	if b.state == nil || req == nil || req.Hop == nil || len(req.Hop.Path) == 0 {
		return
	}
	fedCtx := &federation.TaskContext{
		CorrelationID: req.CorrelationID, RootCoreID: req.Hop.Path[0].CoreID,
		OriginTaskRef: req.OriginTaskRef, FederatedSubject: req.FederatedSubject,
		HopIndex: req.Hop.HopIndex, MaxHops: req.Hop.MaxHops, AllowSubdelegation: req.Hop.AllowSubdelegation,
		Path: append([]federation.HopEntry(nil), req.Hop.Path...), Inbound: false,
	}
	_, _ = b.state.UpdateTask(cmd.TaskId, func(t *orchestration.TaskState) error {
		if t == nil {
			return nil
		}
		if t.Federation != nil && t.Federation.Inbound {
			return nil
		}
		t.Federation = fedCtx
		return nil
	})
}

func terminalRemoteCode(code string) bool {
	switch code {
	case ErrQuarantined, ErrDelegationDenied, ErrAuth, ErrPeerUnknown, ErrBadRequest,
		ErrCapabilityDenied, ErrCapabilityRequired, ErrCapabilityMismatch, ErrHopLimit, ErrEnvelopeSignature:
		return true
	}
	return false
}

func remoteRejectReason(code, reason string) string {
	reason = strings.TrimSpace(reason)
	if reason != "" {
		return "remote_" + strings.ToLower(reason)
	}
	return "remote_" + strings.ToLower(code)
}
