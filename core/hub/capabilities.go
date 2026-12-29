package hub

import (
	"context"
	"sort"
	"strings"

	"agentos/core/governance"
	"agentos/core/registry"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func (s *Service) QueryRegistry(ctx context.Context, ident Identity) (map[string]any, *HubError) {
	tps := []map[string]any{}
	for _, info := range s.d.Reg.All() {
		tools := []map[string]any{}
		for _, t := range info.Manifest.GetTools() {
			tools = append(tools, map[string]any{
				"name": t.Name, "description": t.Description, "side_effect": t.SideEffect.String(),
				"sensitivity": t.Sensitivity, "permissions": t.Permissions, "idempotent": t.Idempotent,
				"rollback": t.Rollback, "input_schema": t.InputSchema,
			})
		}
		sort.Slice(tools, func(i, j int) bool { return tools[i]["name"].(string) < tools[j]["name"].(string) })
		skills := []map[string]any{}
		for _, sk := range info.Skills {
			skills = append(skills, map[string]any{
				"skill_id": sk.SkillId, "name": sk.Name, "version": sk.Version, "purpose": sk.Purpose,
				"system": sk.System, "permissions": sk.Permissions, "sensitivity": sk.Sensitivity,
				"bound_mcp_server": sk.BoundMcpServer, "bound_tools": sk.BoundTools, "digest": sk.Digest,
				"history_versions": sk.HistoryVersions,
			})
		}
		sources := []string{}
		for _, es := range info.EventSources {
			sources = append(sources, es.Source)
		}
		tps = append(tps, map[string]any{
			"touchpoint_id": info.TouchpointID, "manifest_version": info.ManifestVersion,
			"owner_dept": info.OwnerDept, "scope": info.Scope, "connected": info.Connected,
			"kind": info.Kind, "builtin": info.Builtin, "quarantined": info.Quarantined,
			"quarantine_reason": info.QuarantineReason, "quarantined_at_ms": info.QuarantinedAtMs,
			"connection_id": info.ConnectionID, "warnings": info.Warnings,
			"tools": tools, "skills": skills, "event_sources": sources,
		})
	}
	return map[string]any{"touchpoints": tps, "touchpoint_access": s.touchpointAccess()}, nil
}

func capabilitySkills(info *registry.TouchpointInfo) []*pb.SkillIndex {
	if info == nil {
		return nil
	}
	var list []*pb.SkillIndex
	if len(info.Skills) > 0 {
		list = append(list, info.Skills...)
	} else if info.Manifest != nil {
		list = append(list, info.Manifest.GetSkills()...)
	}
	out := make([]*pb.SkillIndex, 0, len(list))
	for _, sk := range list {
		if sk != nil {
			out = append(out, sk)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].SkillId != out[j].SkillId {
			return out[i].SkillId < out[j].SkillId
		}
		return out[i].Version < out[j].Version
	})
	return out
}

func capabilityTools(info *registry.TouchpointInfo) []*pb.ToolContract {
	if info == nil {
		return nil
	}
	byName := map[string]*pb.ToolContract{}
	for name, t := range info.Tools {
		if t == nil {
			continue
		}
		key := t.Name
		if key == "" {
			key = name
		}
		byName[key] = t
	}
	if len(byName) == 0 && info.Manifest != nil {
		for _, t := range info.Manifest.GetTools() {
			if t != nil && t.Name != "" {
				byName[t.Name] = t
			}
		}
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]*pb.ToolContract, 0, len(names))
	for _, name := range names {
		out = append(out, byName[name])
	}
	return out
}

func capabilityFoldMatch(q string, values ...string) bool {
	if q == "" {
		return true
	}
	for _, v := range values {
		if v != "" && strings.Contains(strings.ToLower(v), q) {
			return true
		}
	}
	return false
}

func capabilitySkillMatches(sk *pb.SkillIndex, q string, trimmed bool) bool {
	if q == "" {
		return true
	}
	if capabilityFoldMatch(q, sk.SkillId, sk.Name) {
		return true
	}
	if trimmed {
		return false
	}
	if capabilityFoldMatch(q, sk.Purpose, sk.System, sk.BoundMcpServer, sk.Category, sk.Digest) {
		return true
	}
	for _, v := range sk.BoundTools {
		if capabilityFoldMatch(q, v) {
			return true
		}
	}
	for _, v := range sk.Tags {
		if capabilityFoldMatch(q, v) {
			return true
		}
	}
	for _, v := range sk.Triggers {
		if capabilityFoldMatch(q, v) {
			return true
		}
	}
	return false
}

func capabilityToolMatches(t *pb.ToolContract, q string, trimmed bool) bool {
	if q == "" {
		return true
	}
	if capabilityFoldMatch(q, t.Name) {
		return true
	}
	if trimmed {
		return false
	}
	if capabilityFoldMatch(q, t.Description, t.McpServer, t.McpToolName, t.ToolVersion, t.CompensationTool) {
		return true
	}
	for _, v := range t.Tags {
		if capabilityFoldMatch(q, v) {
			return true
		}
	}
	return false
}

func (s *Service) QueryCapabilities(ctx context.Context, ident Identity, filter CapabilityFilter) (map[string]any, *HubError) {
	if s.d.Reg == nil {
		return nil, NewError(CodeStreamUnavailable, "runtime registry unavailable")
	}
	typ := strings.ToLower(strings.TrimSpace(filter.Type))
	if typ != "" && typ != "skill" && typ != "tool" {
		return nil, Errorf(CodeUnsupportedType, "invalid capabilities type %q", filter.Type)
	}
	q := strings.ToLower(strings.TrimSpace(filter.Query))
	priv := hasAnyRole(ident.Roles, s.readRoles())
	infos := s.d.Reg.All()
	sort.SliceStable(infos, func(i, j int) bool {
		if infos[i] == nil || infos[j] == nil {
			return infos[j] == nil
		}
		return infos[i].TouchpointID < infos[j].TouchpointID
	})
	capabilities := []map[string]any{}
	totalTP, totalSkills, totalTools, trimmedSkills, trimmedTools := 0, 0, 0, 0, 0
	for _, info := range infos {
		if info == nil || !info.Connected {
			continue
		}
		if !priv && (info.OwnerDept == "" || info.OwnerDept != ident.DeptID) {
			continue
		}
		skills := []map[string]any{}
		tools := []map[string]any{}
		if typ == "" || typ == "skill" {
			for _, sk := range capabilitySkills(info) {
				if !governance.PermissionSatisfied(ident.Scope, sk.Permissions) {
					continue
				}
				sens := sk.Sensitivity
				if sens == "" {
					sens = registry.DefaultSensitivity
				}
				trimmed := !sensitivityAllowed(ident.MaxSensitivity, sens)
				if !capabilitySkillMatches(sk, q, trimmed) {
					continue
				}
				if trimmed {
					trimmedSkills++
					skills = append(skills, map[string]any{
						"skill_id": sk.SkillId, "name": sk.Name, "version": sk.Version,
						"sensitivity": sens, "trimmed": true,
					})
					continue
				}
				item := map[string]any{
					"skill_id": sk.SkillId, "name": sk.Name, "version": sk.Version, "purpose": sk.Purpose,
					"system": sk.System, "permissions": sk.Permissions, "sensitivity": sens,
					"bound_mcp_server": sk.BoundMcpServer, "bound_tools": sk.BoundTools, "digest": sk.Digest,
				}
				if sk.Category != "" {
					item["category"] = sk.Category
				}
				if len(sk.Tags) > 0 {
					item["tags"] = sk.Tags
				}
				if len(sk.Triggers) > 0 {
					item["triggers"] = sk.Triggers
				}
				skills = append(skills, item)
			}
		}
		if typ == "" || typ == "tool" {
			for _, t := range capabilityTools(info) {
				if !governance.PermissionSatisfied(ident.Scope, t.Permissions) {
					continue
				}
				sens := t.Sensitivity
				if sens == "" {
					sens = registry.DefaultSensitivity
				}
				trimmed := !sensitivityAllowed(ident.MaxSensitivity, sens)
				if !capabilityToolMatches(t, q, trimmed) {
					continue
				}
				if trimmed {
					trimmedTools++
					tools = append(tools, map[string]any{
						"name": t.Name, "sensitivity": sens, "trimmed": true,
					})
					continue
				}
				item := map[string]any{
					"name": t.Name, "description": t.Description, "side_effect": t.SideEffect.String(),
					"sensitivity": sens, "permissions": t.Permissions, "idempotent": t.Idempotent,
					"rollback": t.Rollback, "input_schema": t.InputSchema,
				}
				if t.ToolVersion != "" {
					item["tool_version"] = t.ToolVersion
				}
				if len(t.Tags) > 0 {
					item["tags"] = t.Tags
				}
				if t.CompensationTool != "" {
					item["compensation_tool"] = t.CompensationTool
				}
				tools = append(tools, item)
			}
		}
		if len(skills) == 0 && len(tools) == 0 {
			continue
		}
		totalTP++
		totalSkills += len(skills)
		totalTools += len(tools)
		entry := map[string]any{"touchpoint_id": info.TouchpointID, "owner_dept": info.OwnerDept}
		if typ == "" || typ == "skill" {
			entry["skills"] = skills
		}
		if typ == "" || typ == "tool" {
			entry["tools"] = tools
		}
		capabilities = append(capabilities, entry)
	}
	out := map[string]any{
		"generated_at_ms": s.nowMs(),
		"capabilities":    capabilities,
		"counts": map[string]any{
			"touchpoints": totalTP, "skills": totalSkills, "tools": totalTools,
			"trimmed_skills": trimmedSkills, "trimmed_tools": trimmedTools,
		},
		"read_only": true,
		"source":    "runtime_registry",
	}
	if typ != "" {
		out["type"] = typ
	}
	if q != "" {
		out["q"] = filter.Query
	}
	return out, nil
}

type CapabilityFilter struct {
	Query string
	Type  string
}
