package touchpoint

import (
	"context"
	"fmt"
	"log"

	"agentos/builtin"
	"agentos/shared/sign"
	"agentos/tool"
)

const (
	SourceKindSimcloudInventory              = "simcloud-inventory-poll"
	DefaultSimcloudInventoryIntervalMs int64 = 15000
	EventTypeSimcloudInventoryChanged        = "simcloud.inventory.changed"
	SimcloudInventoryEntityID                = "simcloud-inventory"
)

func applySimcloudSourceDefaults(s *SourceConfig) {
	if s.Kind != SourceKindSimcloudInventory {
		return
	}
	if s.IntervalMs == 0 {
		s.IntervalMs = DefaultSimcloudInventoryIntervalMs
	}
}

func validateSimcloudSource(s SourceConfig) error {
	if s.IntervalMs <= 0 {
		return fmt.Errorf("touchpoint: sources.%s interval_ms must be > 0", s.Source)
	}
	return nil
}

func builtinRuntimeKey(cfg *Config) string {
	if cfg == nil {
		return ""
	}
	return cfg.DataDir
}

func (c *Config) validateSimcloudSourceRequirement() error {
	for _, s := range c.Sources {
		if s.Kind != SourceKindSimcloudInventory {
			continue
		}
		group, ok := c.BuiltinTools[tool.SourceNameSimcloud]
		if !ok || !group.Enabled {
			return fmt.Errorf("touchpoint: sources.%s kind %s requires builtin_tools.simcloud.enabled", s.Source, s.Kind)
		}
	}
	return nil
}

func (t *Touchpoint) pollSimcloudInventorySource(ctx context.Context, src SourceConfig) {
	if ctx.Err() != nil {
		return
	}
	snap, err := builtin.SnapshotInventory(builtinRuntimeKey(t.cfg))
	if err != nil {
		log.Printf("[touchpoint %s] simcloud inventory poll: %v", t.cfg.TouchpointID, err)
		return
	}
	key := "perceiver:" + src.Source + ":inventory_digest"
	prev, _ := t.store.GetKV(key)
	if prev == snap.Digest {
		return
	}
	if err := t.store.PutKV(key, snap.Digest); err != nil {
		log.Printf("[touchpoint %s] simcloud inventory digest persist: %v", t.cfg.TouchpointID, err)
		return
	}
	if prev == "" && snap.InstanceCount == 0 {
		return
	}
	nowMs := t.now().UnixMilli()
	payload := map[string]any{
		"type": EventTypeSimcloudInventoryChanged, "event_type": EventTypeSimcloudInventoryChanged,
		"entity_type": SimcloudInventoryEntityID, "backend": snap.Backend,
		"instance_count": snap.InstanceCount, "running": snap.Running, "terminated": snap.Terminated,
		"inventory_digest": snap.Digest, "instances": snap.Instances,
		"change": "inventory_changed", "observed_at_ms": nowMs,
	}
	dedup := sign.DigestBytes([]byte(fmt.Sprintf("%s|%s|%s|%d", src.Source, EventTypeSimcloudInventoryChanged, snap.Digest, nowMs)))
	ev := t.buildOSSourceEvent(src, EventTypeSimcloudInventoryChanged, SimcloudInventoryEntityID, nowMs, payload, dedup)
	t.appendOSSourceEvent(src, ev)
}
