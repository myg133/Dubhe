package scaffold

import (
	"fmt"
	"sort"
	"strings"
)

var templateSpecs = []TemplateSpec{
	{
		ID: "systemd", Kind: "os", Description: "OS 锚 systemd 变种（systemctl/procfs 受限只读工具与事件源）",
		Source:        SourceSpec{Kind: "systemd-failed-poll", SchemaID: "os.unit.failed", Priority: "HIGH", Sensitivity: "S1", QuotaPerMin: 30, IntervalMs: 15000, Units: []string{"sshd.service"}},
		PolicyLists:   map[string][]string{"allowed_services": {}, "allowed_paths": {}, "allowed_commands": {}, "allowed_targets": {}, "sql_templates": {}, "allowed_hosts": {}},
		DeployVariant: "systemd",
	},
	{
		ID: "nonsystemd", Kind: "os", Description: "OS 锚非 systemd 轻量变种（chroot/容器/LinuxDeploy）",
		Source:        SourceSpec{Kind: "alert-poll", SchemaID: "os.host.status", Priority: "NORMAL", Sensitivity: "S1", QuotaPerMin: 30},
		PolicyLists:   map[string][]string{"allowed_services": {}, "allowed_paths": {}, "allowed_commands": {}, "allowed_targets": {}, "sql_templates": {}, "allowed_hosts": {}},
		DeployVariant: "nonsystemd",
	},
	{
		ID: "redis", Kind: "middleware", Description: "中间件锚 Redis 模板（只读诊断 + 受控白名单命令）",
		Source:        SourceSpec{Kind: "alert-poll", SchemaID: "redis.down", Priority: "NORMAL", Sensitivity: "S1", QuotaPerMin: 60},
		PolicyLists:   map[string][]string{"allowed_services": {}, "allowed_paths": {}, "allowed_commands": {"PING"}, "allowed_targets": {}, "sql_templates": {}, "allowed_hosts": {}},
		DeployVariant: "service",
	},
	{
		ID: "pgsql", Kind: "middleware", Description: "中间件锚 PGSQL 模板（只读诊断 + 命名 SQL 模板）",
		Source:        SourceSpec{Kind: "alert-poll", SchemaID: "pg.down", Priority: "NORMAL", Sensitivity: "S1", QuotaPerMin: 60},
		PolicyLists:   map[string][]string{"allowed_services": {}, "allowed_paths": {}, "allowed_commands": {}, "allowed_targets": {}, "sql_templates": {}, "allowed_hosts": {}},
		DeployVariant: "service",
	},
	{
		ID: "blank", Kind: "business", Description: "业务系统锚空白模板（自带 health/status/list 基线）",
		Source:        SourceSpec{Kind: "alert-poll", Priority: "NORMAL", Sensitivity: "S1", QuotaPerMin: 30},
		PolicyLists:   map[string][]string{"allowed_services": {}, "allowed_paths": {}, "allowed_commands": {}, "allowed_targets": {}, "sql_templates": {}, "allowed_hosts": {}},
		DeployVariant: "service",
	},
	{
		ID: "openapi", Kind: "business", Description: "业务系统锚 OpenAPI/Swagger 导入（生成工具与草稿 skill，敏感度人工确认）",
		Source:        SourceSpec{Kind: "alert-poll", Priority: "NORMAL", Sensitivity: "S1", QuotaPerMin: 30},
		PolicyLists:   map[string][]string{"allowed_services": {}, "allowed_paths": {}, "allowed_commands": {}, "allowed_targets": {}, "sql_templates": {}, "allowed_hosts": {}},
		DeployVariant: "service",
	},
	{
		ID: "sql", Kind: "business", Description: "业务系统锚 SQL 模板骨架（命名模板白名单，外部 CLI/代理执行，无自由 SQL）",
		Source:        SourceSpec{Kind: "alert-poll", Priority: "NORMAL", Sensitivity: "S1", QuotaPerMin: 30},
		PolicyLists:   map[string][]string{"allowed_services": {}, "allowed_paths": {}, "allowed_commands": {}, "allowed_targets": {}, "sql_templates": {}, "allowed_hosts": {}},
		DeployVariant: "service",
	},
	{
		ID: "cli", Kind: "business", Description: "业务系统锚 CLI 包装骨架（白名单可执行文件与参数 schema，无 shell）",
		Source:        SourceSpec{Kind: "alert-poll", Priority: "NORMAL", Sensitivity: "S1", QuotaPerMin: 30},
		PolicyLists:   map[string][]string{"allowed_services": {}, "allowed_paths": {}, "allowed_commands": {}, "allowed_targets": {}, "sql_templates": {}, "allowed_hosts": {}},
		DeployVariant: "service",
	},
	{
		ID: "ui", Kind: "business", Description: "业务系统锚 UI 视觉锚（白名单进程领地 + 只读桌面工具 desktop.window_list/process_list/screenshot）",
		Source:        SourceSpec{Kind: "alert-poll", Priority: "NORMAL", Sensitivity: "S1", QuotaPerMin: 30},
		PolicyLists:   map[string][]string{"allowed_services": {}, "allowed_paths": {}, "allowed_commands": {}, "allowed_targets": {}, "sql_templates": {}, "allowed_hosts": {}},
		DeployVariant: "service",
	},
}

func TemplateList() []TemplateSpec {
	return append([]TemplateSpec(nil), templateSpecs...)
}

func FindTemplate(id string) (TemplateSpec, bool) {
	for _, t := range templateSpecs {
		if t.ID == id {
			return t, true
		}
	}
	return TemplateSpec{}, false
}

type plan struct {
	opts          Options
	tmpl          TemplateSpec
	port          int
	healthPort    int
	module        string
	system        string
	mcpServerName string
	tools         []ToolDef
	contracts     map[string]ToolContract
	baseline      []SkillDraft
	drafts        []SkillDraft
	policy        map[string]any
	warnings      []string
	importErr     *ExitError
	openapi       *openAPIImport
	sqlImport     *sqlImportPlan
	cliImport     *cliImportPlan
	baseURL       string
	allowedHosts  []string
	credentialEnv []string
}

func baselineTools(system string) []ToolDef {
	schema := map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}
	ro := map[string]any{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true}
	return []ToolDef{
		{
			Name: system + ".health", Description: "只读查询星锚自身与后端依赖健康状态（ok/degraded/unavailable、组件、版本、检查时间）；只读 S1，无审批。",
			InputSchema: schema, Annotations: ro, Kind: "health", ReadOnly: true,
		},
		{
			Name: system + ".status", Description: "只读返回受管对象摘要（服务/进程/目标/白名单摘要、运行时长）；只读 S1，无审批。",
			InputSchema: schema, Annotations: ro, Kind: "status", ReadOnly: true,
		},
		{
			Name: system + ".list", Description: "只读返回星锚领地清单（允许的路径/服务/目标/SQL 模板/命令白名单条目）；只读 S1，无审批。",
			InputSchema: schema, Annotations: ro, Kind: "list", ReadOnly: true,
		},
	}
}

func baselineContracts(opts Options, system string) map[string]ToolContract {
	c := map[string]ToolContract{}
	for _, name := range []string{"health", "status", "list"} {
		c[system+"."+name] = ToolContract{
			Permissions: []string{system + "." + name + ".read"},
			Sensitivity: "S1", Rollback: "none（只读）", SideEffect: "read_only",
			Idempotent: true, Tags: []string{"anchor", "read", name},
		}
	}
	return c
}

func baselineSkillMD(skill, system, tool string, readOnly bool) string {
	title := map[string]string{"health": "星锚健康检查", "status": "受管对象状态摘要", "list": "星锚领地清单"}[skill]
	use := map[string]string{
		"health": "接入核验与巡检时确认锚自身、MCP 后端与策略组件是否健康；返回 ok/degraded/unavailable、组件状态、版本与检查时间，不泄露路径细节或凭据。",
		"status": "需要查看受管对象摘要时使用：返回服务/目标/白名单条目数量与摘要、检查时间；结果有界且脱敏，不枚举系统全量对象。",
		"list":   "需要了解星锚领地边界时使用：仅返回配置的允许服务/路径/目标/SQL 模板/命令白名单条目 ID，不返回系统全量枚举。",
	}[skill]
	var b strings.Builder
	b.WriteString("# " + title + "（" + skill + "）\n\n")
	b.WriteString("## 何时使用\n\n" + use + "\n\n")
	b.WriteString("## 输入\n\n无参数；调用 `" + tool + "` 传入空对象即可。\n\n")
	b.WriteString("## 流程\n\n1. 调用 `" + tool + "`，传入 `{}`。\n2. 读取返回的只读摘要字段并汇报。\n\n")
	b.WriteString("## 边界\n\n- 默认只读：不修改目标系统，不执行任意命令或脚本。\n- 领地外目标一律拒绝（fail-closed）；写操作需审批且不在本基线内。\n- 结果有界、脱敏；不返回路径细节或凭据。\n\n")
	b.WriteString("## 只读说明\n\n- 只读操作：无审批、无幂等键、无副作用。\n- 敏感度 S1：仅服务名与状态元数据。\n")
	return b.String()
}

func baselineSkills(opts Options, system, mcpServer string) []SkillDraft {
	names := []struct {
		id, name, purpose, summary, outputs, category string
		tags                                          []string
	}{
		{"health", "星锚健康检查", "只读查询星锚自身与后端依赖的健康状态", "适用于接入核验与巡检：返回锚健康、组件状态与版本；只读无副作用，不返回路径细节或凭据。", "健康状态（ok/degraded/unavailable）、组件状态、版本、检查时间", "system-health", []string{"health", "status"}},
		{"status", "受管对象状态摘要", "只读返回受管对象的状态摘要与运行摘要", "适用于日常巡检：返回受管对象数量、白名单条目摘要与检查时间；结果有界且脱敏，只读无副作用。", "受管对象摘要（managed_count、targets、backend、checked_at_ms）", "system-status", []string{"status", "read"}},
		{"list", "星锚领地清单", "只读返回星锚领地声明的白名单条目清单", "适用于核对领地边界：返回允许的服务/路径/目标/SQL 模板/命令白名单条目 ID，不是全量系统枚举；只读无副作用。", "领地清单（territory、count、checked_at_ms）", "system-inventory", []string{"list", "read"}},
	}
	out := make([]SkillDraft, 0, len(names))
	for _, n := range names {
		tool := system + "." + n.id
		out = append(out, SkillDraft{
			SkillID: n.id, Version: "1.0.0", Name: n.name, Purpose: n.purpose, Summary: n.summary,
			Inputs: "无", Outputs: n.outputs, SideEffects: "只读，无副作用",
			Permissions: []string{system + "." + n.id + ".read"}, Sensitivity: "S1",
			BoundTools: []string{tool}, Category: n.category, Tags: n.tags,
			ProcedureParams: map[string]any{},
			SkillMD:         baselineSkillMD(n.id, system, tool, true),
			Confirmed:       true, Draft: false,
		})
	}
	return out
}

func sourceForTemplate(tmpl TemplateSpec, opts Options, system string) SourceSpec {
	src := tmpl.Source
	src.Source = opts.ID + "-" + map[string]string{"systemd": "systemd", "nonsystemd": "status", "redis": "ping", "pgsql": "ping"}[tmpl.ID]
	if src.Source == opts.ID+"-" || src.Source == "" {
		src.Source = opts.ID + "-inventory"
	}
	if src.SchemaID == "" {
		src.SchemaID = system + ".inventory"
	}
	if src.SchemaVersion == "" {
		src.SchemaVersion = "1"
	}
	if src.Priority == "" {
		src.Priority = "NORMAL"
	}
	if src.Sensitivity == "" {
		src.Sensitivity = "S1"
	}
	if src.QuotaPerMin == 0 {
		src.QuotaPerMin = 30
	}
	return src
}

func buildPlan(opts Options, tmpl TemplateSpec, port, healthPort int) (*plan, *ExitError) {
	p := &plan{
		opts: opts, tmpl: tmpl, port: port, healthPort: healthPort,
		module: opts.Module, system: opts.System, mcpServerName: opts.System,
		contracts: baselineContracts(opts, opts.System),
	}
	if opts.WithDesktop {
		p.warnings = append(p.warnings, "desktop capability group is Phase 2 (design §6.3); --with-desktop recorded but not generated in this slice")
	}
	if p.module == "" {
		p.module = opts.ID
	}
	p.tools = baselineTools(opts.System)
	p.baseline = baselineSkills(opts, opts.System, p.mcpServerName)
	if tmpl.ID == "openapi" {
		imp, err := parseOpenAPI(opts, port)
		if err != nil {
			return nil, &ExitError{Code: 2, Message: "openapi: " + err.Error()}
		}
		p.openapi = imp
		p.baseURL = imp.BaseURL
		p.allowedHosts = []string{imp.AllowedHost}
		p.credentialEnv = append(p.credentialEnv, imp.CredEnv...)
		p.tools = append(p.tools, imp.Tools...)
		for k, v := range imp.Contracts {
			p.contracts[k] = v
		}
		p.drafts = append(p.drafts, imp.Drafts...)
		p.warnings = append(p.warnings, imp.Warnings...)
		p.warnings = append(p.warnings, fmt.Sprintf("openapi generated %d draft skill(s) with sensitivity_confirmed=false; they are blocked by LINT-10 until confirmed", len(imp.Drafts)))
	}
	if tmpl.ID == "sql" {
		p.applySQLImport()
	}
	if tmpl.ID == "cli" {
		p.applyCLIImport()
	}
	if tmpl.ID == "ui" {
		p.applyUI()
	}
	if p.importErr != nil {
		return nil, p.importErr
	}
	p.policy = buildPolicyMap(tmpl, p)
	return p, nil
}

func (p *plan) applySQLImport() {
	if strings.TrimSpace(p.opts.SQLTemplates) == "" {
		p.warnings = append(p.warnings, "no --sql-templates provided; generated sql anchor has no declared templates and baseline tools only")
		return
	}
	imp, err := parseSQLImport(p.opts)
	if err != nil {
		p.importErr = &ExitError{Code: 2, Message: "sql templates: " + err.Error()}
		return
	}
	p.sqlImport = imp
	p.tools = append(p.tools, imp.Tools...)
	for k, v := range imp.Contracts {
		p.contracts[k] = v
	}
	p.drafts = append(p.drafts, imp.Drafts...)
	p.warnings = append(p.warnings, imp.Warnings...)
	p.credentialEnv = append(p.credentialEnv, imp.CredentialEnv...)
}

func (p *plan) applyCLIImport() {
	if strings.TrimSpace(p.opts.CLICommands) == "" {
		p.warnings = append(p.warnings, "no --cli-commands provided; generated cli anchor has no declared commands and baseline tools only")
		return
	}
	imp, err := parseCLIImport(p.opts)
	if err != nil {
		p.importErr = &ExitError{Code: 2, Message: "cli commands: " + err.Error()}
		return
	}
	p.cliImport = imp
	p.tools = append(p.tools, imp.Tools...)
	for k, v := range imp.Contracts {
		p.contracts[k] = v
	}
	p.drafts = append(p.drafts, imp.Drafts...)
	p.warnings = append(p.warnings, imp.Warnings...)
}

func buildPolicyMap(tmpl TemplateSpec, p *plan) map[string]any {
	estopFile := "var/" + p.opts.ID + "-estop.latch"
	auditFile := "var/" + p.opts.ID + "-audit.jsonl"
	if p.tmpl.ID == "ui" {
		estopFile = uiInstallRoot(p) + `\anchor-estop.latch`
		auditFile = uiInstallRoot(p) + `\anchor-audit.jsonl`
	}
	pol := map[string]any{
		"estop_file":      estopFile,
		"audit_file":      auditFile,
		"rate_per_minute": 60,
		"base_url":        p.baseURL,
	}
	keys := []string{"allowed_services", "allowed_paths", "allowed_commands", "allowed_targets", "sql_templates", "allowed_hosts", "allowed_capabilities"}
	for _, k := range keys {
		list := tmpl.PolicyLists[k]
		if list == nil {
			list = []string{}
		}
		if k == "allowed_hosts" && len(p.allowedHosts) > 0 {
			list = append([]string(nil), p.allowedHosts...)
		}
		pol[k] = append([]string(nil), list...)
	}
	if p.sqlImport != nil {
		pol["sql_templates"] = append([]string(nil), p.sqlImport.TemplateIDs...)
		pol["allowed_paths"] = append([]string(nil), p.sqlImport.AllowedPaths...)
	}
	if p.cliImport != nil {
		pol["allowed_commands"] = append([]string(nil), p.cliImport.CommandIDs...)
		pol["allowed_paths"] = append([]string(nil), p.cliImport.ExecDirs...)
	}
	return pol
}

func sortedStrings(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

func contractMapToJSON(c map[string]ToolContract) map[string]any {
	out := map[string]any{}
	for name, tc := range c {
		item := map[string]any{
			"permissions":  tc.Permissions,
			"sensitivity":  tc.Sensitivity,
			"rollback":     tc.Rollback,
			"side_effect":  tc.SideEffect,
			"idempotent":   tc.Idempotent,
			"tool_version": "1.0.0",
			"tags":         tc.Tags,
		}
		if tc.Approval != "" {
			item["approval"] = tc.Approval
		}
		if len(tc.Bounds) > 0 {
			bounds := map[string]any{}
			for k, v := range tc.Bounds {
				bounds[k] = v
			}
			item["bounds"] = bounds
		}
		out[name] = item
	}
	return out
}
