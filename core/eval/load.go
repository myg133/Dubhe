package eval

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

func ResolveSetPath(configured string) (string, error) {
	configured = strings.TrimSpace(configured)
	if configured == "" {
		return "", fmt.Errorf("eval: eval.set_path is required; configure eval.set_path explicitly (for example eval/sets/minimal-v1.json)")
	}
	if info, err := os.Stat(configured); err == nil && !info.IsDir() {
		return configured, nil
	}
	return "", fmt.Errorf("eval: configured set %s is unavailable", configured)
}

func LoadSet(path string) (*EvalSet, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("eval: read set %s: %w", path, err)
	}
	return LoadSetBytes(raw)
}

func LoadSetBytes(raw []byte) (*EvalSet, error) {
	var set EvalSet
	if err := json.Unmarshal(raw, &set); err != nil {
		return nil, fmt.Errorf("eval: parse set: %w", err)
	}
	if set.SetID == "" {
		return nil, fmt.Errorf("eval: set_id is required")
	}
	if len(set.Cases) == 0 {
		return nil, fmt.Errorf("eval: set must contain at least one case")
	}
	seen := map[string]bool{}
	for i := range set.Cases {
		c := &set.Cases[i]
		if c.CaseID == "" {
			return nil, fmt.Errorf("eval: cases[%d].case_id is required", i)
		}
		if seen[c.CaseID] {
			return nil, fmt.Errorf("eval: duplicate case_id %q", c.CaseID)
		}
		seen[c.CaseID] = true
		if len(c.Expect.ExpectedStatus) == 0 {
			return nil, fmt.Errorf("eval: case %s expected_status is required", c.CaseID)
		}
		if c.Input.Requester == "" {
			c.Input.Requester = "eval-requester"
		}
		if c.Skill.ProcedureJSON == "" && c.Skill.Content == "" && c.ModelScript == "" {
			return nil, fmt.Errorf("eval: case %s requires skill.content, skill.procedure_json or model_script", c.CaseID)
		}
	}
	if set.ModelProfile == "" {
		set.ModelProfile = "mock-deterministic-v1"
	}
	return &set, nil
}
