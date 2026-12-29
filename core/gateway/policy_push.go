package gateway

import (
	"context"
	"encoding/json"
	"time"

	"agentos/core/config"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

const budgetPolicyVersionDefault = "budget-config-v1"

func budgetConfigToPB(b config.BudgetConfig) *pb.Budget {
	return &pb.Budget{
		MaxTokens:     b.MaxTokens,
		MaxCostUsd:    b.MaxCostUsd,
		MaxWallTimeMs: b.MaxWallTimeMs,
		MaxToolCalls:  b.MaxToolCalls,
		MaxWakeups:    b.MaxWakeups,
	}
}

func filterSpecForTrigger(tr config.TriggerConfig) string {
	spec := map[string]any{"conditions": tr.Conditions, "prefilter": tr.LocalPrefilter}
	raw, _ := json.Marshal(spec)
	return string(raw)
}

func (g *Gateway) pushPoliciesToConn(conn *Conn) {
	g.policyMu.RLock()
	triggerSource := g.triggerSource
	budgetSource := g.budgetSource
	g.policyMu.RUnlock()
	triggers := g.cfg.Triggers
	if triggerSource != nil {
		triggers = triggerSource()
	}
	for _, tr := range triggers {
		_ = conn.send(&pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_TriggerPolicyUpdate{TriggerPolicyUpdate: &pb.TriggerPolicyUpdate{
			PolicyVersion:     tr.PolicyVersion,
			TriggerId:         tr.TriggerID,
			DeptId:            tr.DeptID,
			Source:            tr.Source,
			EventType:         tr.EventType,
			FilterJson:        filterSpecForTrigger(tr),
			TargetSkill:       tr.TargetSkill,
			ModelTier:         tr.ModelTier,
			Budget:            budgetConfigToPB(tr.Budget),
			WakeupQuotaPerMin: int32(tr.WakeupQuotaPerMin),
			Enabled:           tr.Enabled,
		}}})
	}
	budget := g.cfg.Budgets.Default
	policyVersion := budgetPolicyVersionDefault
	effectiveAt := g.now().UnixMilli()
	if budgetSource != nil {
		if b, pv, eff, ok := budgetSource(conn.TouchpointID); ok {
			budget = b
			if pv != "" {
				policyVersion = pv
			}
			if eff > 0 {
				effectiveAt = eff
			}
		}
	}
	_ = conn.send(&pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_BudgetUpdate{BudgetUpdate: &pb.BudgetUpdate{
		PolicyVersion: policyVersion,
		Budget:        budgetConfigToPB(budget),
		EffectiveAtMs: effectiveAt,
	}}})
}

func (g *Gateway) PushTriggerPolicyUpdate(tpID string, tr config.TriggerConfig) int {
	msg := &pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_TriggerPolicyUpdate{TriggerPolicyUpdate: &pb.TriggerPolicyUpdate{
		PolicyVersion:     tr.PolicyVersion,
		TriggerId:         tr.TriggerID,
		DeptId:            tr.DeptID,
		Source:            tr.Source,
		EventType:         tr.EventType,
		FilterJson:        filterSpecForTrigger(tr),
		TargetSkill:       tr.TargetSkill,
		ModelTier:         tr.ModelTier,
		Budget:            budgetConfigToPB(tr.Budget),
		WakeupQuotaPerMin: int32(tr.WakeupQuotaPerMin),
		Enabled:           tr.Enabled,
	}}}
	return g.broadcast(tpID, msg)
}

func (g *Gateway) PushBudgetUpdate(tpID, policyVersion string, b config.BudgetConfig, effectiveAtMs int64) int {
	if effectiveAtMs == 0 {
		effectiveAtMs = g.now().UnixMilli()
	}
	if policyVersion == "" {
		policyVersion = budgetPolicyVersionDefault
	}
	msg := &pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_BudgetUpdate{BudgetUpdate: &pb.BudgetUpdate{
		PolicyVersion: policyVersion,
		Budget:        budgetConfigToPB(b),
		EffectiveAtMs: effectiveAtMs,
	}}}
	return g.broadcast(tpID, msg)
}

func (g *Gateway) broadcast(tpID string, msg *pb.CoreMessage) int {
	g.mu.Lock()
	var conns []*Conn
	for _, c := range g.conns {
		if tpID != "" && c.TouchpointID != tpID {
			continue
		}
		st := c.getState()
		if st == StateActive || st == StateDegraded {
			conns = append(conns, c)
		}
	}
	g.mu.Unlock()
	n := 0
	for _, c := range conns {
		if err := c.send(msg); err == nil {
			n++
		}
	}
	if n == 0 && tpID != "" && g.relay != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if err := g.relay.sendCore(ctx, tpID, msg); err == nil {
			n = 1
		}
		cancel()
	}
	return n
}
