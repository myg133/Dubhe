package builtin

import (
	"context"
	"errors"

	"agentos/desktop"
	"agentos/tool"
)

var desktopWriteToolSet = map[string]bool{
	"desktop.mouse_click": true,
	"desktop.type_text":   true,
}

func validateDesktop(cfg GroupConfig) error {
	_, err := SelectWriteTools(cfg, tool.SourceNameDesktop, desktopWriteToolSet)
	return err
}

func registerDesktop() {
	_ = Register(tool.SourceNameDesktop, validateDesktop, buildDesktopRegistered)
}

func buildDesktopRegistered(cfg GroupConfig) ([]tool.Entry, error) {
	if cfg.DesktopService != nil {
		return buildDesktopWith(cfg, cfg.DesktopService)
	}
	if !cfg.Desktop.Enabled {
		return nil, errors.New("desktop.enabled is required")
	}
	svc, err := desktop.NewService(cfg.Desktop, desktop.Options{})
	if err != nil {
		return nil, err
	}
	return buildDesktopWith(cfg, svc)
}

func buildDesktopWith(cfg GroupConfig, svc *desktop.Service) ([]tool.Entry, error) {
	enabled, err := SelectWriteTools(cfg, tool.SourceNameDesktop, desktopWriteToolSet)
	if err != nil {
		return nil, err
	}
	if svc == nil {
		return nil, errors.New("desktop service unavailable")
	}
	specs := desktop.ToolSpecs()
	out := make([]tool.Entry, 0, len(specs))
	for _, spec := range specs {
		isWrite := desktop.IsWriteTool(spec.Name)
		if isWrite && !enabled[spec.Name] {
			continue
		}
		name := spec.Name
		sideEffect := tool.SideEffectReadOnly
		sensitivity := "S1"
		idempotent := true
		if isWrite {
			sideEffect = tool.SideEffectReversibleWrite
			sensitivity = "S2"
			idempotent = false
		}
		out = append(out, tool.Entry{
			Name:        name,
			Source:      tool.Source{Kind: tool.SourceBuiltin, Name: tool.SourceNameDesktop},
			Description: spec.Description,
			InputSchema: schemaJSON(spec.InputSchema),
			SideEffect:  sideEffect,
			Sensitivity: sensitivity,
			Idempotent:  idempotent,
			Rollback:    "none",
			TimeoutMs:   cfg.TimeoutMs,
			Handler: func(ctx context.Context, req tool.Request) (*tool.Result, error) {
				return desktopInvoke(svc, name, req.Args), nil
			},
		})
	}
	return out, nil
}

func desktopInvoke(svc *desktop.Service, name string, args map[string]any) *tool.Result {
	switch name {
	case "desktop.window_list":
		out, err := svc.WindowList(args)
		return ResultFromJSONValue(out, err)
	case "desktop.process_list":
		out, err := svc.ProcessList(args)
		return ResultFromJSONValue(out, err)
	case "desktop.screenshot":
		out, err := svc.Screenshot(args)
		return ResultFromJSONValue(out, err)
	case "desktop.mouse_click":
		out, err := svc.MouseClick(args)
		return ResultFromJSONValue(out, err)
	case "desktop.type_text":
		out, err := svc.TypeText(args)
		return ResultFromJSONValue(out, err)
	default:
		return ResultFromJSONValue(nil, errors.New("unknown desktop tool"))
	}
}
