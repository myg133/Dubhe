package simcloud

type ToolSpec struct {
	Name        string
	Description string
	InputSchema map[string]any
	Annotations map[string]any
}

func objSchema(props map[string]any, required []string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func ToolSpecs() []ToolSpec {
	readOnlyAnnotations := map[string]any{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true}
	return []ToolSpec{
		{
			Name:        "simcloud.instance_create",
			Description: "在 simcloud 模拟云中创建运行中的实例（cpu/memory_gb/purpose/environment）。可逆写（REVERSIBLE_WRITE，S1），必须经审批并提供幂等键；仅写本地模拟状态文件/内存，不触碰真实云资源。",
			InputSchema: objSchema(map[string]any{
				"cpu":         map[string]any{"type": "integer", "minimum": 1, "maximum": MaxCPU, "description": "CPU 核数"},
				"memory_gb":   map[string]any{"type": "integer", "minimum": 1, "maximum": MaxMemoryGB, "description": "内存 GB"},
				"purpose":     map[string]any{"type": "string", "minLength": 1, "maxLength": MaxPurposeRunes, "description": "实例用途"},
				"environment": map[string]any{"type": "string", "enum": []string{"dev", "test", "staging", "prod"}, "description": "部署环境"},
				"actor":       map[string]any{"type": "string", "description": "可选执行人/请求人"},
			}, []string{"cpu", "memory_gb", "purpose", "environment"}),
			Annotations: map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": true},
		},
		{
			Name:        "simcloud.instance_list",
			Description: "列出 simcloud 模拟云实例（可按 running/terminated 过滤）。只读（READ_ONLY，S0），无副作用。",
			InputSchema: objSchema(map[string]any{
				"status": map[string]any{"type": "string", "enum": []string{StatusRunning, StatusTerminated}, "description": "可选状态过滤"},
			}, nil),
			Annotations: readOnlyAnnotations,
		},
		{
			Name:        "simcloud.instance_terminate",
			Description: "终止 simcloud 模拟云实例（running→terminated）。不可逆写（IRREVERSIBLE_WRITE，S2），必须经双人审批、强确认 confirm=true 并提供幂等键。",
			InputSchema: objSchema(map[string]any{
				"instance_id": map[string]any{"type": "string", "description": "实例 ID，格式 simcloud-i-xxxx"},
				"confirm":     map[string]any{"type": "boolean", "const": true, "description": "强确认：必须显式为 true 才执行终止"},
				"reason":      map[string]any{"type": "string", "maxLength": MaxReasonRunes, "description": "可选终止原因"},
				"actor":       map[string]any{"type": "string", "description": "可选执行人/请求人"},
			}, []string{"instance_id", "confirm"}),
			Annotations: map[string]any{"readOnlyHint": false, "destructiveHint": true, "idempotentHint": true},
		},
	}
}

func IsWriteTool(name string) bool {
	return name == "simcloud.instance_create" || name == "simcloud.instance_terminate"
}

func IsKnownTool(name string) bool {
	return name == "simcloud.instance_create" || name == "simcloud.instance_list" || name == "simcloud.instance_terminate"
}
