package config

import (
	"errors"
	"fmt"
	"strings"
)

type SelfAnchorConfig struct {
	Enabled                    bool              `json:"enabled"`
	TouchpointID               string            `json:"touchpoint_id"`
	OwnerDept                  string            `json:"owner_dept"`
	Scope                      string            `json:"scope"`
	ReemitIntervalMs           int64             `json:"reemit_interval_ms"`
	ReceiptAnomalyMaxLatencyMs int64             `json:"receipt_anomaly_max_latency_ms"`
	Sources                    SelfAnchorSources `json:"sources"`
}

type SelfAnchorSources struct {
	Process SelfAnchorProcessSource `json:"process"`
	Port    SelfAnchorPortSource    `json:"port"`
	Disk    SelfAnchorDiskSource    `json:"disk"`
	Log     SelfAnchorLogSource     `json:"log"`
	Store   SelfAnchorStoreSource   `json:"store"`
}

type SelfAnchorProcessSpec struct {
	Name string `json:"name"`
	Role string `json:"role"`
}

type SelfAnchorProcessSource struct {
	Enabled          *bool                   `json:"enabled,omitempty"`
	IntervalMs       int64                   `json:"interval_ms"`
	FailureThreshold int                     `json:"failure_threshold"`
	Processes        []SelfAnchorProcessSpec `json:"processes"`
}

type SelfAnchorPortProbe struct {
	Name     string `json:"name"`
	Address  string `json:"address"`
	Protocol string `json:"protocol,omitempty"`
}

type SelfAnchorPortSource struct {
	Enabled          *bool                 `json:"enabled,omitempty"`
	IntervalMs       int64                 `json:"interval_ms"`
	TimeoutMs        int64                 `json:"timeout_ms"`
	FailureThreshold int                   `json:"failure_threshold"`
	Probes           []SelfAnchorPortProbe `json:"probes,omitempty"`
}

type SelfAnchorDiskSource struct {
	Enabled     *bool   `json:"enabled,omitempty"`
	IntervalMs  int64   `json:"interval_ms"`
	WarnPct     float64 `json:"warn_pct"`
	CriticalPct float64 `json:"critical_pct"`
}

type SelfAnchorLogFile struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type SelfAnchorLogSource struct {
	Enabled           *bool               `json:"enabled,omitempty"`
	IntervalMs        int64               `json:"interval_ms"`
	GrowthBytesPerMin int64               `json:"growth_bytes_per_min"`
	MaxFileBytes      int64               `json:"max_file_bytes"`
	LogFiles          []SelfAnchorLogFile `json:"log_files,omitempty"`
}

type SelfAnchorStoreSource struct {
	Enabled            *bool `json:"enabled,omitempty"`
	IntervalMs         int64 `json:"interval_ms"`
	WarnBytes          int64 `json:"warn_bytes"`
	CriticalBytes      int64 `json:"critical_bytes"`
	GrowthBytesPerHour int64 `json:"growth_bytes_per_hour"`
}

func enabledOr(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

func (s SelfAnchorProcessSource) IsEnabled() bool { return enabledOr(s.Enabled, true) }
func (s SelfAnchorPortSource) IsEnabled() bool    { return enabledOr(s.Enabled, true) }
func (s SelfAnchorDiskSource) IsEnabled() bool    { return enabledOr(s.Enabled, true) }
func (s SelfAnchorLogSource) IsEnabled() bool     { return enabledOr(s.Enabled, true) }
func (s SelfAnchorStoreSource) IsEnabled() bool   { return enabledOr(s.Enabled, true) }

func (c *Config) applySelfAnchorDefaults() {
	s := &c.SelfAnchor
	if strings.TrimSpace(s.TouchpointID) == "" {
		s.TouchpointID = "self-anchor"
	}
	if strings.TrimSpace(s.OwnerDept) == "" {
		s.OwnerDept = "it-ops"
	}
	if strings.TrimSpace(s.Scope) == "" {
		s.Scope = "platform-internal"
	}
	if s.ReemitIntervalMs == 0 {
		s.ReemitIntervalMs = 900_000
	}
	if s.ReceiptAnomalyMaxLatencyMs == 0 {
		s.ReceiptAnomalyMaxLatencyMs = 15_000
	}
	p := &s.Sources.Process
	if p.IntervalMs == 0 {
		p.IntervalMs = 10_000
	}
	if p.FailureThreshold == 0 {
		p.FailureThreshold = 3
	}
	if len(p.Processes) == 0 {
		p.Processes = []SelfAnchorProcessSpec{{Name: "temporal", Role: "temporal"}}
	}
	po := &s.Sources.Port
	if po.IntervalMs == 0 {
		po.IntervalMs = 15_000
	}
	if po.TimeoutMs == 0 {
		po.TimeoutMs = 2000
	}
	if po.FailureThreshold == 0 {
		po.FailureThreshold = 3
	}
	d := &s.Sources.Disk
	if d.IntervalMs == 0 {
		d.IntervalMs = 60_000
	}
	if d.WarnPct == 0 {
		d.WarnPct = 80
	}
	if d.CriticalPct == 0 {
		d.CriticalPct = 90
	}
	l := &s.Sources.Log
	if l.IntervalMs == 0 {
		l.IntervalMs = 60_000
	}
	if l.GrowthBytesPerMin == 0 {
		l.GrowthBytesPerMin = 1_048_576
	}
	if l.MaxFileBytes == 0 {
		l.MaxFileBytes = 536_870_912
	}
	if len(l.LogFiles) == 0 && strings.TrimSpace(c.Observability.LogFile) != "" {
		l.LogFiles = []SelfAnchorLogFile{{Name: "observability", Path: c.Observability.LogFile}}
	}
	st := &s.Sources.Store
	if st.IntervalMs == 0 {
		st.IntervalMs = 300_000
	}
	if st.WarnBytes == 0 {
		st.WarnBytes = 1_073_741_824
	}
	if st.CriticalBytes == 0 {
		st.CriticalBytes = 4_294_967_296
	}
	if st.GrowthBytesPerHour == 0 {
		st.GrowthBytesPerHour = 536_870_912
	}
}

func (c *Config) validateSelfAnchor() error {
	s := c.SelfAnchor
	if !s.Enabled {
		return nil
	}
	id := strings.TrimSpace(s.TouchpointID)
	if id == "" {
		return errors.New("config: self_anchor.touchpoint_id is required when enabled")
	}
	if !asciiToken(id, 64) {
		return fmt.Errorf("config: self_anchor.touchpoint_id %q is not a valid identifier", id)
	}
	for _, e := range c.ExpectedTouchpoints {
		if e.TouchpointID == id {
			return fmt.Errorf("config: self_anchor.touchpoint_id %q conflicts with expected_touchpoints", id)
		}
	}
	if s.ReemitIntervalMs <= 0 {
		return errors.New("config: self_anchor.reemit_interval_ms must be > 0")
	}
	if s.ReceiptAnomalyMaxLatencyMs < 0 {
		return errors.New("config: self_anchor.receipt_anomaly_max_latency_ms must be >= 0")
	}
	p := s.Sources.Process
	if p.IsEnabled() {
		if p.IntervalMs <= 0 {
			return errors.New("config: self_anchor.sources.process.interval_ms must be > 0")
		}
		if p.FailureThreshold <= 0 {
			return errors.New("config: self_anchor.sources.process.failure_threshold must be > 0")
		}
		seen := map[string]bool{}
		for i, spec := range p.Processes {
			name := strings.TrimSpace(spec.Name)
			if name == "" || strings.ContainsAny(name, "/\\ \t\r\n") {
				return fmt.Errorf("config: self_anchor.sources.process.processes[%d].name is invalid", i)
			}
			if seen[name] {
				return fmt.Errorf("config: self_anchor.sources.process.processes duplicate %q", name)
			}
			seen[name] = true
		}
	}
	po := s.Sources.Port
	if po.IsEnabled() {
		if po.IntervalMs <= 0 || po.TimeoutMs <= 0 || po.FailureThreshold <= 0 {
			return errors.New("config: self_anchor.sources.port interval/timeout/failure_threshold must be > 0")
		}
		seen := map[string]bool{}
		for i, pr := range po.Probes {
			name := strings.TrimSpace(pr.Name)
			if name == "" || strings.TrimSpace(pr.Address) == "" {
				return fmt.Errorf("config: self_anchor.sources.port.probes[%d] requires name and address", i)
			}
			if seen[name] {
				return fmt.Errorf("config: self_anchor.sources.port.probes duplicate %q", name)
			}
			seen[name] = true
			proto := strings.ToLower(strings.TrimSpace(pr.Protocol))
			if proto != "" && proto != "tcp" && proto != "tls" {
				return fmt.Errorf("config: self_anchor.sources.port.probes[%d].protocol must be tcp or tls", i)
			}
		}
	}
	d := s.Sources.Disk
	if d.IsEnabled() {
		if d.IntervalMs <= 0 {
			return errors.New("config: self_anchor.sources.disk.interval_ms must be > 0")
		}
		if d.WarnPct <= 0 || d.WarnPct >= 100 || d.CriticalPct <= d.WarnPct || d.CriticalPct > 100 {
			return errors.New("config: self_anchor.sources.disk requires 0 < warn_pct < critical_pct <= 100")
		}
	}
	l := s.Sources.Log
	if l.IsEnabled() {
		if l.IntervalMs <= 0 || l.GrowthBytesPerMin <= 0 || l.MaxFileBytes <= 0 {
			return errors.New("config: self_anchor.sources.log interval/growth_bytes_per_min/max_file_bytes must be > 0")
		}
		seen := map[string]bool{}
		for i, f := range l.LogFiles {
			name := strings.TrimSpace(f.Name)
			if name == "" || strings.TrimSpace(f.Path) == "" {
				return fmt.Errorf("config: self_anchor.sources.log.log_files[%d] requires name and path", i)
			}
			if seen[name] {
				return fmt.Errorf("config: self_anchor.sources.log.log_files duplicate %q", name)
			}
			seen[name] = true
		}
	}
	st := s.Sources.Store
	if st.IsEnabled() {
		if st.IntervalMs <= 0 {
			return errors.New("config: self_anchor.sources.store.interval_ms must be > 0")
		}
		if st.WarnBytes <= 0 || st.CriticalBytes <= st.WarnBytes || st.GrowthBytesPerHour <= 0 {
			return errors.New("config: self_anchor.sources.store requires 0 < warn_bytes < critical_bytes and growth_bytes_per_hour > 0")
		}
	}
	return nil
}
