package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/certmonitor"
	"agentos/core/config"
	"agentos/core/funnel"
	"agentos/shared/identity"
)

func r17Ptr(v int32) *int32 { return &v }

func TestR17CertMonitorThresholdsAndDedup(t *testing.T) {
	dir := t.TempDir()
	ca, err := identity.NewLocalCA("r17-ca", "agentos.local")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 28, 2, 0, 0, 0, time.UTC)
	ca.Now = func() time.Time { return now }
	okCert, err := ca.IssueTouchpoint("tp-ok", "it-ops", "dept-private", 90*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	warnCert, err := ca.IssueTouchpoint("tp-warn", "it-ops", "dept-private", 5*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ca.Now = func() time.Time { return now.Add(-40 * 24 * time.Hour) }
	expiredCert, err := ca.IssueTouchpoint("tp-expired", "it-ops", "dept-private", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ca.Now = func() time.Time { return now }
	write := func(name string, ic *identity.IssuedCert) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, ic.CertPEM, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	okPath := write("ok.crt", okCert)
	warnPath := write("warn.crt", warnCert)
	expiredPath := write("expired.crt", expiredCert)
	missingPath := filepath.Join(dir, "missing.crt")
	targets := []config.CertTarget{
		{Name: "ok", Role: "ca", Path: okPath},
		{Name: "warn", Role: "southbound", Path: warnPath},
		{Name: "expired", Role: "northbound", Path: expiredPath},
		{Name: "missing", Role: "touchpoint_client", Path: missingPath},
	}
	alerts := []certmonitor.Alert{}
	mon := certmonitor.New(config.CertMonitorConfig{Enabled: true, WarnDays: 30, CheckIntervalMs: 1000}, targets, func(a certmonitor.Alert) {
		alerts = append(alerts, a)
	}, func() time.Time { return now })
	rep := mon.RunOnce()
	if len(rep.Certs) != 4 {
		t.Fatalf("certs=%d", len(rep.Certs))
	}
	if rep.Certs[0].Status != "ok" || rep.Certs[1].Status != "warning" || rep.Certs[2].Status != "expired" || rep.Certs[3].Status != "error" {
		t.Fatalf("statuses unexpected: %+v", rep.Certs)
	}
	if rep.Certs[1].DaysRemaining != 5 || rep.Certs[2].Serial == "" {
		t.Fatalf("cert fields unexpected: %+v", rep.Certs)
	}
	if len(alerts) != 3 {
		t.Fatalf("alerts=%d want 3: %+v", len(alerts), alerts)
	}
	byName := map[string]certmonitor.Alert{}
	for _, a := range alerts {
		byName[a.Name] = a
	}
	if byName["warn"].Severity != "warning" || byName["expired"].Severity != "critical" || byName["missing"].Status != "error" {
		t.Fatalf("alert fields unexpected: %+v", byName)
	}
	mon.RunOnce()
	if len(alerts) != 3 {
		t.Fatalf("same-day rerun must not re-emit alerts, got %d", len(alerts))
	}
	now = now.Add(24 * time.Hour)
	mon.RunOnce()
	if len(alerts) != 6 {
		t.Fatalf("next-day rerun must emit daily reminders, got %d", len(alerts))
	}
	if len(mon.Report().Certs) != 4 {
		t.Fatalf("report snapshot lost certs")
	}
}

func TestR17CertMonitorAppAlertPipelineAuditEvent(t *testing.T) {
	dir := t.TempDir()
	ca, err := identity.NewLocalCA("r17-app-ca", "agentos.local")
	if err != nil {
		t.Fatal(err)
	}
	ca.Now = func() time.Time { return time.Now().Add(-120 * 24 * time.Hour) }
	expCert, err := ca.IssueTouchpoint("tp-exp", "it-ops", "dept-private", 125*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ca.Now = nil
	expPath := filepath.Join(dir, "expiring.crt")
	if err := os.WriteFile(expPath, expCert.CertPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	cfg.Security.CertMonitor = config.CertMonitorConfig{
		Enabled: true, WarnDays: 30, CheckIntervalMs: 60000,
		Certs: []config.CertTarget{{Name: "expiring-test", Role: "test", Path: expPath}},
	}
	a, _ := startCore(t, cfg)
	if a.CertMonitor == nil {
		t.Fatalf("cert monitor not started")
	}
	if a.Funnel.Snapshot()[funnel.KeyCertExpiryWarning] < 1 {
		t.Fatalf("funnel counter missing: %v", a.Funnel.Snapshot())
	}
	gs := a.GovernanceStatus()
	alerts, _ := gs["governance_alerts"].([]map[string]any)
	foundAlert := false
	for _, al := range alerts {
		if al["kind"] == "certificate" && al["subject"] == "expiring-test" && al["severity"] == "warning" {
			foundAlert = true
		}
	}
	if !foundAlert {
		t.Fatalf("governance status missing certificate alert: %v", gs)
	}
	recs, err := a.Audit.List(0)
	if err != nil {
		t.Fatal(err)
	}
	auditHit := false
	for _, rec := range recs {
		if rec.Decision == "cert_expiry_warning" && strings.Contains(rec.Detail, "name=expiring-test") && rec.RequesterID == "system:cert-monitor" {
			auditHit = true
		}
	}
	if !auditHit {
		t.Fatalf("cert_expiry_warning audit record missing")
	}
	stored, err := a.Store.ReadEventsAfter(0, 500)
	if err != nil {
		t.Fatal(err)
	}
	eventHit := false
	for _, rec := range stored {
		ev, eerr := rec.EventPB()
		if eerr != nil {
			continue
		}
		if ev.Source == "core-governance" && ev.EventType == "governance.cert_expiry" {
			payload := funnel.EventPayload(ev)
			if payload["subject"] == "expiring-test" && payload["kind"] == "certificate" {
				eventHit = true
			}
		}
	}
	if !eventHit {
		t.Fatalf("governance.cert_expiry event missing")
	}
	if verify, verr := a.Audit.Verify(); verr != nil || !verify.Valid {
		t.Fatalf("audit chain invalid after cert alert: %+v err=%v", verify, verr)
	}
}
