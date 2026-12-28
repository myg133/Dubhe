package selfanchor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"agentos/core/certmonitor"
	"agentos/core/config"
)

type effectiveProbe struct {
	Name     string
	Address  string
	Protocol string
}

func (a *Anchor) runSources() {
	ctx := a.ctx
	var wg sync.WaitGroup
	start := func(enabled bool, intervalMs int64, fn func()) {
		if !enabled {
			return
		}
		ms := intervalMs
		if ms <= 0 {
			ms = 60_000
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn()
			ticker := time.NewTicker(time.Duration(ms) * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					fn()
				}
			}
		}()
	}
	start(a.sa.Sources.Process.IsEnabled(), a.sa.Sources.Process.IntervalMs, a.pollProcess)
	start(a.sa.Sources.Port.IsEnabled(), a.sa.Sources.Port.IntervalMs, a.pollPort)
	start(a.sa.Sources.Disk.IsEnabled(), a.sa.Sources.Disk.IntervalMs, a.pollDisk)
	start(a.sa.Sources.Log.IsEnabled(), a.sa.Sources.Log.IntervalMs, a.pollLog)
	start(a.sa.Sources.Store.IsEnabled(), a.sa.Sources.Store.IntervalMs, a.pollStore)
	wg.Wait()
}

func (a *Anchor) pollProcess() {
	st := a.currentState("self-process")
	nowMs := a.nowFn().UnixMilli()
	th := a.sa.Sources.Process.FailureThreshold
	if th <= 0 {
		th = 3
	}
	changed := false
	for _, spec := range a.sa.Sources.Process.Processes {
		role := spec.Role
		if role == "" {
			role = spec.Name
		}
		entity := role + ":" + spec.Name
		cur := st[entity]
		if cur == nil {
			cur = &entityState{}
			st[entity] = cur
		}
		alive, pid := a.processProbe(spec.Name)
		if alive {
			wasBad := cur.State == "unavailable"
			cur.Failures = 0
			if wasBad {
				cur.State = "ok"
				cur.Detail = ""
				cur.LastEmitMs = nowMs
				a.emitEvent("self-process", "self.process.recovered", entity, "HIGH", "S1", "recovered", map[string]any{
					"type": "self.process.recovered", "name": spec.Name, "role": role, "state": "recovered",
					"last_seen_ms": nowMs, "consecutive_failures": 0, "pid": pid,
				})
				changed = true
			}
			continue
		}
		cur.Failures++
		if cur.Failures >= th && cur.State != "unavailable" {
			cur.State = "unavailable"
			cur.Detail = "process_missing"
			cur.LastEmitMs = nowMs
			lastSeen := cur.LastEmitMs
			a.emitEvent("self-process", "self.process.unavailable", entity, "HIGH", "S1", "unavailable", map[string]any{
				"type": "self.process.unavailable", "name": spec.Name, "role": role, "state": "unavailable",
				"last_seen_ms": lastSeen, "consecutive_failures": cur.Failures, "reason": "process_not_found",
			})
			changed = true
		} else if cur.State == "unavailable" && a.sa.ReemitIntervalMs > 0 && nowMs-cur.LastEmitMs >= a.sa.ReemitIntervalMs {
			cur.LastEmitMs = nowMs
			a.emitEvent("self-process", "self.process.unavailable", entity, "HIGH", "S1", "unavailable", map[string]any{
				"type": "self.process.unavailable", "name": spec.Name, "role": role, "state": "unavailable",
				"last_seen_ms": cur.LastEmitMs, "consecutive_failures": cur.Failures, "reason": "process_not_found",
			})
			changed = true
		}
	}
	if changed {
		a.saveState("self-process", st)
	}
}

func normalizeProbeAddress(addr string) string {
	host, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return strings.TrimSpace(addr)
	}
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

func (a *Anchor) effectiveProbes() []effectiveProbe {
	if len(a.sa.Sources.Port.Probes) > 0 {
		out := make([]effectiveProbe, 0, len(a.sa.Sources.Port.Probes))
		for _, p := range a.sa.Sources.Port.Probes {
			proto := strings.ToLower(strings.TrimSpace(p.Protocol))
			if proto == "" {
				proto = "tcp"
			}
			out = append(out, effectiveProbe{Name: p.Name, Address: p.Address, Protocol: proto})
		}
		return out
	}
	out := []effectiveProbe{}
	if strings.TrimSpace(a.cfg.GRPCListen) != "" {
		out = append(out, effectiveProbe{Name: "south", Address: a.cfg.GRPCListen, Protocol: "tcp"})
	}
	if strings.TrimSpace(a.cfg.NorthboundListen) != "" {
		out = append(out, effectiveProbe{Name: "north", Address: a.cfg.NorthboundListen, Protocol: "tcp"})
	}
	return out
}

func classifyProbeError(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, context.DeadlineExceeded), strings.Contains(msg, "timeout"), strings.Contains(msg, "i/o timeout"):
		return "timeout"
	case strings.Contains(msg, "refused"):
		return "connect_refused"
	case strings.Contains(msg, "tls"), strings.Contains(msg, "certificate"), strings.Contains(msg, "handshake"):
		return "tls_failed"
	default:
		return "other"
	}
}

func (a *Anchor) pollPort() {
	st := a.currentState("self-port")
	nowMs := a.nowFn().UnixMilli()
	th := a.sa.Sources.Port.FailureThreshold
	if th <= 0 {
		th = 3
	}
	timeout := time.Duration(a.sa.Sources.Port.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	changed := false
	for _, probe := range a.effectiveProbes() {
		entity := "port:" + probe.Name
		cur := st[entity]
		if cur == nil {
			cur = &entityState{}
			st[entity] = cur
		}
		addr := normalizeProbeAddress(probe.Address)
		network := "tcp"
		if probe.Protocol == "tls" {
			network = "tcp-tls"
		}
		start := a.nowFn()
		err := a.probeAddrFn(network, addr, timeout)
		latency := a.nowFn().Sub(start).Milliseconds()
		if latency < 0 {
			latency = 0
		}
		if err == nil {
			wasBad := cur.State == "unhealthy"
			cur.Failures = 0
			if wasBad {
				cur.State = "ok"
				cur.Detail = ""
				cur.LastEmitMs = nowMs
				a.emitEvent("self-port", "self.port.recovered", entity, "HIGH", "S1", "recovered", map[string]any{
					"type": "self.port.recovered", "name": probe.Name, "address": addr, "protocol": probe.Protocol,
					"ok": true, "latency_ms": latency, "consecutive_failures": 0, "error_class": "",
				})
				changed = true
			}
			continue
		}
		cur.Failures++
		errClass := classifyProbeError(err)
		if cur.Failures >= th && cur.State != "unhealthy" {
			cur.State = "unhealthy"
			cur.Detail = errClass
			cur.LastEmitMs = nowMs
			a.emitEvent("self-port", "self.port.unhealthy", entity, "HIGH", "S1", "unhealthy", map[string]any{
				"type": "self.port.unhealthy", "name": probe.Name, "address": addr, "protocol": probe.Protocol,
				"ok": false, "latency_ms": latency, "consecutive_failures": cur.Failures, "error_class": errClass,
			})
			changed = true
		} else if cur.State == "unhealthy" && a.sa.ReemitIntervalMs > 0 && nowMs-cur.LastEmitMs >= a.sa.ReemitIntervalMs {
			cur.LastEmitMs = nowMs
			a.emitEvent("self-port", "self.port.unhealthy", entity, "HIGH", "S1", "unhealthy", map[string]any{
				"type": "self.port.unhealthy", "name": probe.Name, "address": addr, "protocol": probe.Protocol,
				"ok": false, "latency_ms": latency, "consecutive_failures": cur.Failures, "error_class": errClass,
			})
			changed = true
		}
	}
	if changed {
		a.saveState("self-port", st)
	}
}

func (a *Anchor) pollDisk() {
	st := a.currentState("self-disk")
	nowMs := a.nowFn().UnixMilli()
	d := a.diskStats()
	level, _ := d["level"].(string)
	entity := "disk:data_dir"
	cur := st[entity]
	if cur == nil {
		cur = &entityState{}
		st[entity] = cur
	}
	emitBody := func(evType, evLevel string) map[string]any {
		return map[string]any{
			"type": evType, "volume": "data_dir", "path_alias": "data_dir",
			"total_bytes": d["total_bytes"], "used_bytes": d["used_bytes"], "free_bytes": d["free_bytes"],
			"used_pct": d["used_pct"], "level": evLevel, "warn_pct": a.sa.Sources.Disk.WarnPct,
			"critical_pct": a.sa.Sources.Disk.CriticalPct,
		}
	}
	changed := false
	if level == "ok" || level == "" {
		if cur.State == "warn" || cur.State == "critical" {
			cur.State = "ok"
			cur.Detail = ""
			cur.LastEmitMs = nowMs
			a.emitEvent("self-disk", "self.disk.recovered", entity, "NORMAL", "S1", "recovered", emitBody("self.disk.recovered", "recovered"))
			changed = true
		} else if cur.State == "" {
			cur.State = "ok"
			changed = true
		}
	} else {
		need := cur.State != level
		if !need && a.sa.ReemitIntervalMs > 0 && nowMs-cur.LastEmitMs >= a.sa.ReemitIntervalMs {
			need = true
		}
		if need {
			prio := "NORMAL"
			if level == "critical" {
				prio = "HIGH"
			}
			cur.State = level
			cur.Detail = level
			cur.LastEmitMs = nowMs
			a.emitEvent("self-disk", "self.disk.watermark", entity, prio, "S1", level, emitBody("self.disk.watermark", level))
			changed = true
		}
	}
	if changed {
		a.saveState("self-disk", st)
	}
}

func (a *Anchor) pollLog() {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	st := a.currentState("self-log")
	nowMs := a.nowFn().UnixMilli()
	changed := false
	for _, lf := range a.sa.Sources.Log.LogFiles {
		entity := "log:" + lf.Name
		cur := st[entity]
		if cur == nil {
			cur = &entityState{}
			st[entity] = cur
		}
		info, err := os.Stat(lf.Path)
		if err != nil || info.IsDir() {
			a.lastLog[lf.Name] = logSample{Exists: false, AtMs: nowMs}
			continue
		}
		size := info.Size()
		prev, hasPrev := a.lastLog[lf.Name]
		growthPerMin := float64(0)
		if hasPrev && prev.Exists && nowMs > prev.AtMs {
			growthPerMin = float64(size-prev.Size) * 60000.0 / float64(nowMs-prev.AtMs)
			if growthPerMin < 0 {
				growthPerMin = 0
			}
		}
		a.lastLog[lf.Name] = logSample{Size: size, AtMs: nowMs, Exists: true}
		if hasPrev && prev.Exists {
			prevWindows := cur.ExceededWindows
			if growthPerMin >= float64(a.sa.Sources.Log.GrowthBytesPerMin) {
				cur.ExceededWindows++
			} else {
				cur.ExceededWindows = 0
			}
			if cur.ExceededWindows != prevWindows {
				changed = true
			}
		}
		anomaly := size >= a.sa.Sources.Log.MaxFileBytes || cur.ExceededWindows >= 2
		if anomaly {
			if cur.State != "anomaly" || (a.sa.ReemitIntervalMs > 0 && nowMs-cur.LastEmitMs >= a.sa.ReemitIntervalMs) {
				cur.State = "anomaly"
				cur.Detail = "log_growth"
				cur.LastEmitMs = nowMs
				a.emitEvent("self-log", "self.log.growth_anomaly", entity, "NORMAL", "S1", "anomaly", map[string]any{
					"type": "self.log.growth_anomaly", "name": lf.Name, "size_bytes": size,
					"growth_bytes_per_min": int64(growthPerMin), "window_ms": a.sa.Sources.Log.IntervalMs,
					"threshold_bytes_per_min": a.sa.Sources.Log.GrowthBytesPerMin, "exceeded_windows": cur.ExceededWindows,
				})
				changed = true
			}
		} else if cur.State == "anomaly" {
			cur.State = "ok"
			cur.Detail = ""
			cur.LastEmitMs = nowMs
			a.emitEvent("self-log", "self.log.growth_recovered", entity, "NORMAL", "S1", "recovered", map[string]any{
				"type": "self.log.growth_recovered", "name": lf.Name, "size_bytes": size,
				"growth_bytes_per_min": int64(growthPerMin), "window_ms": a.sa.Sources.Log.IntervalMs,
				"threshold_bytes_per_min": a.sa.Sources.Log.GrowthBytesPerMin, "exceeded_windows": cur.ExceededWindows,
			})
			changed = true
		}
	}
	if changed {
		a.saveState("self-log", st)
	}
}

func (a *Anchor) pollStore() {
	st := a.currentState("self-store")
	nowMs := a.nowFn().UnixMilli()
	entity := "store:core"
	cur := st[entity]
	if cur == nil {
		cur = &entityState{}
		st[entity] = cur
	}
	driver := strings.ToLower(strings.TrimSpace(a.cfg.Storage.Driver))
	if driver == "" {
		driver = "bbolt"
	}
	reachable := a.storeReachable()
	changed := false
	if !reachable {
		if cur.State != "unavailable" || (a.sa.ReemitIntervalMs > 0 && nowMs-cur.LastEmitMs >= a.sa.ReemitIntervalMs) {
			cur.State = "unavailable"
			cur.Detail = "store_unreachable"
			cur.LastEmitMs = nowMs
			a.emitEvent("self-store", "self.store.unavailable", entity, "HIGH", "S1", "unavailable", map[string]any{
				"type": "self.store.unavailable", "name": "core", "driver": driver, "reachable": false,
				"db_bytes": 0, "growth_bytes_per_hour": 0, "level": "unavailable",
			})
			changed = true
		}
		if changed {
			a.saveState("self-store", st)
		}
		return
	}
	var dbBytes int64
	if a.st != nil && a.st.Path() != "" {
		if info, err := os.Stat(a.st.Path()); err == nil && !info.IsDir() {
			dbBytes = info.Size()
		}
	}
	growthPerHour := int64(0)
	if cur.LastSampleMs > 0 && nowMs > cur.LastSampleMs {
		growthPerHour = (dbBytes - cur.LastSize) * 3600000 / (nowMs - cur.LastSampleMs)
		if growthPerHour < 0 {
			growthPerHour = 0
		}
	}
	cur.LastSize = dbBytes
	cur.LastSampleMs = nowMs
	level := "ok"
	if dbBytes >= a.sa.Sources.Store.CriticalBytes {
		level = "critical"
	} else if dbBytes >= a.sa.Sources.Store.WarnBytes || growthPerHour >= a.sa.Sources.Store.GrowthBytesPerHour {
		level = "warn"
	}
	body := map[string]any{
		"name": "core", "driver": driver, "reachable": true, "db_bytes": dbBytes,
		"growth_bytes_per_hour": growthPerHour, "warn_bytes": a.sa.Sources.Store.WarnBytes,
		"critical_bytes": a.sa.Sources.Store.CriticalBytes,
	}
	if level == "ok" {
		if cur.State == "warn" || cur.State == "critical" || cur.State == "unavailable" {
			cur.State = "ok"
			cur.Detail = ""
			cur.LastEmitMs = nowMs
			body["type"] = "self.store.recovered"
			body["level"] = "recovered"
			a.emitEvent("self-store", "self.store.recovered", entity, "NORMAL", "S1", "recovered", body)
			changed = true
		} else if cur.State == "" {
			cur.State = "ok"
			changed = true
		}
	} else {
		need := cur.State != level || (a.sa.ReemitIntervalMs > 0 && nowMs-cur.LastEmitMs >= a.sa.ReemitIntervalMs)
		if need {
			prio := "NORMAL"
			if level == "critical" {
				prio = "HIGH"
			}
			cur.State = level
			cur.Detail = level
			cur.LastEmitMs = nowMs
			body["type"] = "self.store.pressure"
			body["level"] = level
			a.emitEvent("self-store", "self.store.pressure", entity, prio, "S1", level, body)
			changed = true
		}
	}
	if changed {
		a.saveState("self-store", st)
	}
}

func (a *Anchor) OnCertReport(rep certmonitor.Report) {
	st := a.currentState("self-cert")
	nowMs := a.nowFn().UnixMilli()
	changed := false
	for _, cs := range rep.Certs {
		entity := "cert:" + cs.Name
		cur := st[entity]
		if cur == nil {
			cur = &entityState{}
			st[entity] = cur
		}
		if cs.Status == "ok" {
			if cur.State != "" && cur.State != "ok" {
				cur.State = "ok"
				cur.Detail = ""
				cur.LastEmitMs = nowMs
				a.emitEvent("self-cert", "self.cert.recovered", entity, "NORMAL", "S1", "recovered", map[string]any{
					"type": "self.cert.recovered", "name": cs.Name, "role": cs.Role, "state": "recovered",
					"days_left": cs.DaysRemaining, "warn_days": rep.WarnDays, "not_after_ms": cs.NotAfterMs,
				})
				changed = true
			} else if cur.State == "" {
				cur.State = "ok"
				changed = true
			}
			continue
		}
		state := "warning"
		switch cs.Status {
		case "expired":
			state = "expired"
		case "error":
			state = "unreadable"
		default:
			if rep.WarnDays > 0 && cs.DaysRemaining <= float64(rep.WarnDays)/3 {
				state = "critical"
			}
		}
		need := cur.State != state || (a.sa.ReemitIntervalMs > 0 && nowMs-cur.LastEmitMs >= a.sa.ReemitIntervalMs)
		if need {
			cur.State = state
			cur.Detail = state
			cur.LastEmitMs = nowMs
			a.emitEvent("self-cert", "self.cert.expiring", entity, certPriority(state), "S1", state, map[string]any{
				"type": "self.cert.expiring", "name": cs.Name, "role": cs.Role, "state": state,
				"days_left": cs.DaysRemaining, "warn_days": rep.WarnDays, "not_after_ms": cs.NotAfterMs,
			})
			changed = true
		}
	}
	if changed {
		a.saveState("self-cert", st)
	}
}

func effectiveProbeLabel(p config.SelfAnchorPortProbe) string {
	if strings.TrimSpace(p.Protocol) == "" {
		return "tcp"
	}
	return strings.ToLower(strings.TrimSpace(p.Protocol))
}

func fmtProbeErr(err error) string {
	if err == nil {
		return ""
	}
	return fmt.Sprintf("%v", err)
}
