package bridge

import (
	"sort"

	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type skillDef struct {
	Summary *pb.SkillSummary
	Doc     *pb.SkillDocument
}

func (b *Bridge) buildTool() *pb.ToolContract {
	return &pb.ToolContract{
		Name:         ToolDelegate,
		Description:  "经星桥把任务委托给对端星核（目标技能需在对端委托白名单内；对端以本地治理与审批执行并回传结果回执，发起核对账）",
		InputSchema:  `{"type":"object","properties":{"peer_id":{"type":"string"},"target_skill":{"type":"string"},"target_version":{"type":"string"},"intent":{"type":"string"},"context":{"type":"object"}},"required":["peer_id","target_skill","intent"],"additionalProperties":false}`,
		OutputSchema: `{"type":"object"}`,
		SideEffect:   pb.ToolContract_REVERSIBLE_WRITE,
		Permissions:  []string{"bridge.delegate"},
		Sensitivity:  "S1",
		Idempotent:   true,
		Rollback:     "可逆写：跨核委派在目标核隔离/失败或超时未执行时收敛为失败；已在目标核执行的副作用由目标核本地治理与对账处置，不自动二次委托",
		McpServer:    "bridge",
		McpToolName:  ToolDelegate,
		ToolVersion:  "1.0.0",
		Tags:         []string{"bridge", "delegate", "write"},
	}
}

func (b *Bridge) toolSchemas(bound []string, tool *pb.ToolContract) []*pb.ToolSchema {
	sorted := append([]string(nil), bound...)
	sort.Strings(sorted)
	out := make([]*pb.ToolSchema, 0, len(sorted))
	for _, name := range sorted {
		if tool == nil || tool.Name != name {
			continue
		}
		out = append(out, &pb.ToolSchema{
			Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema, OutputSchema: tool.OutputSchema,
			SideEffect: tool.SideEffect.String(), Permissions: append([]string(nil), tool.Permissions...),
			Sensitivity: tool.Sensitivity, Idempotent: tool.Idempotent, Rollback: tool.Rollback,
		})
	}
	return out
}

func (b *Bridge) buildSkill(tool *pb.ToolContract) *skillDef {
	content := `# bridge-delegate

星桥跨核委托流程（内置桥触点）。本 skill 只负责把任务经星桥委托给对端星核；实际执行由对端星核按本地治理、审批与星锚完成。

## 何时使用

当任务需要由另一个星核（对端星核）执行，且对端能力目录中存在目标技能时使用。

## 输入（来自意图上下文 event.payload）

- peer_id：对端桥身份（peers 配置中的 peer_id）
- target_skill：对端可被委托的技能 ID（须在对端 delegate_allowed_skills 白名单内）
- intent：给对端的任务意图文本
- context：可选，目标技能所需的结构化上下文（例如 alert_id、ticket_id）

## 流程

1. 调用 bridge.delegate，参数必须且只需包含 peer_id、target_skill、intent，以及可选的 context。
2. 发起核审批通过后，星桥把委托送达对端；对端受理为本地任务并完成它自己的审批与执行。
3. 对端终态后，星桥把结果以签名回执回传给发起核，由发起核对账并完成任务。

边界：不得把用户令牌、审批凭证或密钥放入委托内容；委托能否执行由对端治理决定，发起核不能代替对端审批。
`
	procedure := `{"steps":[{"tool":"bridge.delegate","params":{"peer_id":"{{event.payload.peer_id}}","target_skill":"{{event.payload.target_skill}}","intent":"{{event.payload.intent}}","context":"{{event.payload}}"},"reason":"经星桥把任务委托给对端星核，由对端按本地治理与审批执行","expected_impact":"跨核任务委托：发起核审批后经星桥送达目标核；目标核受理并完成自身审批与执行，回执经星桥回传并对账"}]}`
	digests := []*pb.FileDigest{
		{Path: "SKILL.md", Sha256: sign.FileSHA256Hex([]byte(content)), Size: int64(len(content))},
		{Path: "procedure.json", Sha256: sign.FileSHA256Hex([]byte(procedure)), Size: int64(len(procedure))},
	}
	digest := sign.PackageDigest(digests)
	summary := &pb.SkillSummary{
		SkillId: SkillDelegateID, Version: SkillDelegateVersion,
		Summary:        "经星桥把任务委托给对端星核：发起核审批后送达、目标核按本地治理与审批执行、回执回传并对账。",
		Inputs:         "event.payload.peer_id、event.payload.target_skill、event.payload.intent、可选 context",
		Outputs:        "跨核委托结果摘要与签名回执（远端任务/审批/回执引用）",
		SideEffects:    "可逆写：bridge.delegate 需发起核人工审批与幂等键；目标核执行其本地治理与审批；失败/隔离/超时按对账收敛，不自动二次委托",
		BoundMcpServer: "bridge",
		BoundTools:     []string{ToolDelegate},
		Digest:         digest,
		Found:          true,
		System:         "agent-os-bridge",
		Permissions:    []string{"bridge.delegate"},
		Sensitivity:    "S1",
		Category:       "bridge",
		Tags:           []string{"bridge", "delegate"},
		Triggers:       []string{"委派", "星桥", "跨核", "bridge"},
	}
	doc := &pb.SkillDocument{
		SkillId: SkillDelegateID, Version: SkillDelegateVersion, Content: content, ProcedureJson: procedure,
		Tools: b.toolSchemas([]string{ToolDelegate}, tool), FileDigests: digests, Digest: digest, Found: true,
	}
	return &skillDef{Summary: summary, Doc: doc}
}

func (b *Bridge) buildManifest(tool *pb.ToolContract) *pb.CapabilityManifest {
	skills := make([]*pb.SkillIndex, 0, len(b.skills))
	def := b.skills[SkillDelegateID]
	if def != nil {
		skills = append(skills, &pb.SkillIndex{
			SkillId: def.Summary.SkillId, Name: "星桥跨核任务委托", Version: def.Summary.Version,
			Purpose: def.Summary.Summary, System: def.Summary.System, Permissions: def.Summary.Permissions,
			Sensitivity: def.Summary.Sensitivity, BoundMcpServer: def.Summary.BoundMcpServer,
			BoundTools: def.Summary.BoundTools, Digest: def.Summary.Digest,
			Category: "bridge", Tags: []string{"bridge", "delegate"}, Triggers: def.Summary.Triggers,
		})
	}
	events := []*pb.EventSource{{
		Source: EventSourcePeer, SchemaId: "bridge.peer.status", SchemaVersion: "1",
		Description:     "星桥对端连接状态迁移（connected/disconnected/quarantined/unquarantined）",
		PriorityDefault: "NORMAL", SensitivityDefault: "S1", EstimatedEventsPerMin: 1,
		LocalProcessing: "builtin star-bridge peer health and quarantine transitions",
	}}
	return &pb.CapabilityManifest{
		TouchpointId: b.bc.TouchpointID, OwnerDept: b.bc.OwnerDept, Scope: b.bc.Scope,
		ProtocolVersion: "tp.v1", Description: "Agent OS built-in star bridge (horizontal touchpoint)",
		Tools: []*pb.ToolContract{tool}, Skills: skills, Events: events,
		Connection: &pb.ConnectionInfo{Transport: "builtin-inproc", Endpoint: "core://bridge", Sla: "builtin", EstimatedEventsPerMin: 1},
	}
}
