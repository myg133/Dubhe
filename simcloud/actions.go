package simcloud

import (
	"encoding/json"
	"errors"
	"strings"
)

func ArgString(m map[string]any, key string) string {
	if v, ok := m[key]; ok {
		if s, ok := v.(string); ok {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func ArgInt(m map[string]any, key string) (int, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		if n != float64(int(n)) {
			return 0, false
		}
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, false
		}
		return int(i), true
	}
	return 0, false
}

func (c *Cloud) InvokeAction(toolName string, args map[string]any) (map[string]any, error) {
	if args == nil {
		args = map[string]any{}
	}
	switch toolName {
	case "simcloud.instance_create":
		return c.CreateAction(args)
	case "simcloud.instance_list":
		return c.ListAction(args)
	case "simcloud.instance_terminate":
		return c.TerminateAction(args)
	default:
		return nil, errors.New("unknown tool: " + toolName)
	}
}

func (c *Cloud) CreateAction(args map[string]any) (map[string]any, error) {
	if c == nil {
		return nil, errors.New("simcloud: cloud unavailable")
	}
	cpu, ok := ArgInt(args, "cpu")
	if !ok {
		return nil, errors.New("cpu is required and must be an integer")
	}
	memoryGB, ok := ArgInt(args, "memory_gb")
	if !ok {
		return nil, errors.New("memory_gb is required and must be an integer")
	}
	inst, err := c.Create(Spec{
		CPU: cpu, MemoryGB: memoryGB,
		Purpose: ArgString(args, "purpose"), Environment: ArgString(args, "environment"),
	}, ArgString(args, "actor"))
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"simulated": true,
		"backend":   c.Backend(),
		"operation": "instance.create",
		"instance":  inst,
		"evidence": map[string]any{
			"operation": "instance.create", "instance_id": inst.ID, "status": inst.Status,
			"spec": map[string]any{
				"cpu": inst.CPU, "memory_gb": inst.MemoryGB, "purpose": inst.Purpose, "environment": inst.Environment,
			},
			"created_at_ms": inst.CreatedAtMs, "simulated": true, "backend": c.Backend(),
		},
	}, nil
}

func (c *Cloud) ListAction(args map[string]any) (map[string]any, error) {
	if c == nil {
		return nil, errors.New("simcloud: cloud unavailable")
	}
	statusFilter := ArgString(args, "status")
	list, err := c.List(statusFilter)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"simulated": true,
		"backend":   c.Backend(),
		"operation": "instance.list",
		"count":     len(list),
		"instances": list,
		"evidence": map[string]any{
			"operation": "instance.list", "status_filter": statusFilter, "count": len(list),
			"simulated": true, "backend": c.Backend(),
		},
	}, nil
}

func (c *Cloud) TerminateAction(args map[string]any) (map[string]any, error) {
	if c == nil {
		return nil, errors.New("simcloud: cloud unavailable")
	}
	confirm, ok := args["confirm"].(bool)
	if !ok || !confirm {
		return nil, errors.New("strong_confirmation_required: confirm must be true to terminate an instance")
	}
	id := ArgString(args, "instance_id")
	if id == "" {
		return nil, errors.New("instance_id is required")
	}
	inst, err := c.Terminate(id, ArgString(args, "actor"), ArgString(args, "reason"))
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"simulated":  true,
		"backend":    c.Backend(),
		"operation":  "instance.terminate",
		"instance":   inst,
		"terminated": true,
		"evidence": map[string]any{
			"operation": "instance.terminate", "instance_id": inst.ID,
			"status_before": StatusRunning, "status_after": inst.Status,
			"confirmed": true, "terminated_at_ms": inst.TerminatedAtMs,
			"reason": inst.TerminateReason, "simulated": true, "backend": c.Backend(),
		},
	}, nil
}
