package simcloudgroup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"

	"agentos/builtin"
	"agentos/simcloud"
	"agentos/tool"
)

var simcloudWriteToolSet = map[string]bool{
	"simcloud.instance_create":    true,
	"simcloud.instance_terminate": true,
}

var (
	cloudMu sync.Mutex
	clouds  = map[string]*simcloud.Cloud{}
)

func init() {
	_ = builtin.Register(tool.SourceNameSimcloud, validate, build)
}

func validate(cfg builtin.GroupConfig) error {
	if _, err := builtin.SelectWriteTools(cfg, tool.SourceNameSimcloud, simcloudWriteToolSet); err != nil {
		return err
	}
	if cfg.Enabled && cfg.StateFile != "" {
		if _, err := simcloud.New(cfg.StateFile); err != nil {
			return err
		}
	}
	return nil
}

func cloudCacheKey(cfg builtin.GroupConfig) string {
	if cfg.RuntimeKey != "" {
		return cfg.RuntimeKey
	}
	if cfg.StateFile != "" {
		return "state:" + cfg.StateFile
	}
	return ""
}

func cloudFor(cfg builtin.GroupConfig) (*simcloud.Cloud, error) {
	key := cloudCacheKey(cfg)
	if key == "" {
		return simcloud.New(cfg.StateFile)
	}
	cloudMu.Lock()
	defer cloudMu.Unlock()
	if existing, ok := clouds[key]; ok && existing.StatePath() == cfg.StateFile {
		return existing, nil
	}
	cloud, err := simcloud.New(cfg.StateFile)
	if err != nil {
		return nil, err
	}
	clouds[key] = cloud
	return cloud, nil
}

func inventorySnapshot(cloud *simcloud.Cloud) (builtin.InventorySnapshot, error) {
	if cloud == nil {
		return builtin.InventorySnapshot{}, errors.New("simcloud cloud unavailable")
	}
	list, err := cloud.List("")
	if err != nil {
		return builtin.InventorySnapshot{}, err
	}
	snap := builtin.InventorySnapshot{
		Backend: cloud.Backend(), StatePath: cloud.StatePath(), Instances: make([]builtin.InventoryInstance, 0, len(list)),
	}
	for _, inst := range list {
		snap.Instances = append(snap.Instances, builtin.InventoryInstance{
			ID: inst.ID, Status: inst.Status, CPU: inst.CPU, MemoryGB: inst.MemoryGB,
			Environment: inst.Environment, CreatedAtMs: inst.CreatedAtMs, TerminatedAtMs: inst.TerminatedAtMs,
		})
		if inst.Status == simcloud.StatusRunning {
			snap.Running++
		}
		if inst.Status == simcloud.StatusTerminated {
			snap.Terminated++
		}
	}
	snap.InstanceCount = len(snap.Instances)
	raw, err := json.Marshal(snap.Instances)
	if err != nil {
		return builtin.InventorySnapshot{}, errors.New("encode simcloud inventory failed")
	}
	sum := sha256.Sum256(raw)
	snap.Digest = "sha256:" + hex.EncodeToString(sum[:])
	return snap, nil
}

func registerInventory(cfg builtin.GroupConfig, cloud *simcloud.Cloud) {
	builtin.RegisterInventoryProvider(cfg.RuntimeKey, func() (builtin.InventorySnapshot, error) {
		return inventorySnapshot(cloud)
	})
}

func build(cfg builtin.GroupConfig) ([]tool.Entry, error) {
	enabled, err := builtin.SelectWriteTools(cfg, tool.SourceNameSimcloud, simcloudWriteToolSet)
	if err != nil {
		return nil, err
	}
	cloud, err := cloudFor(cfg)
	if err != nil {
		return nil, err
	}
	registerInventory(cfg, cloud)
	return buildWith(cfg, cloud, enabled)
}

func toolMeta(name string) (string, string, bool) {
	switch name {
	case "simcloud.instance_create":
		return tool.SideEffectReversibleWrite, "S1", true
	case "simcloud.instance_terminate":
		return tool.SideEffectIrreversibleWrite, "S2", true
	default:
		return tool.SideEffectReadOnly, "S0", true
	}
}

func buildWith(cfg builtin.GroupConfig, cloud *simcloud.Cloud, enabled map[string]bool) ([]tool.Entry, error) {
	specs := simcloud.ToolSpecs()
	out := make([]tool.Entry, 0, len(specs))
	for _, spec := range specs {
		if simcloud.IsWriteTool(spec.Name) && !enabled[spec.Name] {
			continue
		}
		name := spec.Name
		sideEffect, sensitivity, idem := toolMeta(name)
		out = append(out, tool.Entry{
			Name:        name,
			Source:      tool.Source{Kind: tool.SourceBuiltin, Name: tool.SourceNameSimcloud},
			Description: spec.Description,
			InputSchema: schemaJSON(spec.InputSchema),
			SideEffect:  sideEffect,
			Sensitivity: sensitivity,
			Idempotent:  idem,
			Rollback:    "none",
			TimeoutMs:   cfg.TimeoutMs,
			Handler: func(ctx context.Context, req tool.Request) (*tool.Result, error) {
				data, err := cloud.InvokeAction(name, req.Args)
				return builtin.ResultFromJSONValue(data, err), nil
			},
		})
	}
	return out, nil
}

func schemaJSON(schema map[string]any) string {
	raw, err := json.Marshal(schema)
	if err != nil {
		return `{"type":"object"}`
	}
	return string(raw)
}
