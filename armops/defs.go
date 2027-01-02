package armops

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

func defaultServiceNames() []string {
	out := make([]string, 0, len(UnitWhitelist))
	for _, spec := range UnitWhitelist {
		out = append(out, spec.Name)
	}
	return out
}

func defaultLogNames() []string {
	out := make([]string, 0, len(LogWhitelist))
	for _, spec := range LogWhitelist {
		out = append(out, spec.Name)
	}
	return out
}

func ToolSpecs() []ToolSpec {
	ro := map[string]any{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true}
	return []ToolSpec{
		{
			Name:        "armops.host_status",
			Description: "只读查询 chroot/容器主机的运行态：/proc/loadavg 负载、/proc/uptime 运行时长、CPU 数、进程总数与 /proc/meminfo 内存水位（含可用/已用/swap）。不依赖 systemd/journal。只读（READ_ONLY，S1）。",
			InputSchema: objectSchema(map[string]any{}, nil),
			Annotations: ro,
		},
		{
			Name:        "armops.mem_disk_status",
			Description: "只读查询内存水位（/proc/meminfo）、根分区磁盘（df -kP /）与 RSS 占用最高的进程（默认 5 条，上限 10）。不依赖 systemd。只读（READ_ONLY，S1）。",
			InputSchema: objectSchema(map[string]any{
				"top": map[string]any{"type": "integer", "description": "返回的 RSS Top 进程数，默认 5，上限 10"},
			}, nil),
			Annotations: ro,
		},
		{
			Name:        "armops.proc_list",
			Description: "只读枚举 /proc 中当前 uid 可见的进程（pid、ppid、comm、state、rss_kib），按 rss 或 pid 排序返回有界列表（默认 50，上限 200）；不返回命令行参数，避免泄露凭证。Android 内核 /proc 以 hidepid=2 挂载时，非 root 账号仅能看到本 uid 的进程。只读（READ_ONLY，S1）。",
			InputSchema: objectSchema(map[string]any{
				"limit": map[string]any{"type": "integer", "description": "返回条数，默认 50，上限 200"},
				"sort":  map[string]any{"type": "string", "enum": []string{"rss", "pid"}, "description": "排序字段，默认 rss（RSS 降序）"},
			}, nil),
			Annotations: ro,
		},
		{
			Name:        "armops.service_status",
			Description: "只读查询白名单服务的运行状态（可见进程 comm 匹配 + /etc/init.d 脚本存在性 + pid 文件提示；白名单：cron、ssh、rsyslog、easytier-core、xray），不启停任何服务；非 root 账号在 hidepid=2 的 /proc 下无法看到 root 进程时，state=pid_file_present_unverified，仅作提示。只读（READ_ONLY，S1）。",
			InputSchema: objectSchema(map[string]any{
				"name": map[string]any{"type": "string", "enum": defaultServiceNames(), "description": "可选：单个白名单服务名；省略则返回全部白名单服务"},
			}, nil),
			Annotations: ro,
		},
		{
			Name:        "armops.log_tail",
			Description: "只读读取白名单日志文件的尾部有界内容（syslog、auth、daemon、charge、ddns、aria2），最多 200 行、64KiB，逐行脱敏 token/password/authorization/JWT 等模式，拒绝白名单外路径与符号链接。只读（READ_ONLY，S1）。",
			InputSchema: objectSchema(map[string]any{
				"name":  map[string]any{"type": "string", "enum": defaultLogNames(), "description": "白名单日志名"},
				"lines": map[string]any{"type": "integer", "description": "返回尾部行数，默认 50，上限 200"},
			}, []string{"name"}),
			Annotations: ro,
		},
		{
			Name:        "armops.power_net_status",
			Description: "只读查询电池状态（/sys/class/power_supply/battery 容量/状态/温度，dc/usb 在线）与网络接口状态（/sys/class/net wlan0/tun0 operstate 与 /proc/net/dev 收发字节）。不修改任何网络配置。只读（READ_ONLY，S1）。",
			InputSchema: objectSchema(map[string]any{}, nil),
			Annotations: ro,
		},
	}
}
