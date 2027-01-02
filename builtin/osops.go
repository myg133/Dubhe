package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"agentos/osops"
	"agentos/tool"
)

var osopsWriteToolSet = map[string]bool{
	"osops.restart_unit": true,
}

type restartIdemRecord struct {
	Unit      string         `json:"unit"`
	CreatedMs int64          `json:"created_ms"`
	Result    map[string]any `json:"result"`
}

func osopsWriteSelection(cfg GroupConfig) (map[string]bool, error) {
	enabled, err := SelectWriteTools(cfg, tool.SourceNameOSOps, osopsWriteToolSet)
	if err != nil {
		return nil, err
	}
	if !enabled["osops.restart_unit"] {
		return enabled, nil
	}
	if len(cfg.AllowedRestartUnits) == 0 {
		return nil, errors.New("allowed_restart_units is required when osops.restart_unit is enabled")
	}
	seen := map[string]bool{}
	for _, unit := range cfg.AllowedRestartUnits {
		if !osops.ValidUnitName(unit) {
			return nil, fmt.Errorf("invalid allowed_restart_units entry %q", unit)
		}
		if seen[unit] {
			return nil, fmt.Errorf("duplicate allowed_restart_units entry %q", unit)
		}
		seen[unit] = true
	}
	return enabled, nil
}

func validateOSOps(cfg GroupConfig) error {
	_, err := osopsWriteSelection(cfg)
	return err
}

func osopsUnitPolicy(allowed []string) osops.UnitPolicy {
	set := map[string]bool{}
	for _, unit := range allowed {
		set[unit] = true
	}
	return osops.UnitPolicy{Enforce: true, Allowed: set}
}

func buildOSOpsWith(cfg GroupConfig, sys osops.System, now func() time.Time) ([]tool.Entry, error) {
	return buildOSOpsFullWith(cfg, sys, nil, nil, now)
}

func buildOSOpsFullWith(cfg GroupConfig, sys osops.System, runner osops.Runner, kv KV, now func() time.Time) ([]tool.Entry, error) {
	enabled, err := osopsWriteSelection(cfg)
	if err != nil {
		return nil, err
	}
	svc := osops.Service{Sys: sys, Now: now, Units: osopsUnitPolicy(cfg.AllowedUnits)}
	specs := osops.ReadOnlyToolSpecs()
	out := make([]tool.Entry, 0, len(specs)+1)
	for _, spec := range specs {
		name := spec.Name
		out = append(out, tool.Entry{
			Name:        name,
			Source:      tool.Source{Kind: tool.SourceBuiltin, Name: tool.SourceNameOSOps},
			Description: spec.Description,
			InputSchema: schemaJSON(spec.InputSchema),
			SideEffect:  tool.SideEffectReadOnly,
			Sensitivity: "S1",
			Idempotent:  true,
			Rollback:    "none",
			ToolVersion: "",
			Tags:        nil,
			TimeoutMs:   cfg.TimeoutMs,
			Handler: func(ctx context.Context, req tool.Request) (*tool.Result, error) {
				data, err := svc.Invoke(ctx, name, req.Args)
				return jsonResult(data, err), nil
			},
		})
	}
	if enabled["osops.restart_unit"] {
		out = append(out, restartUnitEntry(cfg, sys, runner, kv, now))
	}
	return out, nil
}

func restartUnitEntry(cfg GroupConfig, sys osops.System, runner osops.Runner, kv KV, now func() time.Time) tool.Entry {
	spec := osops.RestartToolSpec()
	schema := cloneSchema(spec.InputSchema)
	props, _ := schema["properties"].(map[string]any)
	unitProp, _ := props["unit"].(map[string]any)
	if unitProp != nil {
		unitProp["enum"] = append([]string(nil), cfg.AllowedRestartUnits...)
		unitProp["description"] = "仅允许 allowed_restart_units 白名单中的单元"
	}
	return tool.Entry{
		Name:        "osops.restart_unit",
		Source:      tool.Source{Kind: tool.SourceBuiltin, Name: tool.SourceNameOSOps},
		Description: "受控重启 systemd 服务；仅接受配置白名单 allowed_restart_units 中的服务，其他单元一律拒绝。可逆写（REVERSIBLE_WRITE，S1），幂等键重复调用返回重放结果，重复重启收敛到 active；必须经审批并提供幂等键。",
		InputSchema: schemaJSON(schema),
		SideEffect:  tool.SideEffectReversibleWrite,
		Sensitivity: "S1",
		Idempotent:  true,
		Rollback:    "none",
		TimeoutMs:   cfg.TimeoutMs,
		Handler: func(ctx context.Context, req tool.Request) (*tool.Result, error) {
			data, err := restartUnitInvoke(ctx, cfg, sys, runner, kv, now, req.Args)
			return jsonResult(data, err), nil
		},
	}
}

func restartUnitAllowed(allowed []string, unit string) bool {
	for _, u := range allowed {
		if u == unit {
			return true
		}
	}
	return false
}

func cloneResultMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in)+1)
	for k, v := range in {
		out[k] = v
	}
	return out
}

func restartIdemReplay(kv KV, key string, unit string, nowMs int64) (map[string]any, error) {
	if kv == nil {
		return nil, errors.New("persistent idempotency store unavailable")
	}
	raw, found := kv.GetKV(key)
	if !found {
		return nil, nil
	}
	var prev restartIdemRecord
	if err := json.Unmarshal([]byte(raw), &prev); err != nil {
		return nil, errors.New("persistent idempotency record is corrupt")
	}
	if nowMs-prev.CreatedMs > osops.RestartIdempotencyTTLMs {
		return nil, nil
	}
	if prev.Unit != unit {
		return nil, errors.New("idempotency_key already used for a different unit")
	}
	replayed := cloneResultMap(prev.Result)
	replayed["replayed"] = true
	return replayed, nil
}

func restartIdemSave(kv KV, key string, unit string, nowMs int64, result map[string]any) error {
	if kv == nil {
		return errors.New("persistent idempotency store unavailable")
	}
	raw, err := json.Marshal(restartIdemRecord{Unit: unit, CreatedMs: nowMs, Result: cloneResultMap(result)})
	if err != nil {
		return errors.New("encode persistent idempotency record failed")
	}
	if err := kv.PutKV(key, string(raw)); err != nil {
		return errors.New("persist idempotency record failed")
	}
	return nil
}

func restartState(ctx context.Context, sys osops.System, unit string) (string, error) {
	if sys == nil {
		return "", errors.New("system reader unavailable")
	}
	detail, err := sys.UnitStatus(ctx, unit)
	if err != nil {
		return "", err
	}
	state := strings.TrimSpace(detail.IsActive)
	if state == "" {
		state = strings.TrimSpace(detail.ActiveState)
	}
	if state == "" {
		state = "unknown"
	}
	return state, nil
}

func restartUnitArgs(cfg GroupConfig, args map[string]any) (string, string, error) {
	unit := osops.ArgString(args, "unit")
	if unit == "" {
		return "", "", errors.New("unit is required")
	}
	if !osops.ValidUnitName(unit) || !restartUnitAllowed(cfg.AllowedRestartUnits, unit) {
		return "", "", fmt.Errorf("rejected: unit %q is not in allowed_restart_units", unit)
	}
	idemKey := osops.ArgString(args, "idempotency_key")
	if idemKey != "" && !osops.ValidIdempotencyKey(idemKey) {
		return "", "", errors.New("idempotency_key must be 1-128 chars of [A-Za-z0-9_.:@-]")
	}
	return unit, idemKey, nil
}

func restartUnitInvoke(ctx context.Context, cfg GroupConfig, sys osops.System, runner osops.Runner, kv KV, now func() time.Time, args map[string]any) (map[string]any, error) {
	unit, idemKey, err := restartUnitArgs(cfg, args)
	if err != nil {
		return nil, err
	}
	if now == nil {
		now = time.Now
	}
	nowMs := now().UnixMilli()
	storeKey := "builtin:osops:restart_unit:idem:" + idemKey
	if idemKey != "" {
		replayed, err := restartIdemReplay(kv, storeKey, unit, nowMs)
		if err != nil {
			return nil, err
		}
		if replayed != nil {
			return replayed, nil
		}
	}
	preState, err := restartState(ctx, sys, unit)
	if err != nil {
		return nil, fmt.Errorf("read unit state before restart: %s", osops.TruncateText(err.Error(), 200))
	}
	if runner == nil {
		runner = osops.ExecRunner
	}
	res := runner(ctx, osops.PathSudo, "-n", osops.PathSystemctl, "restart", unit)
	if res.Failed() {
		return nil, fmt.Errorf("systemctl restart %s failed: %s", unit, osops.TruncateText(res.ErrorText(), 300))
	}
	postState, postErr := restartState(ctx, sys, unit)
	result := map[string]any{
		"unit":         unit,
		"restarted":    true,
		"state_before": preState,
		"state_after":  postState,
		"active":       postErr == nil && postState == "active",
		"idempotent":   true,
		"replayed":     false,
		"whitelist":    "configured",
		"rollback":     "reversible restart; repeated execution converges to active",
	}
	if postErr != nil {
		result["post_status_error"] = osops.TruncateText(postErr.Error(), 200)
		result["state_after"] = "unknown"
	}
	if idemKey != "" {
		if err := restartIdemSave(kv, storeKey, unit, nowMs, result); err != nil {
			return nil, err
		}
	}
	return result, nil
}
