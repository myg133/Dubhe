package governance

import (
	"fmt"
	"strings"

	"agentos/shared/anchorloop"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func sensitivityRankValue(s string) int {
	t := strings.ToUpper(strings.TrimSpace(s))
	if !strings.HasPrefix(t, "S") {
		return 99
	}
	n := 0
	for _, c := range t[1:] {
		if c < '0' || c > '9' {
			return 99
		}
		n = n*10 + int(c-'0')
	}
	return n
}

func ToolIsBoundedLoop(tool *pb.ToolContract) bool {
	return tool != nil && tool.ExecutionPolicy != nil && tool.ExecutionPolicy.ExecutionMode == anchorloop.ExecutionModeBoundedLoop
}

func (g *Governance) validateBoundedTool(in StepInput, tool *pb.ToolContract) error {
	if !ToolIsBoundedLoop(tool) {
		return nil
	}
	if tool.SideEffect == pb.ToolContract_IRREVERSIBLE_WRITE || sensitivityRankValue(tool.Sensitivity) >= 3 {
		return &GateError{Code: anchorloop.ReasonBoundedForbidden, Message: "S3 or irreversible tool cannot enter bounded execution closure"}
	}
	bounds := anchorloop.BoundsFromProto(tool.ExecutionPolicy.Bounds).WithDefaults()
	if err := bounds.ValidateWithinHard(); err != nil {
		return &GateError{Code: "bounded_contract_invalid", Message: err.Error()}
	}
	if g.cfg == nil || g.cfg.Inference.TimeoutMs < 30000 {
		return &GateError{Code: "timeout_alignment_invalid", Message: "core inference timeout must be >= 30000ms for bounded_loop skills"}
	}
	if in.Budget.MaxWallTimeMs > 0 && in.Budget.MaxWallTimeMs < bounds.TimeBudgetMs {
		return &GateError{Code: "timeout_alignment_invalid", Message: fmt.Sprintf("task max_wall_time_ms %d is smaller than anchor time_budget_ms %d", in.Budget.MaxWallTimeMs, bounds.TimeBudgetMs)}
	}
	return nil
}

func boundedToolSummary(tool *pb.ToolContract, params []byte) (string, float64) {
	bounds := anchorloop.DefaultBounds()
	if tool.ExecutionPolicy != nil {
		bounds = anchorloop.BoundsFromProto(tool.ExecutionPolicy.Bounds).WithDefaults()
	}
	rate := anchorloop.DefaultSamplingRateS2
	if tool.ExecutionPolicy != nil && tool.ExecutionPolicy.SamplingRate > 0 {
		rate = tool.ExecutionPolicy.SamplingRate
	}
	actions := []string{}
	evidence := []string{}
	modelRef := ""
	if tool.ExecutionPolicy != nil {
		actions = append(actions, tool.ExecutionPolicy.AllowedActions...)
		evidence = append(evidence, tool.ExecutionPolicy.EvidenceTypes...)
		modelRef = tool.ExecutionPolicy.ModelRef
	}
	if len(actions) == 0 {
		actions = append(actions, anchorloop.DefaultAllowedActions...)
	}
	target := extractStringField(params, "target_process")
	window := extractStringField(params, "window_id")
	summary := fmt.Sprintf(
		"有界执行授权：execution_mode=%s 功能工具=%s 参数摘要=%s 目标进程=%s 窗口=%s 允许动作=%s 预算(步数=%d 动作=%d 字符=%d 重试=%d 时限=%dms 单步=%dms TTL=%dms) 证据=%s 模型=%s 抽检率=%.2f；本审批不为任何 S3/不可逆动作授权（bounded_tool_forbidden）",
		anchorloop.ExecutionModeBoundedLoop, tool.Name, anchorloop.RedactParamsJSON(params), target, window,
		strings.Join(actions, ","), bounds.MaxSteps, bounds.MaxActions, bounds.MaxChars, bounds.MaxRetries,
		bounds.TimeBudgetMs, bounds.StepTimeoutMs, bounds.TTLMs, strings.Join(evidence, ","), modelRef, rate,
	)
	return summary, rate
}

func extractStringField(raw []byte, key string) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return ""
	}
	needle := `"` + key + `":"`
	if i := strings.Index(trimmed, needle); i >= 0 {
		rest := trimmed[i+len(needle):]
		if j := strings.Index(rest, `"`); j >= 0 {
			return rest[:j]
		}
	}
	return ""
}
