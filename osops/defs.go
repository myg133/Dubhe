package osops

type ToolSpec struct {
	Name        string
	Description string
	InputSchema map[string]any
	Annotations map[string]any
}

func objectSchema(props map[string]any, required []string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func readOnlyAnnotations() map[string]any {
	return map[string]any{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true}
}

func ReadOnlyToolSpecs() []ToolSpec {
	ro := readOnlyAnnotations()
	return []ToolSpec{
		{
			Name:        "osops.query_journal",
			Description: "只读查询 systemd journal 条目；按单元、时间窗（毫秒）与条数过滤，时间窗上限 24 小时、条数上限 200。只读（READ_ONLY，S1）。",
			InputSchema: objectSchema(map[string]any{
				"unit":     map[string]any{"type": "string", "description": "systemd 单元名，如 cron.service"},
				"since_ms": map[string]any{"type": "integer", "description": "起始时间（Unix 毫秒）；默认 now-15m；窗口上限 24h"},
				"until_ms": map[string]any{"type": "integer", "description": "结束时间（Unix 毫秒）；默认当前时间"},
				"limit":    map[string]any{"type": "integer", "description": "返回条数，默认 50，上限 200"},
			}, []string{"unit"}),
			Annotations: ro,
		},
		{
			Name:        "osops.unit_status",
			Description: "只读查询单个 systemd 单元状态（systemctl show/is-active/status）。只读（READ_ONLY，S1）。",
			InputSchema: objectSchema(map[string]any{
				"unit": map[string]any{"type": "string", "description": "systemd 单元名，如 cron.service"},
			}, []string{"unit"}),
			Annotations: ro,
		},
		{
			Name:        "osops.failed_units",
			Description: "只读列出 systemd 失败单元（systemctl list-units --state=failed）。只读（READ_ONLY，S1）。",
			InputSchema: objectSchema(map[string]any{}, nil),
			Annotations: ro,
		},
		{
			Name:        "osops.host_status",
			Description: "只读查询主机磁盘（df -h /）与内存（free）。只读（READ_ONLY，S1）。",
			InputSchema: objectSchema(map[string]any{}, nil),
			Annotations: ro,
		},
		{
			Name:        "osops.service_list",
			Description: "只读列出 systemd 服务单元（systemctl list-units --type=service --all）；返回总数与有界单元列表（默认 100 条，上限 200）。只读（READ_ONLY，S1）。",
			InputSchema: objectSchema(map[string]any{
				"limit": map[string]any{"type": "integer", "description": "返回条数，默认 100，上限 200"},
			}, nil),
			Annotations: ro,
		},
		{
			Name:        "osops.disk_mem_status",
			Description: "只读查询主机根分区磁盘（df -h /）、内存与 swap（free -k，含 used_pct/available_pct 水位）以及 RSS 占用最高的进程（默认 5 条，上限 10）。只读（READ_ONLY，S1）。",
			InputSchema: objectSchema(map[string]any{
				"top": map[string]any{"type": "integer", "description": "返回的 RSS Top 进程数，默认 5，上限 10"},
			}, nil),
			Annotations: ro,
		},
		{
			Name:        "osops.pacman_query",
			Description: "只读查询 pacman 本地包数据库：installed（已安装清单，pacman -Q）、info（单包详情，pacman -Qi）、search（在已安装包中搜索，pacman -Qs）、upgradable（可升级，pacman -Qu）；仅本地只读查询，不联网、不改数据库。只读（READ_ONLY，S1）。",
			InputSchema: objectSchema(map[string]any{
				"action":  map[string]any{"type": "string", "enum": []string{"installed", "info", "search", "upgradable"}, "description": "查询类型"},
				"package": map[string]any{"type": "string", "description": "info 必填：包名"},
				"query":   map[string]any{"type": "string", "description": "search 必填：已安装包搜索词"},
				"limit":   map[string]any{"type": "integer", "description": "installed/search 返回条数，默认 50，上限 200"},
			}, []string{"action"}),
			Annotations: ro,
		},
	}
}

func RestartToolSpec() ToolSpec {
	return ToolSpec{
		Name:        "osops.restart_unit",
		Description: "受控重启 systemd 服务；仅接受硬编码白名单 cron.service 与 rsyslog.service，其他单元名一律拒绝（硬白名单不可配置）。可逆写（REVERSIBLE_WRITE，S1），幂等键重复调用返回重放结果，重复重启收敛到 active；必须经审批并提供幂等键。",
		InputSchema: objectSchema(map[string]any{
			"unit":            map[string]any{"type": "string", "enum": RestartWhitelist(), "description": "仅允许 cron.service 或 rsyslog.service"},
			"idempotency_key": map[string]any{"type": "string", "description": "可选幂等键；重复键在 10 分钟内返回缓存结果不重复重启"},
		}, []string{"unit"}),
		Annotations: map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": true},
	}
}
