package touchpoint

import (
	"context"
	"errors"
	"fmt"

	"agentos/shared/sign"
)

const (
	SourceKindDesktopPresence              = "desktop-window-poll"
	DefaultDesktopPresenceIntervalMs int64 = 15000
	EventTypeDesktopWindowState            = "desktop.window.state"
	DesktopWindowsEntityID                 = "desktop-windows"
)

var errDesktopPresenceUnavailable = errors.New("desktop presence unavailable")

func applyDesktopSourceDefaults(s *SourceConfig) {
	if s.Kind != SourceKindDesktopPresence {
		return
	}
	if s.IntervalMs == 0 {
		s.IntervalMs = DefaultDesktopPresenceIntervalMs
	}
}

func validateDesktopSource(s SourceConfig) error {
	if s.IntervalMs <= 0 {
		return fmt.Errorf("touchpoint: sources.%s interval_ms must be > 0", s.Source)
	}
	return nil
}

func (g *desktopGate) presenceState() (string, int, []string, error) {
	if g == nil || g.territory == nil {
		return "", 0, nil, errDesktopPresenceUnavailable
	}
	p, ok := g.territory.(interface {
		PresenceState() (string, int, []string, error)
	})
	if !ok {
		return "", 0, nil, errDesktopPresenceUnavailable
	}
	return p.PresenceState()
}

func (t *Touchpoint) pollDesktopPresenceSource(ctx context.Context, src SourceConfig) {
	if t.desktopGate == nil || ctx.Err() != nil {
		return
	}
	digest, count, owners, err := t.desktopGate.presenceState()
	if err != nil {
		return
	}
	key := "perceiver:" + src.Source + ":state"
	prev, _ := t.store.GetKV(key)
	if prev == digest {
		return
	}
	_ = t.store.PutKV(key, digest)
	if prev == "" && count == 0 {
		return
	}
	nowMs := t.now().UnixMilli()
	payload := map[string]any{
		"type": EventTypeDesktopWindowState, "event_type": EventTypeDesktopWindowState,
		"entity_type": DesktopWindowsEntityID, "window_count": count, "state_digest": digest,
		"owner_ids": owners, "change": "windows_changed", "observed_at_ms": nowMs,
	}
	dedup := sign.DigestBytes([]byte(fmt.Sprintf("%s|%s|%s|%d", src.Source, EventTypeDesktopWindowState, digest, nowMs)))
	ev := t.buildOSSourceEvent(src, EventTypeDesktopWindowState, DesktopWindowsEntityID, nowMs, payload, dedup)
	t.appendOSSourceEvent(src, ev)
}
