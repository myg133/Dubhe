package ir

import (
	"context"
	"strings"
	"time"
)

const (
	refStatic = iota
	refInput
	refStep
)

type inputRef struct {
	Kind int
	Name string
	Step string
	Path []string
}

func parseInputRef(raw string) (inputRef, error) {
	if strings.HasPrefix(raw, "$input.") {
		name := raw[len("$input."):]
		if name == "" || strings.ContainsAny(name, " \t\r\n") {
			return inputRef{}, fail("ir_error", "invalid input reference")
		}
		return inputRef{Kind: refInput, Name: name}, nil
	}
	if strings.HasPrefix(raw, "$steps.") {
		return parseStepRef(raw[len("$steps."):])
	}
	if len(raw) > 4096 || strings.ContainsAny(raw, "\x00\r\n") {
		return inputRef{}, fail("ir_error", "invalid static value")
	}
	return inputRef{Kind: refStatic, Name: raw}, nil
}

func parseStepRef(rest string) (inputRef, error) {
	parts := strings.Split(rest, ".")
	if len(parts) < 4 || parts[0] == "" || parts[1] != "response" || parts[2] != "body" {
		return inputRef{}, fail("ir_error", "invalid step reference")
	}
	path := make([]string, 0, len(parts)-1)
	for _, p := range parts[1:] {
		if p == "" {
			return inputRef{}, fail("ir_error", "invalid step reference path")
		}
		path = append(path, p)
	}
	return inputRef{Kind: refStep, Step: parts[0], Path: path}, nil
}

func (w *workflowExec) run(ctx context.Context, args map[string]any, resolve CredentialResolver) (map[string]any, error) {
	inputObj := map[string]any{}
	for k, v := range args {
		inputObj[k] = v
	}
	for _, in := range w.workflow.Inputs {
		if _, ok := inputObj[in.Name]; !ok && in.Default != nil {
			inputObj[in.Name] = in.Default
		}
	}
	order, err := workflowOrder(w.workflow)
	if err != nil {
		return nil, err
	}
	if len(order) > w.maxSteps {
		return nil, fail("ir_error", "workflow step budget exceeded")
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(w.http.timeoutMs)*time.Millisecond)
	defer cancel()
	results := make([]map[string]any, 0, len(order))
	stepOutputs := map[string]any{}
	for _, step := range order {
		res, serr := w.runStep(runCtx, step, inputObj, stepOutputs, resolve)
		if serr != nil {
			return nil, serr
		}
		stepOutputs[step.Name] = map[string]any{
			"response": map[string]any{"status": res.Status, "body": res.Body, "body_present": res.HasBody},
		}
		results = append(results, map[string]any{
			"name": step.Name, "endpoint": step.Endpoint, "status": res.Status,
			"body": res.Body, "body_present": res.HasBody,
		})
		if res.Status >= 400 {
			return nil, fail("workflow_step_failed", "step %q returned %d", step.Name, res.Status)
		}
	}
	var outputs any
	outputsPresent := false
	if len(results) > 0 {
		last := results[len(results)-1]
		outputs = last["body"]
		outputsPresent, _ = last["body_present"].(bool)
	}
	return map[string]any{"status": "ok", "steps": results, "outputs": outputs, "outputs_present": outputsPresent}, nil
}

func (w *workflowExec) runStep(ctx context.Context, step *WorkflowStep, inputObj map[string]any, stepOutputs map[string]any, resolve CredentialResolver) (*httpCallResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, fail("tool_timeout", "workflow timed out")
	}
	ep, ok := w.lookupEndpoint(step.Endpoint)
	if !ok {
		return nil, fail("ir_error", "unknown endpoint %q", step.Endpoint)
	}
	pathParams, err := resolveMap(step.Inputs.PathParams, inputObj, stepOutputs)
	if err != nil {
		return nil, fail("workflow_input_invalid", "step %q: %s", step.Name, err.Error())
	}
	query, err := resolveMap(step.Inputs.Query, inputObj, stepOutputs)
	if err != nil {
		return nil, fail("workflow_input_invalid", "step %q: %s", step.Name, err.Error())
	}
	headers, err := resolveMap(step.Inputs.Headers, inputObj, stepOutputs)
	if err != nil {
		return nil, fail("workflow_input_invalid", "step %q: %s", step.Name, err.Error())
	}
	body, err := resolveBody(step.Inputs.Body, inputObj, stepOutputs)
	if err != nil {
		return nil, fail("workflow_input_invalid", "step %q: %s", step.Name, err.Error())
	}
	res, callErr := w.http.call(ctx, httpCallSpec{
		Method: ep.Method, Path: ep.Path, PathParams: pathParams, Query: query, Headers: headers, Body: body,
	}, resolve)
	if callErr != nil {
		return nil, wrapStepError(step.Name, callErr)
	}
	return res, nil
}

func (w *workflowExec) lookupEndpoint(id string) (*Endpoint, bool) {
	if w.endpoints == nil {
		return nil, false
	}
	ep, ok := w.endpoints[id]
	return &ep, ok
}

func wrapStepError(step string, err error) error {
	if e, ok := err.(*execError); ok {
		return &execError{code: e.code, msg: "step " + step + ": " + e.msg}
	}
	return fail("workflow_step_failed", "step %s: %v", step, err)
}

func resolveMap(src map[string]string, inputObj, stepOutputs map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(src))
	for k, v := range src {
		val, err := resolveValue(v, inputObj, stepOutputs)
		if err != nil {
			return nil, err
		}
		out[k] = val
	}
	return out, nil
}

func resolveBody(src map[string]string, inputObj, stepOutputs map[string]any) (any, error) {
	if len(src) == 0 {
		return nil, nil
	}
	if raw, ok := src["_raw"]; ok && len(src) == 1 {
		return resolveValue(raw, inputObj, stepOutputs)
	}
	out := make(map[string]any, len(src))
	for k, v := range src {
		val, err := resolveValue(v, inputObj, stepOutputs)
		if err != nil {
			return nil, err
		}
		out[k] = val
	}
	return out, nil
}

func stepBodyAbsent(root any) bool {
	m, ok := root.(map[string]any)
	if !ok {
		return false
	}
	resp, ok := m["response"].(map[string]any)
	if !ok {
		return false
	}
	present, ok := resp["body_present"].(bool)
	return ok && !present
}

func resolveValue(raw string, inputObj, stepOutputs map[string]any) (any, error) {
	ref, err := parseInputRef(raw)
	if err != nil {
		return nil, err
	}
	switch ref.Kind {
	case refInput:
		val, ok := inputObj[ref.Name]
		if !ok {
			return nil, fail("ir_error", "missing workflow input %q", ref.Name)
		}
		return val, nil
	case refStep:
		return lookupStepOutput(ref, stepOutputs)
	default:
		return raw, nil
	}
}

func lookupStepOutput(ref inputRef, stepOutputs map[string]any) (any, error) {
	root, ok := stepOutputs[ref.Step]
	if !ok {
		return nil, fail("ir_error", "step output %q not available", ref.Step)
	}
	if stepBodyAbsent(root) {
		return nil, fail("ir_error", "step %q response has no body", ref.Step)
	}
	cur := root
	for _, p := range ref.Path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, fail("ir_error", "path %q not found in step %q", strings.Join(ref.Path, "."), ref.Step)
		}
		val, ok := m[p]
		if !ok {
			return nil, fail("ir_error", "path %q not found in step %q", strings.Join(ref.Path, "."), ref.Step)
		}
		cur = val
	}
	return cur, nil
}
