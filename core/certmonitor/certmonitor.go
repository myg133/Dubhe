package certmonitor

import (
	"fmt"
	"sync"
	"time"

	"agentos/core/config"
	"agentos/shared/identity"
)

type CertStatus struct {
	Name          string  `json:"name"`
	Role          string  `json:"role"`
	Path          string  `json:"path"`
	Subject       string  `json:"subject,omitempty"`
	Serial        string  `json:"serial,omitempty"`
	NotBeforeMs   int64   `json:"not_before_ms,omitempty"`
	NotAfterMs    int64   `json:"not_after_ms,omitempty"`
	DaysRemaining float64 `json:"days_remaining"`
	Status        string  `json:"status"`
	Error         string  `json:"error,omitempty"`
}

type Report struct {
	CheckedAtMs int64        `json:"checked_at_ms"`
	WarnDays    int          `json:"warn_days"`
	Certs       []CertStatus `json:"certs"`
}

type Alert struct {
	Kind          string  `json:"kind"`
	Severity      string  `json:"severity"`
	Subject       string  `json:"subject"`
	Name          string  `json:"name"`
	Role          string  `json:"role"`
	Path          string  `json:"path"`
	Status        string  `json:"status"`
	DaysRemaining float64 `json:"days_remaining"`
	NotAfterMs    int64   `json:"not_after_ms,omitempty"`
	Title         string  `json:"title"`
	Detail        string  `json:"detail"`
	AtMs          int64   `json:"at_ms"`
}

type Monitor struct {
	cfg      config.CertMonitorConfig
	targets  []config.CertTarget
	onAlert  func(Alert)
	now      func() time.Time
	mu       sync.Mutex
	report   Report
	lastSeen map[string]string
}

func New(cfg config.CertMonitorConfig, targets []config.CertTarget, onAlert func(Alert), now func() time.Time) *Monitor {
	if now == nil {
		now = time.Now
	}
	cp := make([]config.CertTarget, len(targets))
	copy(cp, targets)
	return &Monitor{
		cfg:      cfg,
		targets:  cp,
		onAlert:  onAlert,
		now:      now,
		lastSeen: map[string]string{},
	}
}

func (m *Monitor) RunOnce() Report {
	m.mu.Lock()
	now := m.now()
	report := Report{CheckedAtMs: now.UnixMilli(), WarnDays: m.cfg.WarnDays, Certs: make([]CertStatus, 0, len(m.targets))}
	alerts := []Alert{}
	present := map[string]bool{}
	for _, t := range m.targets {
		cs := CertStatus{Name: t.Name, Role: t.Role, Path: t.Path}
		cert, err := identity.LoadCertPEM(t.Path)
		if err != nil {
			cs.Status = "error"
			cs.DaysRemaining = 0
			cs.Error = err.Error()
		} else {
			cs.Subject = cert.Subject.CommonName
			cs.Serial = identity.CertSerialHex(cert)
			cs.NotBeforeMs = cert.NotBefore.UnixMilli()
			cs.NotAfterMs = cert.NotAfter.UnixMilli()
			cs.DaysRemaining = daysRemaining(now, cert.NotAfter)
			switch {
			case !now.Before(cert.NotAfter):
				cs.Status = "expired"
			case m.cfg.WarnDays > 0 && cs.DaysRemaining < float64(m.cfg.WarnDays):
				cs.Status = "warning"
			default:
				cs.Status = "ok"
			}
		}
		report.Certs = append(report.Certs, cs)
		key := t.Name + "|" + t.Role + "|" + t.Path
		present[key] = true
		if cs.Status == "ok" {
			delete(m.lastSeen, key)
			continue
		}
		stamp := now.UTC().Format("2006-01-02")
		seen := cs.Status + "|" + stamp
		if m.lastSeen[key] == seen {
			continue
		}
		m.lastSeen[key] = seen
		severity := "warning"
		if cs.Status == "expired" || cs.Status == "error" {
			severity = "critical"
		}
		title := fmt.Sprintf("证书临近到期: %s (%s)", cs.Name, cs.Role)
		detail := fmt.Sprintf("name=%s role=%s status=%s days_remaining=%.1f not_after_ms=%d serial=%s", cs.Name, cs.Role, cs.Status, cs.DaysRemaining, cs.NotAfterMs, cs.Serial)
		if cs.Status == "expired" {
			title = fmt.Sprintf("证书已过期: %s (%s)", cs.Name, cs.Role)
		}
		if cs.Status == "error" {
			title = fmt.Sprintf("证书检查失败: %s (%s)", cs.Name, cs.Role)
			detail = fmt.Sprintf("name=%s role=%s status=error path=%s error=%s", cs.Name, cs.Role, cs.Path, cs.Error)
		}
		alerts = append(alerts, Alert{
			Kind: "certificate", Severity: severity, Subject: cs.Name, Name: cs.Name, Role: cs.Role,
			Path: cs.Path, Status: cs.Status, DaysRemaining: cs.DaysRemaining, NotAfterMs: cs.NotAfterMs,
			Title: title, Detail: detail, AtMs: now.UnixMilli(),
		})
	}
	for k := range m.lastSeen {
		if !present[k] {
			delete(m.lastSeen, k)
		}
	}
	m.report = report
	cp := Report{CheckedAtMs: report.CheckedAtMs, WarnDays: report.WarnDays, Certs: append([]CertStatus(nil), report.Certs...)}
	m.mu.Unlock()
	if m.onAlert != nil {
		for _, a := range alerts {
			m.onAlert(a)
		}
	}
	return cp
}

func (m *Monitor) Report() Report {
	m.mu.Lock()
	defer m.mu.Unlock()
	return Report{CheckedAtMs: m.report.CheckedAtMs, WarnDays: m.report.WarnDays, Certs: append([]CertStatus(nil), m.report.Certs...)}
}

func daysRemaining(now, notAfter time.Time) float64 {
	d := notAfter.Sub(now).Hours() / 24
	if d < 0 {
		return d
	}
	return float64(int(d*10+0.5)) / 10
}
