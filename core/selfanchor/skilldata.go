package selfanchor

import (
	"sort"

	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func (a *Anchor) toolSchemas(names []string) []*pb.ToolSchema {
	out := make([]*pb.ToolSchema, 0, len(names))
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	for _, name := range sorted {
		c := a.tools[name]
		if c == nil {
			continue
		}
		out = append(out, &pb.ToolSchema{
			Name: c.Name, Description: c.Description, InputSchema: c.InputSchema, OutputSchema: c.OutputSchema,
			SideEffect: c.SideEffect.String(), Permissions: append([]string(nil), c.Permissions...),
			Sensitivity: c.Sensitivity, Idempotent: c.Idempotent, Rollback: c.Rollback,
			CompensationTool: c.CompensationTool,
		})
	}
	return out
}

func (a *Anchor) addSkill(def *skillDef, content, procedure string, bound []string, permissions []string, sideEffects, inputs, outputs string, triggers []string) {
	def.Doc.SkillId = def.Summary.SkillId
	def.Doc.Version = def.Summary.Version
	def.Doc.Content = content
	def.Doc.ProcedureJson = procedure
	def.Doc.Tools = a.toolSchemas(bound)
	def.Doc.FileDigests = []*pb.FileDigest{
		{Path: "SKILL.md", Sha256: sign.FileSHA256Hex([]byte(content)), Size: int64(len(content))},
		{Path: "procedure.json", Sha256: sign.FileSHA256Hex([]byte(procedure)), Size: int64(len(procedure))},
	}
	def.Doc.Digest = sign.PackageDigest(def.Doc.FileDigests)
	def.Doc.Found = true
	def.Summary.SkillId = def.Doc.SkillId
	def.Summary.Version = def.Doc.Version
	def.Summary.Digest = def.Doc.Digest
	def.Summary.Found = true
	def.Summary.BoundMcpServer = "selfops"
	def.Summary.BoundTools = append([]string(nil), bound...)
	def.Summary.Permissions = append([]string(nil), permissions...)
	def.Summary.Sensitivity = "S1"
	def.Summary.System = "agent-os-runtime"
	def.Summary.SideEffects = sideEffects
	def.Summary.Inputs = inputs
	def.Summary.Outputs = outputs
	def.Summary.Category = "self-operations"
	def.Summary.Tags = []string{"self", "runtime"}
	def.Summary.Triggers = append([]string(nil), triggers...)
}

func (a *Anchor) buildSkills() {
	readContent := `# self-ops

Agent OS 自身运行时只读巡检流程（内置自锚，托管自身足印，不触碰宿主操作系统）。

边界：只能读取 Agent OS 自身运行时状态、配置的运行时进程、数据目录磁盘水位与存储库大小；不读业务数据，不输出密钥、私钥、DSN 或令牌。
`
	readProcedure := `{"steps":[{"tool":"selfops.status","params":{},"reason":"读取 Agent OS 自身运行时状态与组件健康摘要","expected_impact":"只读，无副作用"},{"tool":"selfops.processes","params":{},"reason":"核对配置的 Agent OS 运行时进程存活状态","expected_impact":"只读，无副作用"},{"tool":"selfops.disk","params":{},"reason":"检查数据目录卷水位、目录占用与存储库大小","expected_impact":"只读，无副作用"}]}`
	read := &skillDef{Summary: &pb.SkillSummary{
		SkillId: SkillReadID, Version: SkillVersion,
		Summary:  "只读查看 Agent OS 自身运行时足印：自身状态、配置的运行时进程、数据目录卷水位与存储库大小，适用于自锚异常事件与只读巡检任务。",
		Triggers: []string{"self.process.unavailable", "self.port.unhealthy", "self.disk.watermark", "self.log.growth_anomaly", "self.cert.expiring", "self.store.pressure", "self.store.unavailable"},
	}, Doc: &pb.SkillDocument{}}
	a.addSkill(read, readContent, readProcedure,
		[]string{ToolStatus, ToolProcesses, ToolDisk},
		[]string{"selfops.read"},
		"只读，无副作用",
		"可选 event.entity_id、event.event_type 与事件 payload",
		"Agent OS 自身运行时状态摘要、运行时进程列表、磁盘水位与存储库大小",
		read.Summary.Triggers,
	)

	restartContent := `# self-ops-restart

Agent OS 自身运行时受控自重启流程（内置自锚）。只有经人工审批且带幂等键的命令才能触发，平台固定目标仅为 agentd；重启前先写持久化幂等记录，重启后启动恢复补全签名回执并由对账收敛。
`
	restartProcedure := `{"steps":[{"tool":"selfops.status","params":{},"reason":"重启前记录自身运行时状态与启动标识","expected_impact":"只读，无副作用"},{"tool":"selfops.restart_runtime","params":{"target":"agentd","reason":"受控自重启：按审批执行运行时重启并由启动恢复对账"},"reason":"经审批执行 agentd 受控自重启","expected_impact":"可逆写：短暂中断星核运行时，在途任务由 Temporal 恢复，未闭环步骤按 MS-02 对账；需要审批与幂等键"},{"tool":"selfops.status","params":{},"reason":"重启后核对自身运行时状态与新启动标识","expected_impact":"只读，无副作用"}]}`
	restart := &skillDef{Summary: &pb.SkillSummary{
		SkillId: SkillRestartID, Version: SkillVersion,
		Summary:  "受控重启 Agent OS 自身运行时（平台固定目标 agentd）：写前落盘幂等记录、启动恢复补全签名回执、同键重放与对账，结果不明进入结果待确认；必须经既有关口人工审批。",
		Triggers: []string{"self.runtime.restart"},
	}, Doc: &pb.SkillDocument{}}
	a.addSkill(restart, restartContent, restartProcedure,
		[]string{ToolStatus, ToolRestart},
		[]string{"selfops.read", "selfops.restart"},
		"可逆写：仅 selfops.restart_runtime（平台固定目标 agentd），需人工审批与幂等键；不提供 shell、任意路径或任意服务名",
		"可选 reason（≤200 字符）",
		"重启前后自身运行时状态、重启幂等记录与签名回执",
		restart.Summary.Triggers,
	)

	a.skills = map[string]*skillDef{SkillReadID: read, SkillRestartID: restart}
	a.skillsByID = map[string]map[string]*skillDef{
		SkillReadID:    {SkillVersion: read},
		SkillRestartID: {SkillVersion: restart},
	}
}
