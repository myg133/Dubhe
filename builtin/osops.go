package builtin

import (
	"context"
	"time"

	"agentos/osops"
	"agentos/tool"
)

func validateOSOps(cfg GroupConfig) error {
	return readOnlyConfigError(cfg)
}

func osopsUnitPolicy(allowed []string) osops.UnitPolicy {
	set := map[string]bool{}
	for _, unit := range allowed {
		set[unit] = true
	}
	return osops.UnitPolicy{Enforce: true, Allowed: set}
}

func buildOSOpsWith(cfg GroupConfig, sys osops.System, now func() time.Time) ([]tool.Entry, error) {
	if err := validateOSOps(cfg); err != nil {
		return nil, err
	}
	svc := osops.Service{Sys: sys, Now: now, Units: osopsUnitPolicy(cfg.AllowedUnits)}
	specs := osops.ReadOnlyToolSpecs()
	out := make([]tool.Entry, 0, len(specs))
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
	return out, nil
}
