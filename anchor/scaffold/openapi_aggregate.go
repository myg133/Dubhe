package scaffold

import (
	"fmt"
	"sort"
	"strings"
)

const maxAggregateSteps = 12

func tagToken(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
			continue
		}
		if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "tag"
	}
	if out[0] < 'a' || out[0] > 'z' {
		out = "t-" + out
	}
	return out
}

func truncateToken(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return strings.TrimRight(s[:max], "-.")
}

func aggregateSkillID(tag string, index int) string {
	suffix := "-aggregate"
	if index > 1 {
		suffix = fmt.Sprintf("-aggregate-%d", index)
	}
	base := truncateToken(tagToken(tag), 64-len(suffix))
	if base == "" {
		base = "tag"
	}
	return base + suffix
}

func aggregateSensitivity(ops []builtOp) string {
	names := []string{"S0", "S1", "S2", "S3"}
	rank := 0
	for _, b := range ops {
		r := 3
		switch strings.ToUpper(strings.TrimSpace(b.Class.Sensitivity)) {
		case "S0":
			r = 0
		case "S1":
			r = 1
		case "S2":
			r = 2
		}
		if r > rank {
			rank = r
		}
	}
	return names[rank]
}

func aggregateInputsAndSteps(ops []builtOp) (string, []SkillStep, []string) {
	inputs := []string{}
	seenInput := map[string]bool{}
	addInput := func(name string) {
		if name == "" || seenInput[name] {
			return
		}
		seenInput[name] = true
		inputs = append(inputs, "event.payload."+name)
	}
	steps := make([]SkillStep, 0, len(ops))
	tools := []string{}
	seenTool := map[string]bool{}
	for _, b := range ops {
		procParams := map[string]any{}
		paramSet := map[string]bool{}
		for _, p := range b.Op.Params {
			procParams[p.Name] = "{{event.payload." + p.Name + "}}"
			paramSet[p.Name] = true
			addInput(p.Name)
		}
		bodyProps, _ := b.Schema["properties"].(map[string]any)
		bodyNames := make([]string, 0, len(bodyProps))
		for name := range bodyProps {
			if !paramSet[name] {
				bodyNames = append(bodyNames, name)
			}
		}
		sort.Strings(bodyNames)
		for _, name := range bodyNames {
			procParams[name] = "{{event.payload." + name + "}}"
			addInput(name)
		}
		reason := "调用绑定工具读取" + b.ToolName
		impact := "只读，无副作用"
		if !b.Class.ReadOnly {
			reason = "经人工审批后调用绑定工具 " + b.ToolName
			impact = "写操作：需人工审批与幂等键；敏感度确认后方可发布"
		}
		steps = append(steps, SkillStep{Tool: b.ToolName, Params: procParams, Reason: reason, ExpectedImpact: impact})
		if !seenTool[b.ToolName] {
			seenTool[b.ToolName] = true
			tools = append(tools, b.ToolName)
		}
	}
	sort.Strings(tools)
	inputText := "无"
	if len(inputs) > 0 {
		inputText = strings.Join(inputs, "、")
	}
	return inputText, steps, tools
}

func aggregatePermissions(ops []builtOp) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, b := range ops {
		for _, perm := range []string{b.Class.Permission} {
			if perm == "" || seen[perm] {
				continue
			}
			seen[perm] = true
			out = append(out, perm)
		}
	}
	sort.Strings(out)
	return out
}

func aggregateSkillMD(opts Options, tag, inputText string, steps []SkillStep, sensitivity string, readOnly bool) string {
	var b strings.Builder
	b.WriteString("# OpenAPI 导入聚合草稿：" + tag + "\n\n")
	b.WriteString("## 何时使用\n\n按 tag `" + tag + "` 聚合的多步流程草稿；本技能为 OpenAPI 导入自动生成的草稿，人工裁剪并确认前不得发布。\n\n")
	b.WriteString("## 输入\n\n" + inputText + "\n\n")
	b.WriteString("## 流程\n\n")
	for i, s := range steps {
		b.WriteString(fmt.Sprintf("%d. 调用 `%s`，参数来自事件上下文。\n", i+1, s.Tool))
	}
	b.WriteString("\n- 后续步骤的 params 可用 `{{step.<N>.result.<字段>}}` 引用第 N 个前置步骤回执中的标量字段：N 为 1 起的步骤序号且必须小于当前步骤序号，字段路径最多 4 层，单步最多 16 处；本骨架未预置引用，需按真实响应字段人工裁剪。\n")
	b.WriteString("- 每个步骤仍是一次独立工具调用，分别经过敏感度、权限、预算、审批与审计，不因聚合绕过任何关口。\n\n")
	b.WriteString("## 边界\n\n- 仅访问已登记主机白名单 `" + opts.BaseURL + "` 下的路径，不代理任意 URL。\n- 请求超时、响应体上限与重定向禁止跨主机。\n- 敏感度候选为组内最大值 " + sensitivity + "；请按业务后果调整并设置 `sensitivity_confirmed: true`。\n- 写操作必须经过审批与幂等键；无自由命令/脚本；人工确认回滚与影子模式兼容性。\n\n")
	if readOnly {
		b.WriteString("## 只读说明\n\n- 组内全部为只读操作：无审批、无副作用；仍需人工裁剪步骤与参数。\n")
	} else {
		b.WriteString("## 只读说明\n\n- 本聚合草稿含写操作：需人工逐项确认每一步的敏感度、回滚语义与审批要求。\n")
	}
	return b.String()
}

func buildAggregateDraft(opts Options, tag string, index int, ops []builtOp) SkillDraft {
	inputText, steps, tools := aggregateInputsAndSteps(ops)
	permissions := aggregatePermissions(ops)
	sensitivity := aggregateSensitivity(ops)
	readOnly := true
	for _, s := range steps {
		if strings.Contains(s.ExpectedImpact, "写操作") {
			readOnly = false
		}
	}
	sideEffects := "只读：聚合 " + fmt.Sprintf("%d", len(steps)) + " 个绑定工具（READ_ONLY，" + sensitivity + "，无审批、无副作用）；草稿待人工裁剪确认"
	if !readOnly {
		sideEffects = "可逆写：聚合 " + fmt.Sprintf("%d", len(steps)) + " 个绑定工具（含 REVERSIBLE_WRITE，" + sensitivity + "，需人工审批 + 幂等键）；人工确认回滚与影子模式兼容性后再发布"
	}
	toolText := strings.Join(tools, "、")
	summary := "OpenAPI 导入按 tag `" + tag + "` 聚合的多步草稿（" + fmt.Sprintf("%d", len(steps)) + " 步：" + toolText + "）；敏感度取组内最大值 " + sensitivity + "，sensitivity_confirmed=false，人工裁剪确认后方可发布。"
	name := "OpenAPI 聚合草稿：" + tag
	category := tagToken(tag)
	tags := []string{"openapi", "draft", "aggregate"}
	if category != "" {
		tags = append(tags, category)
	}
	return SkillDraft{
		SkillID: aggregateSkillID(tag, index), Version: "1.0.0",
		Name:        truncateRunes(name, 120),
		Purpose:     truncateRunes("按 tag 聚合的 OpenAPI 多步流程草稿："+tag, 300),
		Summary:     truncateRunes(summary, 3500),
		Inputs:      inputText,
		Outputs:     "串联的多个工具返回摘要（每步 status_code、body_sha256、body_bytes 等）与 evidence 字段",
		SideEffects: sideEffects, Permissions: permissions, Sensitivity: sensitivity,
		BoundTools: tools, Category: category, Tags: tags,
		ProcedureSteps: steps,
		SkillMD:        aggregateSkillMD(opts, tag, inputText, steps, sensitivity, readOnly),
		Confirmed:      false, Draft: true,
	}
}

func buildTagAggregateDrafts(opts Options, imp *openAPIImport) ([]SkillDraft, []string) {
	groups := map[string][]builtOp{}
	var tags []string
	for _, b := range imp.Ops {
		if len(b.Op.Tags) == 0 {
			continue
		}
		tag := strings.TrimSpace(b.Op.Tags[0])
		if tag == "" {
			continue
		}
		if _, exists := groups[tag]; !exists {
			tags = append(tags, tag)
		}
		groups[tag] = append(groups[tag], b)
	}
	sort.Strings(tags)
	var out []SkillDraft
	for _, tag := range tags {
		ops := groups[tag]
		if len(ops) < 2 {
			continue
		}
		for start := 0; start < len(ops); start += maxAggregateSteps {
			end := start + maxAggregateSteps
			if end > len(ops) {
				end = len(ops)
			}
			chunk := ops[start:end]
			if len(chunk) < 2 {
				continue
			}
			index := start/maxAggregateSteps + 1
			out = append(out, buildAggregateDraft(opts, tag, index, chunk))
		}
	}
	var warnings []string
	if len(out) > 0 {
		warnings = append(warnings, fmt.Sprintf("openapi aggregate-by-tag generated %d multi-step draft skill(s) with sensitivity_confirmed=false; they are blocked by LINT-10 until confirmed", len(out)))
	}
	return out, warnings
}
