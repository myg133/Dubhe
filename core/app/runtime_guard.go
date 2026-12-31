package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentos/core/audit"
	"agentos/core/certmonitor"
	"agentos/core/config"
	"agentos/core/funnel"
	"agentos/core/orchestration"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func (a *App) loadPersistedTriggerPolicies(trig *funnel.TriggerEngine) error {
	if a.State == nil || trig == nil {
		return nil
	}
	raw, ok, err := a.State.GetKVValue(orchestration.KVTriggerPolicies)
	if err != nil {
		return fmt.Errorf("load persisted trigger policies: %w", err)
	}
	if !ok || strings.TrimSpace(raw) == "" {
		return nil
	}
	var items map[string]config.TriggerConfig
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return fmt.Errorf("decode persisted trigger policies: %w", err)
	}
	for _, tr := range items {
		if err := trig.Upsert(tr); err != nil {
			return fmt.Errorf("apply persisted trigger policy %s: %w", tr.TriggerID, err)
		}
	}
	return nil
}

func (a *App) runtimeBudgetPolicy(touchpointID string) (config.BudgetConfig, string, int64, bool) {
	if a.State == nil {
		return config.BudgetConfig{}, "", 0, false
	}
	raw, ok, err := a.State.GetKVValue(orchestration.KVBudgetPolicies)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return config.BudgetConfig{}, "", 0, false
	}
	var items map[string]config.RuntimeBudgetPolicy
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return config.BudgetConfig{}, "", 0, false
	}
	tp := strings.TrimSpace(touchpointID)
	if rec, found := items[tp]; found {
		return rec.Budget, rec.PolicyVersion, rec.EffectiveAtMs, true
	}
	if rec, found := items[""]; found {
		return rec.Budget, rec.PolicyVersion, rec.EffectiveAtMs, true
	}
	return config.BudgetConfig{}, "", 0, false
}

func (a *App) runCertMonitorLoop(ctx context.Context) {
	if a.CertMonitor == nil || a.Cfg == nil {
		return
	}
	interval := time.Duration(a.Cfg.Security.CertMonitor.CheckIntervalMs) * time.Millisecond
	if interval <= 0 {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			rep := a.CertMonitor.RunOnce()
			if a.SelfAnchor != nil {
				a.SelfAnchor.OnCertReport(rep)
			}
		}
	}
}

func (a *App) handleCertAlert(alert certmonitor.Alert) {
	if a.Funnel != nil {
		if alert.Status == "warning" {
			a.Funnel.Inc(funnel.KeyCertExpiryWarning)
		} else {
			a.Funnel.Inc(funnel.KeyCertExpiryCritical)
		}
	}
	if a.Audit != nil {
		decision := "cert_expiry_warning"
		if alert.Status != "warning" {
			decision = "cert_expiry_critical"
		}
		_, _ = a.Audit.Append(audit.Record{
			EventType:   audit.TypeAdmin,
			RequesterID: "system:cert-monitor",
			Principal:   &audit.Principal{AgentID: "star-core"},
			Decision:    decision,
			Detail:      alert.Detail,
		})
	}
	payload := map[string]any{
		"kind": "certificate", "severity": alert.Severity, "subject": alert.Subject,
		"name": alert.Name, "role": alert.Role, "status": alert.Status,
		"days_remaining": alert.DaysRemaining, "not_after_ms": alert.NotAfterMs,
		"title": alert.Title, "detail": alert.Detail,
	}
	a.emitGovernanceEvent("governance.cert_expiry", alert.Severity, alert.Subject, payload)
}

func (a *App) handleWakeupAlert(w funnel.WakeupAlert) {
	key := w.TriggerID + "|" + w.Status
	if w.AtMs <= 0 {
		w.AtMs = time.Now().UnixMilli()
	}
	day := time.UnixMilli(w.AtMs).UTC().Format("2006-01-02")
	a.wakeupAlertMu.Lock()
	if a.wakeupAlertSeen[key] == day {
		a.wakeupAlertMu.Unlock()
		return
	}
	a.wakeupAlertSeen[key] = day
	a.wakeupAlertMu.Unlock()
	counterKey := funnel.KeyWakeupLimitWarning
	decision := "wakeup_limit_warning"
	severity := "warning"
	title := fmt.Sprintf("唤醒累计上限临近: %s", w.TriggerID)
	if w.Status == "exhausted" {
		counterKey = funnel.KeyWakeupLimitExhausted
		decision = "wakeup_limit_exhausted"
		severity = "critical"
		title = fmt.Sprintf("唤醒累计上限已用尽: %s", w.TriggerID)
	}
	detail := fmt.Sprintf("trigger_id=%s count=%d limit=%d percent=%d mode=%s status=%s", w.TriggerID, w.Count, w.Limit, w.Percent, w.Mode, w.Status)
	if a.Funnel != nil {
		a.Funnel.Inc(counterKey)
	}
	if a.Audit != nil {
		_, _ = a.Audit.Append(audit.Record{
			EventType:   audit.TypeAdmin,
			RequesterID: "system:trigger-engine",
			Principal:   &audit.Principal{AgentID: "star-core"},
			Decision:    decision,
			Detail:      detail,
		})
	}
	payload := map[string]any{
		"kind": "wakeup_limit", "severity": severity, "subject": w.TriggerID,
		"trigger_id": w.TriggerID, "status": w.Status, "count": w.Count, "limit": w.Limit,
		"percent": w.Percent, "mode": w.Mode, "title": title, "detail": detail,
	}
	a.emitGovernanceEvent("governance.wakeup_limit", severity, w.TriggerID, payload)
}

func (a *App) emitGovernanceEvent(eventType, severity, subject string, payload map[string]any) {
	if a.Store == nil {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	nowMs := time.Now().UnixMilli()
	a.govEventMu.Lock()
	defer a.govEventMu.Unlock()
	last, _ := a.Store.LastEventSeq()
	ev := &pb.Event{
		EventId: "gov-" + uuid.NewString(), TouchpointId: "", Source: "core-governance",
		SchemaId: "governance.alert", SchemaVersion: "1", Cursor: int64(last) + 1,
		EventType: eventType, Priority: pb.Event_NORMAL, Sensitivity: "S1",
		OccurredAtMs: nowMs, Payload: raw, EntityId: subject,
	}
	if severity == "critical" {
		ev.Priority = pb.Event_HIGH
	}
	res, aerr := a.Store.AppendEvent("", ev, nowMs, a.Cfg.DedupWindowMs)
	if aerr == nil && !res.Duplicate && a.Dispatcher != nil {
		a.Dispatcher.Notify()
	}
}

func (a *App) checkWakeupAlertsOnStartup() {
	if a.Triggers == nil || a.Gov == nil || a.Cfg == nil {
		return
	}
	warnPercent := a.Cfg.EffectiveWakeupWarnPercent()
	for _, tr := range a.Triggers.All() {
		limit := int(tr.EffectiveWakeupTotalLimit())
		if limit <= 0 {
			continue
		}
		count, err := a.Gov.WakeupTotalCount(tr.TriggerID)
		if err != nil {
			continue
		}
		status := ""
		if count >= limit {
			status = "exhausted"
		} else if count*100 >= limit*warnPercent {
			status = "warning"
		}
		if status == "" {
			continue
		}
		mode := strings.TrimSpace(tr.WakeupExhaustedMode)
		if mode == "" {
			mode = "stop"
		}
		a.handleWakeupAlert(funnel.WakeupAlert{
			TriggerID: tr.TriggerID, Count: count, Limit: limit, Percent: count * 100 / limit,
			Mode: mode, Status: status, Exhausted: status == "exhausted", AtMs: time.Now().UnixMilli(),
		})
	}
}

func (a *App) GovernanceStatus() map[string]any {
	alerts := []map[string]any{}
	certs := []map[string]any{}
	if a.CertMonitor != nil {
		rep := a.CertMonitor.Report()
		for _, cs := range rep.Certs {
			certs = append(certs, map[string]any{
				"name": cs.Name, "role": cs.Role, "status": cs.Status, "subject": cs.Subject,
				"serial": cs.Serial, "not_before_ms": cs.NotBeforeMs, "not_after_ms": cs.NotAfterMs,
				"days_remaining": cs.DaysRemaining, "error": cs.Error,
			})
			if cs.Status == "ok" {
				continue
			}
			severity := "warning"
			title := fmt.Sprintf("证书临近到期: %s (%s)", cs.Name, cs.Role)
			detail := fmt.Sprintf("name=%s role=%s status=%s days_remaining=%.1f not_after_ms=%d serial=%s", cs.Name, cs.Role, cs.Status, cs.DaysRemaining, cs.NotAfterMs, cs.Serial)
			if cs.Status == "expired" {
				severity = "critical"
				title = fmt.Sprintf("证书已过期: %s (%s)", cs.Name, cs.Role)
			}
			if cs.Status == "error" {
				severity = "critical"
				title = fmt.Sprintf("证书检查失败: %s (%s)", cs.Name, cs.Role)
				detail = fmt.Sprintf("name=%s role=%s status=error path=%s error=%s", cs.Name, cs.Role, cs.Path, cs.Error)
			}
			alerts = append(alerts, map[string]any{
				"kind": "certificate", "severity": severity, "subject": cs.Name, "name": cs.Name,
				"role": cs.Role, "status": cs.Status, "days_remaining": cs.DaysRemaining,
				"not_after_ms": cs.NotAfterMs, "title": title, "detail": detail,
			})
		}
	}
	wakeups := []map[string]any{}
	if a.Triggers != nil && a.Gov != nil && a.Cfg != nil {
		warnPercent := a.Cfg.EffectiveWakeupWarnPercent()
		for _, tr := range a.Triggers.All() {
			limit := int(tr.EffectiveWakeupTotalLimit())
			if limit <= 0 {
				continue
			}
			count, err := a.Gov.WakeupTotalCount(tr.TriggerID)
			if err != nil {
				continue
			}
			pct := count * 100 / limit
			status := "ok"
			if count >= limit {
				status = "exhausted"
			} else if pct >= warnPercent {
				status = "warning"
			}
			mode := strings.TrimSpace(tr.WakeupExhaustedMode)
			if mode == "" {
				mode = "stop"
			}
			wakeups = append(wakeups, map[string]any{
				"trigger_id": tr.TriggerID, "enabled": tr.Enabled, "count": count, "limit": limit,
				"percent": pct, "warn_percent": warnPercent, "mode": mode, "status": status,
			})
			if status == "exhausted" {
				alerts = append(alerts, map[string]any{
					"kind": "wakeup_limit", "severity": "critical", "subject": tr.TriggerID,
					"trigger_id": tr.TriggerID, "status": status, "count": count, "limit": limit,
					"percent": pct, "mode": mode,
					"title":  fmt.Sprintf("唤醒累计上限已用尽: %s", tr.TriggerID),
					"detail": fmt.Sprintf("count=%d limit=%d mode=%s；mode=stop 停止新建任务，mode=continue 告警继续", count, limit, mode),
				})
			} else if status == "warning" {
				alerts = append(alerts, map[string]any{
					"kind": "wakeup_limit", "severity": "warning", "subject": tr.TriggerID,
					"trigger_id": tr.TriggerID, "status": status, "count": count, "limit": limit,
					"percent": pct, "mode": mode,
					"title":  fmt.Sprintf("唤醒累计上限临近: %s", tr.TriggerID),
					"detail": fmt.Sprintf("count=%d limit=%d percent=%d%% warn_percent=%d%%", count, limit, pct, warnPercent),
				})
			}
		}
	}
	return map[string]any{"governance_alerts": alerts, "certificates": certs, "wakeup_limits": wakeups}
}
