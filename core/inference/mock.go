package inference

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

type Mock struct {
	profile string
}

func NewMock(profile string) *Mock {
	if profile == "" {
		profile = "mock-deterministic-v1"
	}
	return &Mock{profile: profile}
}

func (m *Mock) Name() string         { return "mock" }
func (m *Mock) ModelProfile() string { return m.profile }

type procedureDoc struct {
	Steps []struct {
		Tool           string         `json:"tool"`
		Params         map[string]any `json:"params"`
		Reason         string         `json:"reason"`
		ExpectedImpact string         `json:"expected_impact"`
	} `json:"steps"`
}

var placeholderRe = regexp.MustCompile(`\{\{\s*([^}]+?)\s*\}\}`)

func (m *Mock) Decide(ctx context.Context, req *Request) (*Decision, error) {
	start := time.Now()
	if req == nil || req.Skill == nil {
		return nil, errors.New("mock inference: context packet missing skill document")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var proc procedureDoc
	if strings.TrimSpace(req.Skill.ProcedureJSON) == "" {
		return nil, errors.New("mock inference: skill has no structured procedure_json")
	}
	if err := json.Unmarshal([]byte(req.Skill.ProcedureJSON), &proc); err != nil {
		return nil, fmt.Errorf("mock inference: procedure_json invalid: %w", err)
	}
	allowed := map[string]bool{}
	for _, t := range req.Skill.BoundTools {
		allowed[t] = true
	}
	toolNames := map[string]bool{}
	for _, t := range req.Tools {
		toolNames[t.Name] = true
	}

	vars := map[string]any{
		"event":     req.Event,
		"requester": map[string]any{"sub": req.Requester, "dept_id": req.DeptID},
		"intent":    req.IntentSummary,
		"task_id":   req.TaskID,
		"run_id":    req.RunID,
	}
	profile := strings.TrimSpace(m.profile)
	if strings.TrimSpace(req.ModelProfile) != "" {
		profile = strings.TrimSpace(req.ModelProfile)
	}
	dec := &Decision{
		ModelProfile: profile,
		TokenUsage:   EstimateTokens(req.Skill.Content) + EstimateTokens(req.Skill.ProcedureJSON) + 64,
		CostUsd:      0,
	}
	for i, s := range proc.Steps {
		if s.Tool == "" {
			return nil, fmt.Errorf("mock inference: step %d missing tool", i+1)
		}
		if !allowed[s.Tool] {
			return nil, fmt.Errorf("mock inference: step %d tool %q not bound to skill %s", i+1, s.Tool, req.Skill.SkillID)
		}
		if !toolNames[s.Tool] {
			return nil, fmt.Errorf("mock inference: step %d tool %q not in tool contracts", i+1, s.Tool)
		}
		rendered := map[string]any{}
		for k, v := range s.Params {
			rv, err := renderValue(v, vars, i)
			if err != nil {
				return nil, fmt.Errorf("mock inference: step %d param %s: %w", i+1, k, err)
			}
			rendered[k] = rv
		}
		reason := s.Reason
		if reason == "" {
			reason = "按照 skill " + req.Skill.SkillID + " 的流程执行"
		}
		dec.Steps = append(dec.Steps, PlannedStep{
			ToolName:       s.Tool,
			Params:         rendered,
			Reason:         reason,
			ExpectedImpact: s.ExpectedImpact,
		})
	}
	dec.Summary = fmt.Sprintf("mock 推理依据 skill %s@%s 产出 %d 个步骤", req.Skill.SkillID, req.Skill.Version, len(dec.Steps))
	if req.StreamDisplay != nil {
		req.StreamDisplay(dec.Summary)
	}
	dec.LatencyMs = time.Since(start).Milliseconds()
	return dec, nil
}

func renderValue(v any, vars map[string]any, priorSteps int) (any, error) {
	switch t := v.(type) {
	case string:
		return renderString(t, vars, priorSteps)
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, vv := range t {
			rv, err := renderValue(vv, vars, priorSteps)
			if err != nil {
				return nil, err
			}
			out[k] = rv
		}
		return out, nil
	case []any:
		out := make([]any, 0, len(t))
		for i, vv := range t {
			rv, err := renderValue(vv, vars, priorSteps)
			if err != nil {
				return nil, fmt.Errorf("index %d: %w", i, err)
			}
			out = append(out, rv)
		}
		return out, nil
	default:
		return v, nil
	}
}

func renderString(s string, vars map[string]any, priorSteps int) (any, error) {
	matches := placeholderRe.FindAllStringSubmatchIndex(s, -1)
	if len(matches) == 0 {
		return s, nil
	}

	if len(matches) == 1 && matches[0][0] == 0 && matches[0][1] == len(s) {
		path := strings.TrimSpace(s[matches[0][2]:matches[0][3]])
		return renderPlaceholder(path, vars, priorSteps)
	}
	var b strings.Builder
	last := 0
	for _, m := range matches {
		b.WriteString(s[last:m[0]])
		path := strings.TrimSpace(s[m[2]:m[3]])
		val, err := renderPlaceholder(path, vars, priorSteps)
		if err != nil {
			return nil, err
		}
		b.WriteString(stringify(val))
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String(), nil
}

func renderPlaceholder(path string, vars map[string]any, priorSteps int) (any, error) {
	if path == "step" || strings.HasPrefix(path, "step.") {
		ref, err := ParseStepRefToken(path)
		if err != nil {
			return nil, err
		}
		if ref.Step > priorSteps {
			return nil, fmt.Errorf("step reference %q must target a preceding step 1..%d", path, priorSteps)
		}
		return CanonicalStepRef(ref), nil
	}
	val, ok := lookupPath(vars, path)
	if !ok {
		return nil, fmt.Errorf("unresolved placeholder {{%s}}", path)
	}
	return val, nil
}

func lookupPath(root map[string]any, path string) (any, bool) {
	var cur any = root
	for _, seg := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		v, exists := m[seg]
		if !exists || v == nil {
			return nil, false
		}
		cur = v
	}
	return cur, true
}

func stringify(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		if t == float64(int64(t)) {
			return fmt.Sprintf("%d", int64(t))
		}
		return fmt.Sprintf("%g", t)
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}
