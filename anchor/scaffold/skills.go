package scaffold

import (
	"encoding/json"
	"fmt"
	"strings"
)

func normalizeDraftSkillIDs(drafts []SkillDraft) []SkillDraft {
	used := map[string]bool{"health": true, "status": true, "list": true}
	out := make([]SkillDraft, 0, len(drafts))
	for _, d := range drafts {
		id := d.SkillID
		if used[id] {
			n := 2
			for used[fmt.Sprintf("%s_%d", id, n)] {
				n++
			}
			id = fmt.Sprintf("%s_%d", id, n)
		}
		used[id] = true
		d.SkillID = id
		out = append(out, d)
	}
	return out
}

func buildManifestMap(p *plan, d SkillDraft) map[string]any {
	m := map[string]any{
		"skill_id":              d.SkillID,
		"version":               d.Version,
		"name":                  d.Name,
		"purpose":               d.Purpose,
		"summary":               d.Summary,
		"inputs":                d.Inputs,
		"outputs":               d.Outputs,
		"side_effects":          d.SideEffects,
		"system":                p.system,
		"permissions":           d.Permissions,
		"sensitivity":           d.Sensitivity,
		"sensitivity_confirmed": d.Confirmed,
		"bound_mcp_server":      p.mcpServerName,
		"bound_tools":           d.BoundTools,
		"category":              d.Category,
		"tags":                  d.Tags,
		"procedure_file":        "procedure.json",
	}
	if len(d.AllowedProcesses) > 0 {
		m["allowed_processes"] = append([]string(nil), d.AllowedProcesses...)
	}
	if d.Approval != "" {
		m["approval"] = d.Approval
	}
	if len(d.Bounds) > 0 {
		bounds := map[string]any{}
		for k, v := range d.Bounds {
			bounds[k] = v
		}
		m["bounds"] = bounds
	}
	if d.Draft {
		m["status"] = "draft"
	} else {
		m["status"] = "active"
	}
	return m
}

func buildProcedureMap(p *plan, d SkillDraft) map[string]any {
	if len(d.ProcedureSteps) > 0 {
		steps := make([]any, 0, len(d.ProcedureSteps))
		for _, s := range d.ProcedureSteps {
			params := s.Params
			if params == nil {
				params = map[string]any{}
			}
			steps = append(steps, map[string]any{
				"tool": s.Tool, "params": params,
				"reason": s.Reason, "expected_impact": s.ExpectedImpact,
			})
		}
		return map[string]any{"steps": steps}
	}
	tool := ""
	if len(d.BoundTools) > 0 {
		tool = d.BoundTools[0]
	}
	params := d.ProcedureParams
	if params == nil {
		params = map[string]any{}
	}
	impact := "只读，无副作用"
	reason := "调用绑定工具读取" + tool
	if strings.Contains(d.SideEffects, "可逆写") || strings.Contains(d.SideEffects, "不可逆写") {
		impact = "写操作：需人工审批与幂等键；敏感度确认后方可发布"
		reason = "经人工审批后调用绑定工具 " + tool
	}
	return map[string]any{
		"steps": []any{
			map[string]any{
				"tool": tool, "params": params,
				"reason": reason, "expected_impact": impact,
			},
		},
	}
}

func addSkillFiles(files map[string][]byte, p *plan) error {
	for _, d := range p.baseline {
		if err := addOneSkill(files, p, d); err != nil {
			return err
		}
	}
	for _, d := range p.drafts {
		if err := addOneSkill(files, p, d); err != nil {
			return err
		}
	}
	return nil
}

func addOneSkill(files map[string][]byte, p *plan, d SkillDraft) error {
	base := fmt.Sprintf("skills/%s/%s/", d.SkillID, d.Version)
	manifestRaw, err := json.MarshalIndent(buildManifestMap(p, d), "", "  ")
	if err != nil {
		return err
	}
	procRaw, err := json.MarshalIndent(buildProcedureMap(p, d), "", "  ")
	if err != nil {
		return err
	}
	files[base+"manifest.json"] = append(manifestRaw, '\n')
	files[base+"procedure.json"] = append(procRaw, '\n')
	md := d.SkillMD
	if !strings.HasSuffix(md, "\n") {
		md += "\n"
	}
	files[base+"SKILL.md"] = []byte(md)
	return nil
}
