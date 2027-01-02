package desktop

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
	readOnly := map[string]any{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true}
	write := map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": false}
	return []ToolSpec{
		{
			Name:        "desktop.window_list",
			Description: "只读枚举白名单进程拥有的顶层窗口（窗口 ID、PID、进程路径与 SHA-256、标题摘要、窗口与客户区矩形、快照摘要）；只返回领地内窗口。只读（READ_ONLY，S1）。",
			InputSchema: objSchema(map[string]any{
				"limit": map[string]any{"type": "integer", "description": "返回窗口条数，默认 100，上限 200"},
			}, nil),
			Annotations: readOnly,
		},
		{
			Name:        "desktop.process_list",
			Description: "只读枚举白名单进程及其允许的子进程（PID、父 PID、进程名、路径与 SHA-256、启动时间、会话）；不返回领地外进程。只读（READ_ONLY，S1）。",
			InputSchema: objSchema(map[string]any{
				"limit": map[string]any{"type": "integer", "description": "返回进程条数，默认 50，上限 200"},
			}, nil),
			Annotations: readOnly,
		},
		{
			Name:        "desktop.screenshot",
			Description: "截取屏幕并只保留白名单窗口覆盖的像素，其他区域按策略打码或裁剪，返回 PNG 图像引用与脱敏元数据（摘要、尺寸、可见窗口 ID、遮罩区域）；不返回领地外可辨认内容。只读（READ_ONLY，S1）。",
			InputSchema: objSchema(map[string]any{
				"format": map[string]any{"type": "string", "enum": []string{"png"}, "description": "图像格式，仅支持 png"},
			}, nil),
			Annotations: readOnly,
		},
		{
			Name:        "desktop.mouse_click",
			Description: "在指定白名单窗口客户区的相对坐标点击鼠标；执行前复验窗口归属、白名单进程实例、置顶窗口与安全桌面，非白名单窗口或遮挡一律拒绝并写审计。可逆写（REVERSIBLE_WRITE，S2，需审批）。",
			InputSchema: objSchema(map[string]any{
				"window_id":       map[string]any{"type": "string", "description": "window_list 返回的窗口 ID（win-<16 位小写十六进制>）"},
				"x":               map[string]any{"type": "integer", "description": "相对目标窗口客户区左上角的横坐标（像素）"},
				"y":               map[string]any{"type": "integer", "description": "相对目标窗口客户区左上角的纵坐标（像素）"},
				"button":          map[string]any{"type": "string", "enum": []string{"left", "right", "middle"}, "description": "鼠标按键，默认 left"},
				"count":           map[string]any{"type": "integer", "description": "点击次数 1..2，默认 1"},
				"snapshot_digest": map[string]any{"type": "string", "description": "可选：window_list 返回的快照摘要，变化即拒绝 window_changed"},
			}, []string{"window_id", "x", "y"}),
			Annotations: write,
		},
		{
			Name:        "desktop.type_text",
			Description: "向当前前置的指定白名单窗口逐字符注入 Unicode 文本（不走剪贴板，长度上限 2000 字符，禁止凭证模式文本）；窗口非前置或非白名单一律拒绝。可逆写（REVERSIBLE_WRITE，S2，需审批）。",
			InputSchema: objSchema(map[string]any{
				"window_id":       map[string]any{"type": "string", "description": "目标窗口 ID，必须是当前前台窗口"},
				"text":            map[string]any{"type": "string", "description": "要输入的文本（UTF-8，单次最多 2000 字符）"},
				"snapshot_digest": map[string]any{"type": "string", "description": "可选：窗口快照摘要，变化即拒绝 window_changed"},
			}, []string{"window_id", "text"}),
			Annotations: write,
		},
	}
}

func IsWriteTool(name string) bool {
	return name == "desktop.mouse_click" || name == "desktop.type_text"
}

func IsKnownTool(name string) bool {
	for _, spec := range ToolSpecs() {
		if spec.Name == name {
			return true
		}
	}
	return false
}
