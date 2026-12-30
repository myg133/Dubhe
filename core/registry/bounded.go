package registry

import (
	"errors"
	"fmt"
	"strings"

	"agentos/shared/anchorloop"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func sensitivityRankReg(s string) int {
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

func validateBoundedToolPolicy(c *pb.ToolContract) error {
	if c == nil || c.ExecutionPolicy == nil || c.ExecutionPolicy.ExecutionMode == "" {
		return nil
	}
	switch c.ExecutionPolicy.ExecutionMode {
	case anchorloop.ExecutionModeBoundedLoop:
	default:
		return nil
	}
	if c.SideEffect == pb.ToolContract_IRREVERSIBLE_WRITE || sensitivityRankReg(c.Sensitivity) >= 3 {
		return errors.New("bounded_tool_forbidden: S3 or irreversible tool cannot declare bounded_loop")
	}
	if len(c.ExecutionPolicy.EvidenceTypes) == 0 || len(c.ExecutionPolicy.Postconditions) == 0 {
		return errors.New("bounded_loop requires evidence_types and postconditions")
	}
	b := anchorloop.BoundsFromProto(c.ExecutionPolicy.Bounds)
	if err := b.ValidateWithinHard(); err != nil {
		return fmt.Errorf("bounded_loop bounds invalid: %w", err)
	}
	if c.ExecutionPolicy.ModelRef == "" || !strings.Contains(c.ExecutionPolicy.ModelRef, "#sha256:") {
		return errors.New("bounded_loop model_ref must be digest-pinned")
	}
	return nil
}
