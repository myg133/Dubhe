package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"agentos/core/orchestration"
	"agentos/core/situation"
)

func (a *App) runtimeModelProfile() string {
	if a.State != nil {
		if v, ok, err := a.State.GetKVValue(orchestration.KVModelProfile); err == nil && ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	if a.Inference != nil {
		if p := strings.TrimSpace(a.Inference.ModelProfile()); p != "" {
			return p
		}
	}
	if a.Cfg != nil {
		return a.Cfg.Inference.ModelProfile
	}
	return ""
}

func (a *App) runtimeModelTier() string {
	if a.State != nil {
		if v, ok, err := a.State.GetKVValue(orchestration.KVModelTier); err == nil && ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func (a *App) SetSituationProvider(fn func(nowMs int64) map[string]situation.SourceSnapshot) {
	a.sitProviderMu.Lock()
	a.sitProvider = fn
	a.sitProviderMu.Unlock()
}

func (a *App) getSituationProvider() func(nowMs int64) map[string]situation.SourceSnapshot {
	a.sitProviderMu.Lock()
	defer a.sitProviderMu.Unlock()
	if a.sitProvider != nil {
		return a.sitProvider
	}
	return a.registrySnapshots
}

func (a *App) registrySnapshots(nowMs int64) map[string]situation.SourceSnapshot {
	out := map[string]situation.SourceSnapshot{}
	if a.Registry == nil {
		return out
	}
	for _, info := range a.Registry.All() {
		if info == nil || info.TouchpointID == "" {
			continue
		}
		health := "healthy"
		if !info.Connected {
			health = "degraded"
		}
		maxRank := 0
		read := []string{}
		write := []situation.CapabilityWrite{}
		events := []string{}
		if info.Manifest != nil {
			for _, t := range info.Manifest.Tools {
				if situation.SensitivityRank(t.Sensitivity) > maxRank {
					maxRank = situation.SensitivityRank(t.Sensitivity)
				}
				switch t.SideEffect.String() {
				case "READ_ONLY":
					read = append(read, t.Name)
				default:
					write = append(write, situation.CapabilityWrite{Tool: t.Name, SideEffect: t.SideEffect.String(), Approval: "required"})
				}
			}
			for _, es := range info.Manifest.Events {
				events = append(events, es.Source)
				if situation.SensitivityRank(es.SensitivityDefault) > maxRank {
					maxRank = situation.SensitivityRank(es.SensitivityDefault)
				}
			}
		}
		sens := "S1"
		switch maxRank {
		case 0:
			sens = "S0"
		case 1:
			sens = "S1"
		case 2:
			sens = "S2"
		case 3:
			sens = "S3"
		}
		capSummary := ""
		if info.Manifest != nil {
			capSummary = fmt.Sprintf("tools=%d skills=%d sources=%d", len(info.Manifest.Tools), len(info.Manifest.Skills), len(info.Manifest.Events))
		}
		access := []string{}
		if info.Scope != "" {
			access = append(access, info.Scope)
		}
		out[info.TouchpointID] = situation.SourceSnapshot{
			Source: info.TouchpointID, ObservedAt: nowMs, Confidence: 0.95,
			AuthoritativeSystems: true,
			Systems: []situation.System{{
				SystemID: info.TouchpointID, Name: info.TouchpointID, DeptID: info.OwnerDept,
				Owner: info.OwnerDept, AccessLevels: access, TouchpointID: info.TouchpointID,
				CapabilitySummary: capSummary, Health: health, Exists: true,
				Meta: situation.Meta{Sensitivity: sens, Confidence: 0.95},
			}},
			Capabilities: []situation.CapabilityMatrix{{
				SystemID: info.TouchpointID, DeptID: info.OwnerDept, Owner: info.OwnerDept,
				AccessLevels: access, Read: read, Write: write, EventSources: events,
				Meta: situation.Meta{Sensitivity: sens, Confidence: 0.95},
			}},
		}
	}
	return out
}

func (a *App) refreshTouchpointSituation(tpID string) {
	if a == nil || a.Situation == nil || tpID == "" {
		return
	}
	provider := a.getSituationProvider()
	if provider == nil {
		return
	}
	now := time.Now().UnixMilli()
	snaps := provider(now)
	snap, ok := snaps[tpID]
	if !ok {
		return
	}
	_, _ = a.Situation.RefreshSource(now, snap)
}

func (a *App) runSituationLoop(ctx context.Context, done chan struct{}) {
	defer close(done)
	interval := a.Cfg.Situation.ReconcileIntervalMs
	if interval <= 0 {
		interval = 900_000
	}
	for i := range a.Cfg.Situation.Sources {
		src := &a.Cfg.Situation.Sources[i]
		if src.ReconcileIntervalMs > 0 && src.ReconcileIntervalMs < interval {
			interval = src.ReconcileIntervalMs
		}
	}
	ticker := time.NewTicker(time.Duration(interval) * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := time.Now().UnixMilli()
			provider := a.getSituationProvider()
			var snaps map[string]situation.SourceSnapshot
			if provider != nil {
				snaps = provider(now)
			}
			a.Situation.Maintain(now, snaps)
		}
	}
}
