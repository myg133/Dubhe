package scaffold

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"agentos/tool"
)

func jsonIndent(v any) ([]byte, error) {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func buildTouchpointConfig(p *plan) map[string]any {
	current := map[string]string{}
	for _, d := range p.baseline {
		current[d.SkillID] = d.Version
	}
	skills := map[string]any{
		"source_dir":        "/opt/agentos/anchors/" + p.opts.ID + "/skills",
		"store_dir":         "/var/lib/agentos/" + p.opts.ID + "/skills",
		"current":           current,
		"watch_interval_ms": 1000,
	}
	if p.opts.Shadow {
		shadow := map[string]any{}
		for id := range current {
			shadow[id] = map[string]any{"stage": "shadow_read"}
		}
		skills["shadow"] = shadow
	}
	src := sourceForTemplate(p.tmpl, p.opts, p.system)
	srcMap := map[string]any{
		"source":              src.Source,
		"kind":                src.Kind,
		"schema_id":           src.SchemaID,
		"schema_version":      src.SchemaVersion,
		"priority_default":    src.Priority,
		"sensitivity_default": src.Sensitivity,
		"quota_per_min":       src.QuotaPerMin,
	}
	if src.IntervalMs > 0 {
		srcMap["interval_ms"] = src.IntervalMs
	}
	if len(src.Units) > 0 {
		srcMap["units"] = src.Units
	}
	cfg := map[string]any{
		"touchpoint_id":   p.opts.ID,
		"owner_dept":      p.opts.Dept,
		"scope":           "dept-private",
		"core_addr":       "127.0.0.1:7443",
		"data_dir":        "/var/lib/agentos/" + p.opts.ID,
		"key_file":        "/var/lib/agentos/" + p.opts.ID + "/touchpoint.key",
		"mcp_server_url":  fmt.Sprintf("http://127.0.0.1:%d/mcp", p.port),
		"mcp_server_name": p.mcpServerName,
		"mcp_timeout_ms":  5000,
		"sources":         []any{srcMap},
		"skills":          skills,
		"tool_contracts":  contractMapToJSON(p.contracts),
		"transport": map[string]any{
			"mode": "mtls", "ca_file": "/etc/agentos/ca.crt",
			"cert_file":    "/etc/agentos/" + p.opts.ID + ".crt",
			"key_file":     "/etc/agentos/" + p.opts.ID + ".key",
			"server_name":  "localhost",
			"trust_domain": "agentos.local",
		},
		"health":        map[string]any{"enabled": true, "listen": fmt.Sprintf("127.0.0.1:%d", p.healthPort)},
		"credentials":   map[string]any{"provider": "env"},
		"builtin_tools": generatedBuiltinToolsSample(),
	}
	if p.tmpl.ID == "ui" {
		base := uiInstallRoot(p)
		cfg["data_dir"] = base
		cfg["key_file"] = base + `\touchpoint.key`
		skills["source_dir"] = base + `\skills-src`
		skills["store_dir"] = base + `\skills`
		cfg["transport"] = map[string]any{
			"mode": "mtls", "ca_file": base + `\certs\ca.crt`,
			"cert_file":    base + `\certs\` + p.opts.ID + `.crt`,
			"key_file":     base + `\certs\` + p.opts.ID + `.key`,
			"server_name":  "localhost",
			"trust_domain": "agentos.local",
		}
		cfg["desktop"] = buildUIDesktopConfig(p)
	}
	return cfg
}

func generatedBuiltinToolsSample() map[string]any {
	out := map[string]any{}
	for _, name := range []string{"osops", "armops", "desktop", "simcloud"} {
		out[name] = map[string]any{
			"enabled":    false,
			"read_only":  true,
			"timeout_ms": 300000,
		}
	}
	return out
}

func exampleUpstreamName(p *plan) string {
	if tool.ReservedSourceName(p.mcpServerName) {
		return "local-upstream"
	}
	return p.mcpServerName
}

func buildSingleProcessExampleConfig(p *plan) map[string]any {
	cfg := buildTouchpointConfig(p)
	delete(cfg, "mcp_server_url")
	cfg["mcp_upstreams"] = []any{
		map[string]any{
			"name": exampleUpstreamName(p), "url": fmt.Sprintf("http://127.0.0.1:%d/mcp", p.port), "timeout_ms": 5000, "enabled": true,
		},
		map[string]any{
			"name": "external-sample", "url": "https://mcp.example.invalid/mcp", "enabled": false, "timeout_ms": 300000, "headers_ref": "auth/main",
		},
	}
	return cfg
}

func buildCoreSnippet(p *plan) map[string]any {
	return map[string]any{
		"expected_touchpoints": []any{
			map[string]any{
				"touchpoint_id": p.opts.ID,
				"owner_dept":    p.opts.Dept,
				"scope":         "dept-private",
				"public_key":    "<BASE64_ED25519_PUBLIC_KEY>",
			},
		},
	}
}

func cliElevationNeeds(p *plan) (bool, []string) {
	needSudo := false
	caps := map[string]bool{}
	if p.cliImport != nil {
		for _, c := range p.cliImport.Manifest.CLICommands {
			if c.Sudo != nil && c.Sudo.Enabled {
				needSudo = true
			}
			for _, capName := range c.Capabilities {
				if capName != "" {
					caps[capName] = true
				}
			}
		}
	}
	list := make([]string, 0, len(caps))
	for name := range caps {
		list = append(list, name)
	}
	sort.Strings(list)
	return needSudo, list
}

func buildServiceFile(p *plan) string {
	var b strings.Builder
	needSudo, caps := cliElevationNeeds(p)
	b.WriteString("[Unit]\n")
	b.WriteString("Description=Agent OS anchor " + p.opts.ID + " MCP server\n")
	b.WriteString("After=network-online.target\n")
	b.WriteString("Wants=network-online.target\n\n")
	b.WriteString("[Service]\n")
	b.WriteString("Type=simple\n")
	b.WriteString("User=agentos-tp\n")
	b.WriteString("Group=agentos-tp\n")
	if needSudo {
		b.WriteString("NoNewPrivileges=false\n")
	} else {
		b.WriteString("NoNewPrivileges=true\n")
	}
	b.WriteString("PrivateTmp=true\n")
	b.WriteString("ProtectSystem=strict\n")
	b.WriteString("ProtectHome=true\n")
	if len(caps) > 0 && !needSudo {
		joined := strings.Join(caps, " ")
		b.WriteString("CapabilityBoundingSet=" + joined + "\n")
		b.WriteString("AmbientCapabilities=" + joined + "\n")
	} else if len(caps) > 0 && needSudo {
		b.WriteString("AmbientCapabilities=" + strings.Join(caps, " ") + "\n")
	} else if !needSudo {
		b.WriteString("CapabilityBoundingSet=\n")
	}
	b.WriteString("RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX\n")
	b.WriteString("ReadWritePaths=/var/lib/agentos/" + p.opts.ID + "\n")
	if p.tmpl.ID == "sql" {
		b.WriteString("Environment=AGENTOS_ANCHOR_SQL_TEMPLATES_DIR=/etc/agentos/" + p.opts.ID + "/sql_templates\n")
	}
	if p.tmpl.ID == "cli" {
		b.WriteString("Environment=AGENTOS_ANCHOR_CLI_COMMANDS_DIR=/etc/agentos/" + p.opts.ID + "/cli_commands\n")
	}
	b.WriteString("Environment=AGENTOS_ANCHOR_AUDIT_FILE=/var/lib/agentos/" + p.opts.ID + "/audit.jsonl\n")
	b.WriteString("ExecStart=/opt/agentos/bin/" + p.opts.ID + "-mcp -addr 127.0.0.1:" + fmt.Sprintf("%d", p.port) + " -policy /etc/agentos/" + p.opts.ID + "/anchor-policy.json\n")
	b.WriteString("Restart=always\n")
	b.WriteString("RestartSec=2\n\n")
	b.WriteString("[Install]\n")
	b.WriteString("WantedBy=multi-user.target\n")
	return b.String()
}

func buildRunSh(p *plan) string {
	return "#!/bin/sh\nexec /opt/agentos/bin/" + p.opts.ID + "-mcp -addr 127.0.0.1:" + fmt.Sprintf("%d", p.port) +
		" -policy \"${AGENTOS_ANCHOR_POLICY_FILE:-/etc/agentos/" + p.opts.ID + "/anchor-policy.json}\"\n"
}

func buildSupervisorConf(p *plan) string {
	return "[program:" + p.opts.ID + "-mcp]\n" +
		"command=/opt/agentos/bin/" + p.opts.ID + "-mcp -addr 127.0.0.1:" + fmt.Sprintf("%d", p.port) + " -policy /etc/agentos/" + p.opts.ID + "/anchor-policy.json\n" +
		"user=agentos-tp\nautostart=true\nautorestart=true\nstdout_logfile=/var/lib/agentos/" + p.opts.ID + "/mcp.log\n"
}

func upperToken(s string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.ReplaceAll(s, "-", "_"), ".", "_"))
}

func buildCredentialsExample(p *plan) string {
	var lines []string
	prefix := "AGENTOS_SYS_" + upperToken(p.opts.Dept) + "__" + upperToken(p.system) + "__"
	for _, env := range p.credentialEnv {
		lines = append(lines, env+"=<inject-locally-or-vault>")
	}
	lines = append(lines, prefix+"BASE_URL=<inject-locally-or-vault>")
	sort.Strings(lines)
	return strings.Join(lines, "\n") + "\n"
}

func buildReadme(p *plan) string {
	var b strings.Builder
	b.WriteString("# 星锚 " + p.opts.ID + "（" + p.tmpl.ID + " 模板）\n\n")
	b.WriteString("- 系统前缀：`" + p.system + ".*`\n- 归属部门：`" + p.opts.Dept + "`\n- MCP server：`" + p.opts.ID + "-mcp`，默认监听 `127.0.0.1:" + fmt.Sprintf("%d", p.port) + "`\n- 健康检查端口：`127.0.0.1:" + fmt.Sprintf("%d", p.healthPort) + "`\n\n")
	b.WriteString("## 安装与运行\n\n")
	if p.tmpl.ID == "ui" {
		b.WriteString("1. 构建：`go build ./...`\n2. 本地运行：`go run ./cmd/" + p.opts.ID + "-mcp -addr 127.0.0.1:" + fmt.Sprintf("%d", p.port) + " -policy deploy/anchor-policy.json -config deploy/touchpoint.json`\n")
		b.WriteString("3. MCP 端点：`POST /mcp`（`server/discover` 2026-07-28、`tools/list`、`tools/call`），健康端点：`GET /healthz`、`GET /readyz`。\n")
		b.WriteString("4. 部署（Windows 宿主）：以交互式普通用户运行 `powershell -ExecutionPolicy Bypass -File deploy\\install.ps1 -ProjectRoot <工程目录>`，脚本构建 `" + p.opts.ID + "-mcp.exe` 并安装到 `" + uiInstallRoot(p) + "`，复制配置与 skill，并以 `LogonType Interactive`、`RunLevel Limited` 计划任务启动；不使用管理员令牌或 Linux 服务单元。\n\n")
	} else {
		b.WriteString("1. 构建：`go build ./...`\n2. 本地运行：`go run ./cmd/" + p.opts.ID + "-mcp -addr 127.0.0.1:" + fmt.Sprintf("%d", p.port) + " -policy deploy/anchor-policy.json`\n")
		b.WriteString("3. MCP 端点：`POST /mcp`（`server/discover` 2026-07-28、`tools/list`、`tools/call`），健康端点：`GET /healthz`、`GET /readyz`。\n")
		b.WriteString("4. 部署：把二进制装到 `/opt/agentos/bin/" + p.opts.ID + "-mcp`，配置装到 `/etc/agentos/" + p.opts.ID + "/`，skill 目录放到 `/opt/agentos/anchors/" + p.opts.ID + "/skills`；用非 root 账号 `agentos-tp` 运行，systemd 单元默认带加固项（`NoNewPrivileges=true`、`ProtectSystem`、空 `CapabilityBoundingSet=`）；若清单含 sudo 命令则单元改为 `NoNewPrivileges=false` 且不写空 bounding set，若声明 capabilities 则写入对应 `CapabilityBoundingSet=`/`AmbientCapabilities=`（详见 CLI 包装路径说明）。\n\n")
	}
	b.WriteString("## 单进程工具源与迁移样例\n\n")
	b.WriteString("- `deploy/touchpoint.json` 保持 legacy `mcp_server_url` 兼容入口；`deploy/touchpoint.single-process.example.json` 给出单进程对照：移除 `mcp_server_url`，改用可选 `mcp_upstreams[]`（`{name,url,timeout_ms?,enabled?,headers_ref?}`），并保留 `builtin_tools` 样例。\n")
	b.WriteString("- `builtin_tools` 样例覆盖 `osops`/`armops`/`desktop`/`simcloud`：默认 `enabled=false`、`read_only=true`，写工具默认不暴露；需要写能力时显式列出 `write_tools`（显式 `write_tools[]` 等价 `read_only:false`，仅当显式 `read_only:true` 又给 `write_tools[]` 时冲突拒绝，`read_only:false` 必须配 `write_tools[]`）；`timeout_ms` 合法区间为 `0..300000`，超过 300000 启动校验拒绝（ERR-CFG-32），升级前先只读核对现网 `mcp_timeout_ms` 与各 `timeout_ms`。\n")
	b.WriteString("- 外部上游写法示例：`mcp_upstreams[{name,url,timeout_ms,enabled,headers_ref:\"auth/main\"}]`；`headers_ref` 只写凭据名（每次 RPC 经本地凭据提供方解析为 HTTP 头），不写明文头或令牌；`mcp_upstreams` 与 legacy `mcp_server_url` 互斥。\n\n")
	b.WriteString("## 领地与白名单\n\n")
	b.WriteString("- 编辑 `deploy/anchor-policy.json` 填写允许的服务/路径/目标/SQL 模板/命令白名单与主机白名单；空白名单 fail-closed，领地外一律拒绝。\n")
	b.WriteString("- 所有工具在锚侧独立校验来源、参数与领地；星核不能远程改写本地策略。\n")
	if p.tmpl.ID == "openapi" {
		b.WriteString("- OpenAPI 导入的主机白名单为 `" + strings.Join(p.allowedHosts, ", ") + "`，基址 `" + p.baseURL + "`；不接受任意 URL 代理与跨主机重定向。\n")
		b.WriteString("- 已生成 " + fmt.Sprintf("%d", len(p.drafts)) + " 个 draft skill（`sensitivity_confirmed=false`）：请逐个核对业务后果、调整敏感度/权限/side_effects 并把 `sensitivity_confirmed` 改为 `true`，再运行 `anchor skill lint` 通过后才加入 `skills.current`。\n")
	}
	if p.tmpl.ID == "sql" {
		b.WriteString("\n## SQL 模板路径（外部 CLI/代理执行）\n\n")
		b.WriteString("- 受控模板目录：`sql_templates/manifest.json`（部署到 `/etc/agentos/" + p.opts.ID + "/sql_templates/`）；可用环境变量 `AGENTOS_ANCHOR_SQL_TEMPLATES_DIR` 指定目录，默认 `sql_templates`。\n")
		b.WriteString("- 本锚不接入任何数据库驱动，也不使用 `database/sql`；SQL 模板由清单 `external` 声明的外部 CLI 或自研代理执行（生成物保持纯 Go 标准库零依赖，`go.mod` 不新增依赖）。\n")
		b.WriteString("- `external` 声明：`executable`（绝对规范化路径）+ `executable_sha256`（每次执行前校验，且解析符号链接后必须位于 `deploy/anchor-policy.json` 的 `allowed_paths` 内）、固定 `arg_template`（不含占位符、不走 shell、不经 argv 传凭据/参数/SQL；拒绝含 password/passwd/secret/token/credential/api_key/APIKEY/PGPASSWORD/MYSQL_PWD/SQLCMDPASSWORD 的 token 及 `-p`/`-P`/`-p<非数字>` 简写）、`cwd`、`input_format`（`sql`：stdin 传渲染后的单/多语句文本；`json`：stdin 传 `{template_id,mode,engine,sql,params[,credential]}`，由代理按 `$1`/`?` 占位符与参数数组绑定）、`output_format`（`csv`/`lines`/`json`）、`max_output_bytes`（stdout+stderr 共享上限 1..4MiB）、`env_allowlist`（仅传非密环境变量；含 PASSWORD/PASSWD/SECRET/TOKEN/CREDENTIAL/APIKEY/API_KEY/PRIVATE_KEY/ACCESS_KEY/MYSQL_PWD/PGPASSFILE/DSN 或 `_KEY`/`_PASS` 后缀的命名会被拒绝）、`redact_patterns` 与 `credential`。\n")
		b.WriteString("- 凭据只经 `credential` 声明注入：`source` 为 `env`（读取锚进程环境变量 `source_env`）或 `file`（读取受保护凭据文件 `source_file`，要求常规文件、非符号链接、位于 `allowed_paths` 内、Unix 下要求属主一致且权限不含组/其他位，Windows 下依赖 NTFS ACL/OS 账号最小权限）；`delivery` 为 `env`（写入子进程环境变量 `target_env`）或 `stdin`（仅 `input_format=json`，放入固定 JSON 字段 `credential`）。凭据值不经命令行参数，不写入清单、审计、日志或错误信息；锚侧对 stdout/stderr 与结果列名/行值中的凭据原文与 `redact_patterns` 脱敏（`evidence.redacted=true`），非零退出只返回 `external_exit_nonzero:<code>`，不返回 stderr 原文。Unix 所有者/权限校验与 Windows ACL 依赖为残余边界。\n")
		b.WriteString("- 输出解析按 `output_format` 严格校验：`csv` 首行表头 + RFC4180 引用字段；`lines` 为无对齐纯行，分隔符 `field_delimiter` 仅支持制表/逗号/竖线/分号，只读模板必须在模板中声明 `columns`，写模板单行非负整数；`json` 读为 `{\"columns\":[...],\"rows\":[[...]]}`、写为 `{\"affected_rows\":<n>}`，拒绝未知字段/尾随数据/非标量嵌套。解析失败 fail-closed：读 `result_parse_failed`、写 `write_result_parse_failed`；超时 `statement_timeout`（按模板 `statement_timeout_ms`，杀进程树复用 CLI 包装同一实现）；输出超限 `output_limit_exceeded`；行/列超限维持 `result_row_limit_exceeded`/`result_column_limit_exceeded`；受影响行超限 `max_affected_rows_exceeded`。\n")
		b.WriteString("- 锚侧只执行模板目录中声明且在 `deploy/anchor-policy.json` 的 `sql_templates` 白名单内的语句；自由 SQL 与注释一律拒绝。多语句、DDL、存储过程（CALL/DO/EXECUTE/EXEC）与 COPY 默认禁止：按模板分别以 `allow_multi_statement`/`allow_ddl`/`allow_procedure`/`allow_copy` 显式开启；其中 DDL/存储过程/COPY 强制 `irreversible_write` + `S3` + `approval=double` + `confirm=true`（走双人审批），多语句要求 `write` 模式并按既有写审批口径，且每条语句仍逐条校验（DDL/过程/COPY 仍需各自开关、UPDATE/DELETE 仍需 WHERE、COPY PROGRAM 拒绝）。\n")
		b.WriteString("- 每条模板声明 mode/side_effect/sensitivity/row_limit/column_limit/statement_timeout_ms，写模板还必须声明 max_affected_rows、approval 与 confirm，并走既有敏感度与审批口径；只读/写入敏感度与审批在工具契约与 skill 清单双重声明。\n")
		b.WriteString("- 外部执行残余边界（如实声明）：`input_format=sql` 由锚按引擎渲染经过校验的 SQL 字面量（postgres 用 `E'...'` 转义反斜杠与单引号、mysql 转义反斜杠与单引号、sqlite 双写单引号），严格类型绑定应优先使用 `input_format=json` 代理模式；外部 CLI 的写语义由 CLI/代理自行提交，锚无法像本地事务那样在 `max_affected_rows_exceeded`/解析失败/非零退出时回滚已发生的副作用（不得自动重试，应按审计与幂等键对账）；只读事务保证依赖模板校验 + 数据库只读账号/代理；类型保真度受声明输出格式约束（CSV/lines 值为字符串）；不带 sudo/capability 提权，需提权时由系统账号/服务单元或独立 CLI 包装锚承担；可执行文件/凭据文件的符号链接逃逸、TOCTOU 与进程树终止残余与 CLI 包装锚同一口径（详见 CLI 路径说明）。\n")
		b.WriteString("- 凭据环境变量示例见 `deploy/credentials.env.example`；文件凭据请在部署时放置受保护文件（0600）并保持清单位置一致。\n")
		if p.sqlImport != nil {
			b.WriteString("- 已生成 " + fmt.Sprintf("%d", len(p.drafts)) + " 个 draft skill（`sensitivity_confirmed=false`）：核对业务后果并把 `sensitivity_confirmed` 改为 `true`，再运行 `anchor skill lint` 通过后才加入 `skills.current`。\n")
		}
	}
	if p.tmpl.ID == "cli" {
		b.WriteString("\n## CLI 包装路径\n\n")
		b.WriteString("- 受控命令目录：`cli_commands/manifest.json`（部署到 `/etc/agentos/" + p.opts.ID + "/cli_commands/`）；可用环境变量 `AGENTOS_ANCHOR_CLI_COMMANDS_DIR` 指定目录，默认 `cli_commands`。\n")
		b.WriteString("- 锚侧只以子进程 exec 运行白名单内（`allowed_commands` 与 `allowed_paths`）且 SHA-256 哈希匹配的可执行文件，不经 shell，参数按模板绑定并校验 schema。\n")
		b.WriteString("- 工作目录、环境变量白名单、超时与输出上限由锚侧强制；stdout/stderr 摘要、参数摘要与退出码作为证据，输出按 redact_patterns 脱敏。\n")
		b.WriteString("- 进程终止口径（实测边界）：超时或输出超限时尽力终止后代——Linux 设置 subreaper 并按 `/proc` 递归枚举后代（含父进程存活时仍可由 PPID 链追溯的 `setsid` 逃逸子进程）后结合进程组/进程身份校验终止，macOS 仅对同进程组发 SIGKILL（无法枚举/终止 `setsid` 逃逸与已 daemonize 后代），Windows 使用绝对路径 `%SystemRoot%\\System32\\taskkill.exe /PID <pid> /T /F`（按 PID 快照，存在 PID 复用窗口）；跨会话/双重 fork/daemonize 后代（父进程先退出后被 subreaper 收养，无法从命令根 PID 扫描）及极端 PID 复用竞态仍可能逃逸，残余风险由 OS 账号最小权限、命令白名单/哈希、本地限速与审计兜底。\n")
		b.WriteString("- sudo 白名单：`cli_commands[].sudo` 必须显式启用，声明精确规则与 `binary_sha256`；`sudo.binary` 解析符号链接后必须位于 `allowed_paths` 且 SHA-256 匹配（否则 `sudo_not_allowed`/`sudo_hash_mismatch`/`sudo_unavailable`），目标命令本身也须由 manifest 显式声明、位于 `allowed_paths` 且 SHA-256 匹配。规则首项须等于命令绝对路径，且必须写解析符号链接后的真实路径（manifest 声明符号链接路径可能通过校验，但运行时解析后与字面首项不一致会返回 `sudo_not_allowed`，属 fail-closed、不放宽匹配）；参数与可执行 token 采用 sudoers 安全字符白名单（仅允许 `[A-Za-z0-9._+/-]`；拒绝 `#`、`^`、`$`、`\\`、空白与控制字符、`,`、`:`、`=`、`[]`、`*`、`?`、`{}`、`;`、引号、`%`、`!`、`~` 等，并拒绝大小写不敏感 `ALL`），占位符仅允许 enum 参数且展开值同样过白名单；平台对常见可拉起任意子命令的 shell/解释器/多工具包装器/运行时与包管理器进行**尽力拦截（非穷尽）**：首项可执行使用较宽族匹配（`python*`/`perl*`/`ruby*`/`php*`/`node*`/`Rscript*`/`awk*`/`java*`/`pip*`/`npm*`/`dotnet*`/`busybox*`/`dpkg*`/`rpm*`/`apt*`/`yum*`/`dnf*`/`apk*`/`gem*`/`cargo*`/`composer*`/`conda*`/`mamba*`/`brew*` 等；`sh`/`bash` 等 shell 为精确项，`bash-5.1`/`sh.bak` 这类后缀变体不在首项拦截内），参数/枚举展开 token 使用**更窄禁则**：精确名 + 名称+数字版本号/受限变体（如 `bash-5.1`、`python3.12`、`perl5`、`busybox-suid`、`busybox.nosuid`、`busybox-static`），并包含 `xargs`/`chrt`/`setsid`/`start-stop-daemon`/`run-parts`/`systemd-inhibit`/`systemd-run`/`pkexec`/`nice`/`find`/`timeout`/`nohup`/`env`/`java`/`go`/`pip`/`npm` 等精确名与首项相同的后缀变体；参数侧不使用 `snap*`/`node*`/`apt*`/`dnf*`/`nix*`/`gem*`/`pip*` 这类会撞服务名的宽前缀，因此 `systemctl restart` 后接 `ssh`、`sshd`、`docker`、`snapd`、`node_exporter`、`apt-daily.service`、`dnf-makecache.service`、`nix-daemon.service`、`pipenv`、`gemini` 等合法 unit 名可通过；大小写与 `.exe` 归一化先转小写再去后缀（`SH.EXE`/`BASH.EXE` 也命中）；非规范路径（尾 `/`、`.`/`..` 段、`//`、混合分隔符、控制字符）在取名/禁则前拒绝；仍会放行 `sh.bak` 等未知后缀变体残余（尽力拦截非穷尽）；但 `tee`/`install` 等可写任意文件的命令仍可能被允许，须由系统方通过人工审阅 sudoers、OS 账号最小权限与命令白名单承担风险；且锚只按白名单字符生成 sudoers 行并在生成前二次断言；运行时只执行匹配规则的 `sudo -n`（可选 `-u <user>`），不匹配返回 `sudo_not_allowed` 并写本地审计；`deploy/" + p.opts.ID + ".sudoers.example` 仅为人工审阅后的 sudoers 参考，锚不会自动修改系统 sudoers。\n")
		b.WriteString("- 能力白名单：`cli_commands[].capabilities` 仅允许 Linux capability 名（如 `CAP_NET_BIND_SERVICE`），且必须同时出现在 `deploy/anchor-policy.json` 的 `allowed_capabilities` 列表中；未授权返回 `capability_not_allowed`，非 Linux 平台或未实现能力返回 `capability_unsupported`；同一命令与同一清单均不得混用 sudo 与 capabilities（清单校验直接拒绝 `manifest must not mix sudo and capabilities`）。systemd 单元按清单生成：含 sudo 命令时 `NoNewPrivileges=false` 且不写空 `CapabilityBoundingSet=`（否则 sudo 无法提权）；仅含 capabilities 时写入对应 `CapabilityBoundingSet=` 与 `AmbientCapabilities=`；两者不会混合出现在合法清单中；若手工覆盖单元，请保持相同约束（sudo 需 `NoNewPrivileges=false`，capabilities 需 `CapabilityBoundingSet` 包含且 `AmbientCapabilities` 声明所需能力）。\n")
		if p.cliImport != nil {
			b.WriteString("- 已生成 " + fmt.Sprintf("%d", len(p.drafts)) + " 个 draft skill（`sensitivity_confirmed=false`）：核对业务后果并把 `sensitivity_confirmed` 改为 `true`，再运行 `anchor skill lint` 通过后才加入 `skills.current`。\n")
		}
	}
	if p.tmpl.ID == "ui" {
		b.WriteString(buildUIReadmeSection(p))
	}
	b.WriteString("\n## 本地审计与对账（TR-28）\n\n")
	b.WriteString("- 所有工具调用（允许/拒绝/执行失败/急停/限速/领地外/参数越界/凭证缺失/初始化失败）写入 `audit_file` 指向的本地 JSONL 持久审计（`deploy/anchor-policy.json` 的 `audit_file`，可用 `AGENTOS_ANCHOR_AUDIT_FILE` 覆盖；systemd 单元默认指向 `/var/lib/agentos/" + p.opts.ID + "/audit.jsonl`；既有文件打开时收紧为 0600，行尾多余字节会被拒绝）。\n")
	b.WriteString("- 两阶段写入：执行前先写意图记录（`decision=pending`、`outcome=started`），写失败返回 `local_audit_failed`（工具未执行、无副作用）；执行后写结果记录（`decision/outcome/reason/result_digest`），结果记录写失败返回可区分的 `local_audit_failed_after_exec`（副作用已发生或可能已发生，不得按未执行安全重试，应按幂等键/意图记录对账追查）。触点 PEP 识别两个错误码并结构化写入回执：`local_audit_failed` → `reason=local_audit_failed`、`side_effect=false`（`side_effect_desc=local_audit_failed:not_executed`，工具未执行）；`local_audit_failed_after_exec` → `reason=local_audit_failed_after_exec`、`side_effect=true`（`side_effect_desc=local_audit_failed_after_exec:may_have_side_effect`，执行已发生、审计结果不确定），核侧回执审计 detail 记录 reason 并按 reason 归一化判定 `side_effect`（`local_audit_failed=false`、`local_audit_failed_after_exec=true`，不依赖触点布尔值）；两个错误码**不进入** `auditDenialExact`（它们是本地审计层 fail-closed 错误，不经过工具拒绝分支，也不会作为工具调用结果写入本地审计）。PEP 只把 MCP 错误文本的首个 token（冒号/空白分隔）当作工具/锚的权威错误码；第三方 MCP 工具返回以 `local_audit_failed_after_exec` 开头的错误会被保守记为 `side_effect=true`；带前缀或藏在 JSON 文本里的码不识别并回落为 `tool_error: ...`。\n")
	b.WriteString("- 每条记录含 `audit_id`、`seq`、`timestamp_ms`、`anchor_id`、`system`、`event_type`、`tool`、`decision`、`outcome`、`reason`、`args_digest`、`result_digest`、可选 `session_ref`/`approval_ref`/`command_ref`、`prev_hash` 与 `record_hash`；仅记录规范化 JSON 摘要与归一化错误码（`reason` 取冒号前稳定码，如 `invalid_argument`，不含用户提供的参数键/值、参数原文、输出正文或凭证，凭证仅可出现本地环境变量名占位）。摘要口径与星核 `sign.DigestJSON` 对齐。\n")
	b.WriteString("- 哈希链：`record_hash = sha256(prev_hash + \"\\n\" + 规范化记录)`，创世 `prev_hash=genesis`；启动时校验既有审计链，链损坏/不可读一律 fail-closed（`local_audit_failed`）。哈希链无签名密钥，只能防意外损坏与简单局部篡改，不能防整体重算；来源真实性依赖本地文件权限与核侧签名回执/传输身份。\n")
	b.WriteString("- 导出与对账边界：`GET /audit/export?after_seq=<n>&limit=<1..5000>` 仅接受回环来源（RemoteAddr 必须为 loopback，否则 403 `loopback_only`），返回 `{ok, anchor_id, system, count, total, next_seq, records[], chain:{valid,count,head_hash}}`；`-addr` 仍可能绑定非回环地址但导出端不对外，集群/共享主机上本机回环用户仍可读审计元数据（无额外鉴权），请限制本机账号与网络绑定。核侧对账按 `args_digest`+`result_digest`（成功）/outcome（失败）+ 时间窗匹配 `event_type=receipt` 审计记录，**不校验 tool 名、`reason`、`command_ref`/`approval_ref`/`session_ref`**（`_meta.agentos.*` 引用由本机请求方提供，未经锚侧验证，任意本机进程可伪造）；已闭环的 started 意图记录不参与匹配，未闭环（孤儿）started/pending 记录以 `dangling_started_count`/`dangling_started_seqs` 暴露并使对账 `ok=false`；核心解析 `ParseAnchorAuditExport` 容忍未知字段（忽略顶层未知键以便向前兼容新增字段），但拒绝尾随数据（二次 Decode 必须到 EOF）；该兼容只对导出顶层字段成立，`records[]` 记录内新增字段会改变记录哈希计算并导致 `chain_valid=false`（fail-closed），记录字段扩展须版本化/同步哈希口径；`ParseAnchorAuditJSONL` 仍严格拒绝未知字段与尾随数据。\n\n")
	b.WriteString("\n## 默认只读 / 写需审批 / 领地外拒绝\n\n")
	b.WriteString("- 出厂基线 skill `health/status/list` 均为只读 S1、无审批、无副作用。\n")
	b.WriteString("- 任何写操作必须在 `tool_contracts` 声明敏感度、回滚语义与幂等性，并经过星核审批；不可逆写需双人审批与强确认。\n")
	b.WriteString("- 领地外、令牌/签名无效、通道失联、本地急停触发时一律拒绝并本地审计。\n\n")
	b.WriteString("## 凭证\n\n")
	b.WriteString("- 只使用 `deploy/credentials.env.example` 中的变量名占位，真实值由系统方在锚本地注入（0600 文件或保险库）；不要提交到 Git 或写入 skill/配置/日志。\n\n")
	b.WriteString("## skill linter 与门禁\n\n")
	b.WriteString("- 校验：`anchor skill lint skills`（或单个 skill 包目录）；`--strict` 把 warning 当 error，`--json` 输出机器可读报告；退出码 0 通过、1 拒绝。\n")
	b.WriteString("- 基线 skill 已通过 lint；新增或修改 skill 后必须重跑，失败不得加入 `skills.current`。\n\n")
	b.WriteString("## 影子模式与回滚\n\n")
	b.WriteString("- 新锚先以只读基线在 `skills.shadow` 的 `shadow_read` 阶段跑审计对账，达标后人工批准再逐级放开写；不可逆写不自动放开。\n")
	b.WriteString("- 回滚：保留上一版本目录并切回 `skills.current` 的版本 pin；配置与策略修改需本地管理员操作并审计。\n")
	return b.String()
}

func buildGoMod(p *plan) string {
	return "module " + p.module + "\n\ngo 1.24.0\n"
}

func addDeployFiles(files map[string][]byte, p *plan) error {
	tpRaw, err := jsonIndent(buildTouchpointConfig(p))
	if err != nil {
		return err
	}
	files["deploy/touchpoint.json"] = tpRaw
	singleRaw, err := jsonIndent(buildSingleProcessExampleConfig(p))
	if err != nil {
		return err
	}
	files["deploy/touchpoint.single-process.example.json"] = singleRaw
	coreRaw, err := jsonIndent(buildCoreSnippet(p))
	if err != nil {
		return err
	}
	files["deploy/core.json.snippet"] = coreRaw
	polRaw, err := jsonIndent(p.policy)
	if err != nil {
		return err
	}
	files["deploy/anchor-policy.json"] = polRaw
	files["testdata/sample_policy.json"] = polRaw
	if p.tmpl.ID == "ui" {
		files["deploy/install.ps1"] = []byte(buildUIInstallScript(p))
	} else {
		files["deploy/"+p.opts.ID+"-mcp.service"] = []byte(buildServiceFile(p))
	}
	if p.tmpl.DeployVariant == "nonsystemd" {
		files["deploy/run.sh"] = []byte(buildRunSh(p))
		files["deploy/"+p.opts.ID+"-supervisor.conf"] = []byte(buildSupervisorConf(p))
	}
	files["deploy/credentials.env.example"] = []byte(buildCredentialsExample(p))
	files["README.md"] = []byte(buildReadme(p))
	files["go.mod"] = []byte(buildGoMod(p))
	return nil
}
