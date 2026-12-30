package touchpoint

import (
	"testing"
	"time"
)

type fakePresence struct {
	digest string
	count  int
	owners []string
	err    error
}

func (f fakePresence) Precheck(string, map[string]any) error { return nil }
func (f fakePresence) PresenceState() (string, int, []string, error) {
	return f.digest, f.count, f.owners, f.err
}

func TestDesktopPresenceSourceDefaultsAndValidation(t *testing.T) {
	s := SourceConfig{Source: "win10-window", Kind: SourceKindDesktopPresence}
	applyDesktopSourceDefaults(&s)
	if s.IntervalMs != DefaultDesktopPresenceIntervalMs {
		t.Fatalf("interval default wrong: %d", s.IntervalMs)
	}
	if err := validateSourceConfig(s); err != nil {
		t.Fatalf("default source must validate: %v", err)
	}
	bad := SourceConfig{Source: "win10-window", Kind: SourceKindDesktopPresence, IntervalMs: -1}
	if err := validateSourceConfig(bad); err == nil {
		t.Fatal("negative interval must be rejected")
	}
}

func TestDesktopPresenceEventBuild(t *testing.T) {
	g := &desktopGate{territory: fakePresence{digest: "sha256:abc", count: 1, owners: []string{"notepad"}}}
	digest, count, owners, err := g.presenceState()
	if err != nil || digest != "sha256:abc" || count != 1 || len(owners) != 1 || owners[0] != "notepad" {
		t.Fatalf("presence state wrong: %s %d %v %v", digest, count, owners, err)
	}
	empty := &desktopGate{territory: &fakeTerritory{}}
	if _, _, _, err := empty.presenceState(); err == nil {
		t.Fatal("territory without presence provider must fail")
	}
	tp := &Touchpoint{cfg: &Config{TouchpointID: "win10-host"}, now: func() time.Time { return time.UnixMilli(1700000100000) }}
	src := SourceConfig{Source: "win10-window", Kind: SourceKindDesktopPresence, SchemaID: "desktop.window.state", SchemaVersion: "1", Sensitivity: "S1", PriorityDefault: "NORMAL"}
	payload := map[string]any{"type": EventTypeDesktopWindowState, "window_count": 1}
	ev := tp.buildOSSourceEvent(src, EventTypeDesktopWindowState, DesktopWindowsEntityID, 0, payload, "dedup-1")
	if ev.TouchpointId != "win10-host" || ev.EventType != EventTypeDesktopWindowState || ev.EntityId != DesktopWindowsEntityID || ev.Source != "win10-window" {
		t.Fatalf("event fields wrong: %+v", ev)
	}
	if ev.OccurredAtMs != 1700000100000 || ev.SchemaId != "desktop.window.state" || ev.Sensitivity != "S1" {
		t.Fatalf("event metadata wrong: %+v", ev)
	}
}
