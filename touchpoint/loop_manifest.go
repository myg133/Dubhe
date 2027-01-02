package touchpoint

import (
	"encoding/json"
	"fmt"

	"agentos/shared/anchorloop"
	"agentos/tool"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type loopManifestProjection struct {
	internal      map[string]bool
	exposedNeeded map[string]bool
	contracts     []*pb.ToolContract
	functionNames map[string]bool
}

func buildLoopProjection(manifests []SkillManifest) (loopManifestProjection, error) {
	p := loopManifestProjection{
		internal: map[string]bool{}, exposedNeeded: map[string]bool{},
		functionNames: map[string]bool{},
	}
	for _, mf := range manifests {
		if mf.ExecutionMode == anchorloop.ExecutionModeBoundedLoop {
			for _, it := range mf.InternalTools {
				p.internal[it] = true
			}
			for _, ft := range mf.FunctionTools {
				c, err := functionToolContract(mf, ft)
				if err != nil {
					return p, err
				}
				p.contracts = append(p.contracts, c)
				p.functionNames[c.Name] = true
			}
			continue
		}
		for _, bt := range mf.BoundTools {
			p.exposedNeeded[bt] = true
		}
	}
	return p, nil
}

func compactSchema(raw json.RawMessage) string {
	if len(raw) == 0 {
		return `{"type":"object"}`
	}
	var tmp any
	if err := json.Unmarshal(raw, &tmp); err != nil {
		return string(raw)
	}
	b, err := json.Marshal(tmp)
	if err != nil {
		return string(raw)
	}
	return string(b)
}

func functionToolContract(mf SkillManifest, ft FunctionToolManifest) (*pb.ToolContract, error) {
	if mf.Sensitivity != "S2" {
		return nil, fmt.Errorf("bounded_tool_forbidden: function %s skill sensitivity %s", ft.Name, mf.Sensitivity)
	}
	modelRef := ft.ModelRef
	if modelRef == "" {
		modelRef = mf.ModelRef
	}
	actions := ft.AllowedActions
	if len(actions) == 0 {
		actions = mf.AllowedActions
	}
	if len(actions) == 0 {
		actions = anchorloop.DefaultAllowedActions
	}
	bounds := boundsHint(ft.BoundsHint)
	c := &pb.ToolContract{
		Name: ft.Name, Description: ft.Description, InputSchema: compactSchema(ft.ParamsSchema),
		OutputSchema: ft.ResultSchema, SideEffect: pb.ToolContract_REVERSIBLE_WRITE,
		Permissions: append([]string(nil), mf.Permissions...), Sensitivity: mf.Sensitivity,
		Idempotent: false, Rollback: mf.SideEffects, McpServer: "bounded-loop",
		McpToolName: ft.Name, ToolVersion: mf.Version,
		Tags: []string{"bounded-loop"},
		ExecutionPolicy: &pb.ExecutionPolicy{
			ExecutionMode:  anchorloop.ExecutionModeBoundedLoop,
			EvidenceTypes:  append([]string(nil), ft.EvidenceTypes...),
			Postconditions: append([]string(nil), ft.Postconditions...),
			AllowedActions: append([]string(nil), actions...),
			ModelRef:       modelRef,
			Bounds:         anchorloop.BoundsToProto(bounds),
			SamplingRate:   anchorloop.DefaultSamplingRateS2,
			S3Excluded:     true,
		},
	}
	if c.Description == "" {
		c.Description = mf.Purpose
	}
	return c, nil
}

func internalExcludedTools(manifests []SkillManifest) map[string]bool {
	internal := map[string]bool{}
	exposed := map[string]bool{}
	for _, mf := range manifests {
		if mf.ExecutionMode == anchorloop.ExecutionModeBoundedLoop {
			for _, it := range mf.InternalTools {
				internal[it] = true
			}
			continue
		}
		for _, bt := range mf.BoundTools {
			exposed[bt] = true
		}
	}
	out := map[string]bool{}
	for name := range internal {
		if !exposed[name] {
			out[name] = true
		}
	}
	return out
}

func filterMCPTools(sorted []MCPTool, excluded map[string]bool) []MCPTool {
	out := make([]MCPTool, 0, len(sorted))
	for _, mt := range sorted {
		if excluded[mt.Name] {
			continue
		}
		out = append(out, mt)
	}
	return out
}

func compactInputSchema(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "{}"
	}
	var tmp any
	if err := json.Unmarshal(raw, &tmp); err != nil {
		return string(raw)
	}
	b, err := json.Marshal(tmp)
	if err != nil {
		return string(raw)
	}
	return string(b)
}

func appendLoopContracts(manifests []SkillManifest, contracts map[string]*pb.ToolContract, toolList *[]*pb.ToolContract, reg *tool.Registry) (map[string]bool, error) {
	projection, err := buildLoopProjection(manifests)
	if err != nil {
		return nil, err
	}
	for _, c := range projection.contracts {
		if _, exists := contracts[c.Name]; exists {
			return nil, toolSourceError("bounded function tool conflicts with existing tool: %s", c.Name)
		}
		src := tool.Source{Kind: tool.SourceBoundedLoop, Name: tool.SourceNameBoundedLoop}
		if err := reg.Register(toolEntryFromContract(src, c, nil, 0)); err != nil {
			return nil, toolSourceError("bounded function tool %s: %v", c.Name, err)
		}
		contracts[c.Name] = c
		*toolList = append(*toolList, c)
	}
	return projection.internal, nil
}
