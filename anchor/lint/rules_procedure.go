package lint

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const (
	lintMaxStepRefTokenLen  = 96
	lintMaxStepRefPathDepth = 4
	lintMaxStepRefsPerStep  = 16
)

type lintStepRef struct {
	Step int
	Path []string
}

var lintStepRefPattern = regexp.MustCompile(`^step\.([1-9][0-9]{0,2})\.result((?:\.[A-Za-z_][A-Za-z0-9_]{0,63}){1,4})$`)

func parseLintStepRefToken(tok string) (lintStepRef, error) {
	if len(tok) > lintMaxStepRefTokenLen {
		return lintStepRef{}, fmt.Errorf("step reference %q exceeds %d characters", tok, lintMaxStepRefTokenLen)
	}
	m := lintStepRefPattern.FindStringSubmatch(tok)
	if m == nil {
		return lintStepRef{}, fmt.Errorf("invalid step reference %q; use step.<N>.result.<field>[.<field>]", tok)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n < 1 {
		return lintStepRef{}, fmt.Errorf("invalid step number in %q", tok)
	}
	segs := strings.Split(strings.TrimPrefix(m[2], "."), ".")
	if len(segs) < 1 || len(segs) > lintMaxStepRefPathDepth {
		return lintStepRef{}, fmt.Errorf("step reference %q exceeds max field depth %d", tok, lintMaxStepRefPathDepth)
	}
	return lintStepRef{Step: n, Path: segs}, nil
}

var templateVarPattern = regexp.MustCompile(`\{\{\s*([^{}]+?)\s*\}\}`)
var templateTokenPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z0-9_]+)*$`)
var pureTemplatePattern = regexp.MustCompile(`^\s*\{\{\s*[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z0-9_]+)*\s*\}\}\s*$`)

var allowedTemplateRoots = map[string]bool{
	"event": true, "requester": true, "task": true, "run": true, "step": true, "approval": true,
}

var forbiddenParamKeys = map[string]bool{
	"command": true, "cmd": true, "shell": true, "script": true, "code": true,
	"exec": true, "argv": true, "executable": true, "inline_script": true,
}

var dangerousParamKeys = map[string]bool{
	"command": true, "cmd": true, "shell": true, "script": true, "exec": true,
	"executable": true, "sql": true, "query": true,
}

var allowedStepFields = map[string]bool{
	"tool": true, "params": true, "reason": true, "expected_impact": true,
	"when": true, "optional": true, "timeout_ms": true, "description": true,
}

func manifestProcedureReady(ctx *evalCtx, p *pkg) *RuleOutcome {
	if p.ManifestErr != nil || !p.HasManifest {
		out := manifestParseErrOutcome(p, ctx)
		return &out
	}
	if p.Manifest.ProcedureFile == "" {
		out := failOutcome("procedure_file is required", p.relPath(ctx, "manifest.json"), 0, "set procedure_file")
		return &out
	}
	if p.ProcedureErr != nil {
		out := failOutcome("procedure unreadable: "+p.ProcedureErr.Error(), p.relPath(ctx, p.ProcedureRel), 0, "fix procedure JSON and path")
		return &out
	}
	return nil
}

func extractSteps(p *pkg) ([]map[string]any, error) {
	if p.ProcedureMap == nil {
		return nil, fmt.Errorf("procedure.json must be a JSON object")
	}
	for k := range p.ProcedureMap {
		if k != "steps" {
			return nil, fmt.Errorf("unknown top-level field %q", k)
		}
	}
	raw, ok := p.ProcedureMap["steps"]
	if !ok {
		return nil, fmt.Errorf("steps field is required")
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("steps must be an array")
	}
	steps := make([]map[string]any, 0, len(arr))
	for i, item := range arr {
		step, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("steps[%d] must be an object", i)
		}
		for k := range step {
			if !allowedStepFields[k] {
				return nil, fmt.Errorf("steps[%d] unknown field %q", i, k)
			}
		}
		steps = append(steps, step)
	}
	return steps, nil
}

func boundToolSet(p *pkg) map[string]bool {
	set := map[string]bool{}
	for _, t := range p.Manifest.BoundTools {
		set[t] = true
	}
	return set
}

func scanParamTemplates(v any, visit func(string) error) error {
	switch t := v.(type) {
	case map[string]any:
		for k, item := range t {
			if forbiddenParamKeys[strings.ToLower(k)] {
				return fmt.Errorf("forbidden inline command/script field %q", k)
			}
			if err := scanParamTemplates(item, visit); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range t {
			if err := scanParamTemplates(item, visit); err != nil {
				return err
			}
		}
	case string:
		if err := visit(t); err != nil {
			return err
		}
	}
	return nil
}

func templateVarsInString(s string) ([]string, error) {
	matches := templateVarPattern.FindAllStringSubmatch(s, -1)
	if strings.Contains(s, "{{") && len(matches) == 0 {
		return nil, fmt.Errorf("malformed template variable in %q", s)
	}
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		tok := strings.TrimSpace(m[1])
		if !templateTokenPattern.MatchString(tok) {
			return nil, fmt.Errorf("invalid template variable %q", tok)
		}
		root := strings.SplitN(tok, ".", 2)[0]
		if !allowedTemplateRoots[root] {
			return nil, fmt.Errorf("template variable %q is not in whitelist", tok)
		}
		out = append(out, tok)
	}
	return out, nil
}

func rule05(ctx *evalCtx, p *pkg) RuleOutcome {
	if failed := manifestProcedureReady(ctx, p); failed != nil {
		return *failed
	}
	steps, err := extractSteps(p)
	if err != nil {
		return failOutcome("procedure structure invalid: "+err.Error(), p.relPath(ctx, p.ProcedureRel), 0, "use {\"steps\":[...]}")
	}
	bound := boundToolSet(p)
	for i, step := range steps {
		toolName, _ := step["tool"].(string)
		if strings.TrimSpace(toolName) == "" {
			return failOutcome(fmt.Sprintf("steps[%d] missing tool", i), p.relPath(ctx, p.ProcedureRel), 0, "set step tool")
		}
		if !bound[toolName] {
			return failOutcome(fmt.Sprintf("step tool %q not in bound_tools", toolName), p.relPath(ctx, p.ProcedureRel), 0, "bind tool in manifest bound_tools")
		}
		var varErr error
		err := scanParamTemplates(step["params"], func(s string) error {
			_, vErr := templateVarsInString(s)
			if vErr != nil {
				varErr = vErr
				return vErr
			}
			return nil
		})
		if err != nil && varErr == nil {
			return failOutcome(fmt.Sprintf("steps[%d]: %v", i, err), p.relPath(ctx, p.ProcedureRel), 0, "use structured params only")
		}
		if varErr != nil {
			return failOutcome(fmt.Sprintf("steps[%d]: %v", i, varErr), p.relPath(ctx, p.ProcedureRel), 0, "use whitelisted {{event.*}}/{{requester.*}} variables")
		}
	}
	return okOutcome("procedure steps use bound tools and whitelisted template variables")
}

func containsJSONComment(raw []byte) bool {
	inString := false
	escaped := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			continue
		}
		if c == '/' && i+1 < len(raw) && (raw[i+1] == '/' || raw[i+1] == '*') {
			return true
		}
	}
	return false
}

func varDeclaredInInputs(inputs, tok string) bool {
	if strings.Contains(inputs, "{{"+tok+"}}") || strings.Contains(inputs, tok) {
		return true
	}
	if strings.HasPrefix(tok, "event.payload.") {
		field := strings.TrimPrefix(tok, "event.payload.")
		if strings.Contains(inputs, field) {
			return true
		}
	}
	root := strings.SplitN(tok, ".", 2)[0]
	if root == "requester" || root == "event" && !strings.Contains(tok, "payload.") {
		return true
	}
	return strings.Contains(inputs, root)
}

func collectStrings(v any, out *[]string) {
	switch t := v.(type) {
	case map[string]any:
		for _, item := range t {
			collectStrings(item, out)
		}
	case []any:
		for _, item := range t {
			collectStrings(item, out)
		}
	case string:
		*out = append(*out, t)
	}
}

func collectProcedureVars(p *pkg, steps []map[string]any) ([]string, error) {
	var stringsInParams []string
	for _, step := range steps {
		collectStrings(step["params"], &stringsInParams)
	}
	var vars []string
	for _, s := range stringsInParams {
		vs, err := templateVarsInString(s)
		if err != nil {
			return nil, err
		}
		vars = append(vars, vs...)
	}
	return vars, nil
}

func rule06(ctx *evalCtx, p *pkg) RuleOutcome {
	if failed := manifestProcedureReady(ctx, p); failed != nil {
		return *failed
	}
	if containsJSONComment(p.ProcedureRaw) {
		return failOutcome("procedure.json contains comments", p.relPath(ctx, p.ProcedureRel), 0, "remove comments from procedure JSON")
	}
	steps, err := extractSteps(p)
	if err != nil {
		return failOutcome(err.Error(), p.relPath(ctx, p.ProcedureRel), 0, "use valid procedure JSON with known fields")
	}
	if len(steps) == 0 || len(steps) > 12 {
		return failOutcome(fmt.Sprintf("procedure step count %d outside 1..12", len(steps)), p.relPath(ctx, p.ProcedureRel), 0, "keep steps within 1..12")
	}
	vars, err := collectProcedureVars(p, steps)
	if err != nil {
		return failOutcome(err.Error(), p.relPath(ctx, p.ProcedureRel), 0, "fix procedure variables")
	}
	for _, tok := range vars {
		if strings.SplitN(tok, ".", 2)[0] == "step" {
			continue
		}
		if !varDeclaredInInputs(p.Manifest.Inputs, tok) {
			return failOutcome(fmt.Sprintf("template variable %q is not declared in manifest inputs", tok), p.relPath(ctx, p.ProcedureRel), 0, "declare variable in manifest inputs or mark optional")
		}
	}
	return okOutcome("procedure JSON is valid with bounded steps and declared inputs")
}

func isSensitiveParamKey(key string) bool {
	lk := strings.ToLower(key)
	return dangerousParamKeys[lk] || strings.HasPrefix(lk, "path") || strings.HasSuffix(lk, "_path") ||
		lk == "file" || strings.HasSuffix(lk, "_file") || strings.HasSuffix(lk, "_dir") ||
		lk == "url" || strings.HasSuffix(lk, "_url") || strings.HasSuffix(lk, "_id")
}

func scanSensitiveParams(v any, visit func(string, any) error) error {
	switch t := v.(type) {
	case map[string]any:
		for k, item := range t {
			if isSensitiveParamKey(k) {
				if err := visit(k, item); err != nil {
					return err
				}
			}
			if err := scanSensitiveParams(item, visit); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range t {
			if err := scanSensitiveParams(item, visit); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkSensitiveParam(i int, key string, val any) error {
	lk := strings.ToLower(key)
	if dangerousParamKeys[lk] {
		return fmt.Errorf("steps[%d]: literal/unsafe field %q is forbidden", i, key)
	}
	s, ok := val.(string)
	if !ok {
		return nil
	}
	if !pureTemplatePattern.MatchString(s) {
		return fmt.Errorf("steps[%d]: field %q must be a single template variable, got %q", i, key, s)
	}
	return nil
}

func checkStepRefToken(stepIndex int, tok string, count *int) error {
	ref, err := parseLintStepRefToken(tok)
	if err != nil {
		return fmt.Errorf("steps[%d]: %v", stepIndex, err)
	}
	if ref.Step < 1 || ref.Step > stepIndex {
		return fmt.Errorf("steps[%d]: reference %q must target a preceding step 1..%d", stepIndex, tok, stepIndex)
	}
	*count++
	if *count > lintMaxStepRefsPerStep {
		return fmt.Errorf("steps[%d]: more than %d step references", stepIndex, lintMaxStepRefsPerStep)
	}
	return nil
}

func checkStepRefString(stepIndex int, s string, count *int) error {
	matches := templateVarPattern.FindAllStringSubmatch(s, -1)
	for _, m := range matches {
		tok := strings.TrimSpace(m[1])
		if strings.SplitN(tok, ".", 2)[0] != "step" {
			continue
		}
		if err := checkStepRefToken(stepIndex, tok, count); err != nil {
			return err
		}
	}
	return nil
}

func rule29(ctx *evalCtx, p *pkg) RuleOutcome {
	if failed := manifestProcedureReady(ctx, p); failed != nil {
		return *failed
	}
	steps, err := extractSteps(p)
	if err != nil {
		return failOutcome("procedure structure invalid: "+err.Error(), p.relPath(ctx, p.ProcedureRel), 0, "use {\"steps\":[...]}")
	}
	for i, step := range steps {
		count := 0
		serr := scanParamTemplates(step["params"], func(s string) error {
			return checkStepRefString(i, s, &count)
		})
		if serr != nil {
			return failOutcome(serr.Error(), p.relPath(ctx, p.ProcedureRel), 0, "reference only preceding succeeded steps with {{step.<N>.result.<field>...}}, at most 4 field segments")
		}
	}
	return okOutcome("step result references target preceding steps with bounded field paths")
}

func rule19(ctx *evalCtx, p *pkg) RuleOutcome {
	if failed := manifestProcedureReady(ctx, p); failed != nil {
		return *failed
	}
	steps, err := extractSteps(p)
	if err != nil {
		return failOutcome(err.Error(), p.relPath(ctx, p.ProcedureRel), 0, "fix procedure structure")
	}
	for i, step := range steps {
		err := scanSensitiveParams(step["params"], func(key string, val any) error {
			return checkSensitiveParam(i, key, val)
		})
		if err != nil {
			return failOutcome(err.Error(), p.relPath(ctx, p.ProcedureRel), 0, "pass only single whitelisted template variables to path/command/key fields")
		}
	}
	return okOutcome("template variables are type-safe for sensitive parameter fields")
}
