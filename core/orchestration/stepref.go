package orchestration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"agentos/core/inference"
)

const maxResultExcerptBytes = 2048

var stepRefTemplatePattern = regexp.MustCompile(`\{\{\s*([^{}]+?)\s*\}\}`)
var stepRefDetectPattern = regexp.MustCompile(`\{\{\s*step\.`)

func boundedResultExcerpt(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxResultExcerptBytes || !json.Valid([]byte(trimmed)) {
		return ""
	}
	return trimmed
}

func reconcileResultExcerpt(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !json.Valid([]byte(trimmed)) {
		return ""
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(trimmed), &doc); err != nil {
		return ""
	}
	if kind, _ := doc["kind"].(string); kind == "command" {
		inner, ok := doc["result_json"].(string)
		if !ok {
			return ""
		}
		return boundedResultExcerpt(inner)
	}
	return boundedResultExcerpt(trimmed)
}

func resolveStepReferences(params json.RawMessage, task *TaskState, current *StepState) (json.RawMessage, bool, error) {
	if len(bytes.TrimSpace(params)) == 0 || !stepRefDetectPattern.Match(params) {
		return params, false, nil
	}
	dec := json.NewDecoder(bytes.NewReader(params))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return nil, false, fmt.Errorf("params not valid JSON: %w", err)
	}
	count := 0
	out, err := resolveRefValue(root, task, current, &count)
	if err != nil {
		return nil, false, err
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, false, err
	}
	return raw, true, nil
}

func resolveRefValue(v any, task *TaskState, current *StepState, count *int) (any, error) {
	switch t := v.(type) {
	case string:
		return resolveRefString(t, task, current, count)
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, item := range t {
			rv, err := resolveRefValue(item, task, current, count)
			if err != nil {
				return nil, fmt.Errorf("param %s: %w", k, err)
			}
			out[k] = rv
		}
		return out, nil
	case []any:
		out := make([]any, 0, len(t))
		for i, item := range t {
			rv, err := resolveRefValue(item, task, current, count)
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

func hasStepToken(tokens []string) bool {
	for _, tok := range tokens {
		if tok == "step" || strings.HasPrefix(tok, "step.") {
			return true
		}
	}
	return false
}

func resolveRefString(s string, task *TaskState, current *StepState, count *int) (any, error) {
	matches := stepRefTemplatePattern.FindAllStringSubmatchIndex(s, -1)
	if len(matches) == 0 {
		if strings.Contains(s, "{{") {
			return nil, fmt.Errorf("malformed step reference template in %q", s)
		}
		return s, nil
	}
	tokens := make([]string, 0, len(matches))
	for _, m := range matches {
		tokens = append(tokens, strings.TrimSpace(s[m[2]:m[3]]))
	}
	if !hasStepToken(tokens) {
		return s, nil
	}
	if leftover := stripMatchedTemplates(s, matches); strings.Contains(leftover, "{{") {
		return nil, fmt.Errorf("malformed template variable in %q", s)
	}
	pure := len(matches) == 1 && matches[0][0] == 0 && matches[0][1] == len(s)
	if pure {
		return resolveStepRefToken(tokens[0], task, current, count)
	}
	var b strings.Builder
	last := 0
	for i, m := range matches {
		b.WriteString(s[last:m[0]])
		val, err := resolveStepRefToken(tokens[i], task, current, count)
		if err != nil {
			return nil, err
		}
		b.WriteString(stringifyStepValue(val))
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String(), nil
}

func stripMatchedTemplates(s string, matches [][]int) string {
	var b strings.Builder
	last := 0
	for _, m := range matches {
		b.WriteString(s[last:m[0]])
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

func resolveStepRefToken(tok string, task *TaskState, current *StepState, count *int) (any, error) {
	ref, err := inference.ParseStepRefToken(tok)
	if err != nil {
		return nil, err
	}
	if ref.Step < 1 || ref.Step > current.Index {
		return nil, fmt.Errorf("step reference %q must target a preceding step", tok)
	}
	*count++
	if *count > inference.MaxStepRefsPerStep {
		return nil, fmt.Errorf("too many step references in one step (max %d)", inference.MaxStepRefsPerStep)
	}
	prior, err := priorSucceededStep(task, ref.Step, current)
	if err != nil {
		return nil, err
	}
	val, err := lookupStepResult(prior.ResultExcerpt, ref.Path)
	if err != nil {
		return nil, fmt.Errorf("step %d result: %w", ref.Step, err)
	}
	if s, ok := val.(string); ok && len(s) > inference.MaxStepRefValueBytes {
		return nil, fmt.Errorf("step %d result value exceeds %d bytes", ref.Step, inference.MaxStepRefValueBytes)
	}
	return val, nil
}

func priorSucceededStep(task *TaskState, stepNum int, current *StepState) (*StepState, error) {
	if task == nil || stepNum-1 < 0 || stepNum-1 >= len(task.Steps) {
		return nil, fmt.Errorf("step %d is not declared", stepNum)
	}
	prior := task.Steps[stepNum-1]
	if prior == nil || prior.Index != stepNum-1 || prior.StepID != fmt.Sprintf("step-%d", stepNum) {
		return nil, fmt.Errorf("step %d is not declared", stepNum)
	}
	if prior.Status != StepSucceeded {
		return nil, fmt.Errorf("step %d has not succeeded", stepNum)
	}
	if strings.TrimSpace(prior.ResultExcerpt) == "" {
		return nil, fmt.Errorf("step %d has no stored result excerpt", stepNum)
	}
	if prior.StepID == current.StepID {
		return nil, fmt.Errorf("step %d cannot reference itself", stepNum)
	}
	return prior, nil
}

func lookupStepResult(excerpt string, path []string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(excerpt))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("result excerpt invalid JSON: %w", err)
	}
	root, ok := doc.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("result excerpt is not a JSON object")
	}
	var cur any = root
	for _, seg := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("field %q not reachable", seg)
		}
		v, exists := m[seg]
		if !exists || v == nil {
			return nil, fmt.Errorf("field %q not found", seg)
		}
		cur = v
	}
	switch v := cur.(type) {
	case string, bool:
		return v, nil
	case json.Number:
		return v, nil
	default:
		return nil, fmt.Errorf("resolved value is not a scalar")
	}
}

func stringifyStepValue(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	case bool:
		if t {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprint(v)
	}
}
