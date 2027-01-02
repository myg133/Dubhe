package builtin

import (
	"context"
	"encoding/json"
	"time"

	"agentos/armops"
	"agentos/tool"
)

func validateArmOps(cfg GroupConfig) error {
	if err := readOnlyConfigError(cfg); err != nil {
		return err
	}
	if _, err := armops.ResolveLogSpecs(cfg.AllowedLogs); err != nil {
		return err
	}
	if _, err := armops.ResolveUnitSpecs(cfg.AllowedServices); err != nil {
		return err
	}
	return nil
}

func cloneSchema(schema map[string]any) map[string]any {
	raw, err := json.Marshal(schema)
	if err != nil {
		return map[string]any{"type": "object"}
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]any{"type": "object"}
	}
	return out
}

func adaptArmSchema(spec armops.ToolSpec, logNames, unitNames []string) armops.ToolSpec {
	spec.InputSchema = cloneSchema(spec.InputSchema)
	props, _ := spec.InputSchema["properties"].(map[string]any)
	nameProp, _ := props["name"].(map[string]any)
	if nameProp == nil {
		return spec
	}
	switch spec.Name {
	case "armops.service_status":
		nameProp["enum"] = append([]string(nil), unitNames...)
	case "armops.log_tail":
		nameProp["enum"] = append([]string(nil), logNames...)
	}
	return spec
}

func buildArmOpsWith(cfg GroupConfig, fs armops.FS, statfs armops.StatFSFunc, now func() time.Time) ([]tool.Entry, error) {
	if err := validateArmOps(cfg); err != nil {
		return nil, err
	}
	logSpecs, _ := armops.ResolveLogSpecs(cfg.AllowedLogs)
	unitSpecs, _ := armops.ResolveUnitSpecs(cfg.AllowedServices)
	rt := armops.Runtime{
		FS: fs,
		CollectDisk: func(mount string) (armops.DiskStatus, error) {
			return armops.CollectDiskStatfs(fs, statfs, mount)
		},
		Now:   now,
		Logs:  logSpecs,
		Units: unitSpecs,
	}
	logNames := make([]string, 0, len(logSpecs))
	for _, s := range logSpecs {
		logNames = append(logNames, s.Name)
	}
	unitNames := make([]string, 0, len(unitSpecs))
	for _, s := range unitSpecs {
		unitNames = append(unitNames, s.Name)
	}
	specs := armops.ToolSpecs()
	out := make([]tool.Entry, 0, len(specs))
	for _, baseSpec := range specs {
		spec := adaptArmSchema(baseSpec, logNames, unitNames)
		name := spec.Name
		out = append(out, tool.Entry{
			Name:        name,
			Source:      tool.Source{Kind: tool.SourceBuiltin, Name: tool.SourceNameArmOps},
			Description: spec.Description,
			InputSchema: schemaJSON(spec.InputSchema),
			SideEffect:  tool.SideEffectReadOnly,
			Sensitivity: "S1",
			Idempotent:  true,
			Rollback:    "none",
			TimeoutMs:   cfg.TimeoutMs,
			Handler: func(ctx context.Context, req tool.Request) (*tool.Result, error) {
				data, err := rt.Invoke(name, req.Args)
				return jsonResult(data, err), nil
			},
		})
	}
	return out, nil
}
