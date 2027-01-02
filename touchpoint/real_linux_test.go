package touchpoint

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/osops"
)

func requireRealSystemTouchpoint(t *testing.T) {
	t.Helper()
	if os.Getenv("AGENTOS_REAL_HOST") != "1" {
		t.Skip("real host test disabled; set AGENTOS_REAL_HOST=1")
	}
	if _, err := os.Stat("/run/dbus/system_bus_socket"); err != nil {
		t.Skip("system bus socket unavailable")
	}
}

func newRealTouchpoint(t *testing.T) *Touchpoint {
	t.Helper()
	cfg := &Config{
		TouchpointID: "tp-real", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:7443", DataDir: t.TempDir(), MCPServerURL: "http://127.0.0.1:9/mcp",
		Sources:           []SourceConfig{{Source: "alerting", Kind: "none"}},
		Transport:         TransportConfig{Mode: "dev_plaintext"},
		EventLogMaxEvents: 100, MaxUnackedQueue: 100,
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate real test config: %v", err)
	}
	st, err := OpenStore(filepath.Join(cfg.DataDir, "touchpoint.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	tp := &Touchpoint{cfg: cfg, store: st, now: time.Now, osSystem: osops.DefaultSystem()}
	tp.ch.init()
	if tp.osSystem == nil {
		t.Fatal("real os system reader unavailable")
	}
	return tp
}

func commandPath(name string) string {
	for _, p := range []string{"/usr/bin/" + name, "/usr/sbin/" + name, "/bin/" + name} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	p, _ := exec.LookPath(name)
	return p
}

func runHostCommand(t *testing.T, name string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, commandPath(name), args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v failed: %v: %s", name, args, err, out)
	}
}

func ignoreHostCommand(name string, args ...string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, commandPath(name), args...).Run()
}

func waitUntil(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

func unitActiveState(unit string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, commandPath("systemctl"), "is-active", unit).CombinedOutput()
	if err != nil {
		return strings.TrimSpace(string(out))
	}
	return strings.TrimSpace(string(out))
}

func unitFailed(unit string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, commandPath("systemctl"), "is-failed", "--quiet", unit).Run() == nil
}

func TestRealHostSystemdFailedPerceiver(t *testing.T) {
	requireRealSystemTouchpoint(t)
	tp := newRealTouchpoint(t)
	unit := fmt.Sprintf("agentos-k2-fail-%d.service", os.Getpid())
	t.Cleanup(func() {
		ignoreHostCommand("systemctl", "stop", unit)
		ignoreHostCommand("systemctl", "reset-failed", unit)
	})
	runHostCommand(t, "systemd-run", "--quiet", "--unit="+unit, "/bin/false")
	if !waitUntil(5*time.Second, func() bool { return unitFailed(unit) }) {
		t.Fatalf("transient unit %s did not enter failed state", unit)
	}
	src := SourceConfig{
		Source: "real-systemd", Kind: SourceKindSystemdFailed, SchemaID: "os.unit.failed", SchemaVersion: "1",
		PriorityDefault: "HIGH", Sensitivity: "S1", IntervalMs: 15000, Units: []string{unit},
	}
	tp.pollSystemdFailedSource(context.Background(), src)
	events, err := tp.store.UnackedEvents()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range events {
		if ev.EntityId != unit {
			continue
		}
		var payload map[string]any
		if json.Unmarshal(ev.Payload, &payload) != nil {
			continue
		}
		if payload["reason"] == "systemd_failed" {
			found = true
		}
	}
	if !found {
		t.Fatalf("real systemd-failed perceiver produced no event for %s (events=%d)", unit, len(events))
	}
}

func TestRealHostJournalUnitPerceiver(t *testing.T) {
	requireRealSystemTouchpoint(t)
	tp := newRealTouchpoint(t)
	unit := fmt.Sprintf("agentos-k2-journal-%d.service", os.Getpid())
	t.Cleanup(func() {
		ignoreHostCommand("systemctl", "stop", unit)
		ignoreHostCommand("systemctl", "reset-failed", unit)
	})
	runHostCommand(t, "systemd-run", "--quiet", "--unit="+unit, "--description="+unit, "/bin/sleep", "30")
	if !waitUntil(5*time.Second, func() bool { return unitActiveState(unit) == "active" }) {
		t.Fatalf("transient unit %s did not become active", unit)
	}
	src := SourceConfig{
		Source: "real-journal", Kind: SourceKindJournalUnit, SchemaID: "os.service.abnormal_restart", SchemaVersion: "1",
		PriorityDefault: "NORMAL", Sensitivity: "S1", IntervalMs: 15000, Units: []string{unit},
	}
	cursorKey := "perceiver:" + src.Source + ":journal_cursor"
	seeded := waitUntil(5*time.Second, func() bool {
		tp.pollJournalUnitSource(context.Background(), src)
		cur, ok := tp.store.GetKV(cursorKey)
		return ok && cur != ""
	})
	if !seeded {
		t.Fatalf("real journal perceiver never seeded cursor for %s", unit)
	}
	runHostCommand(t, "systemctl", "stop", unit)
	found := waitUntil(5*time.Second, func() bool {
		tp.pollJournalUnitSource(context.Background(), src)
		events, err := tp.store.UnackedEvents()
		if err != nil {
			return false
		}
		for _, ev := range events {
			if ev.EntityId != unit {
				continue
			}
			var payload map[string]any
			if json.Unmarshal(ev.Payload, &payload) != nil {
				continue
			}
			if payload["reason"] == "unexpected_stop" {
				return true
			}
		}
		return false
	})
	if !found {
		events, _ := tp.store.UnackedEvents()
		t.Fatalf("real journal-unit perceiver produced no unexpected_stop event for %s (events=%d)", unit, len(events))
	}
}
