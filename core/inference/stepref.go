package inference

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const (
	MaxStepRefTokenLen   = 96
	MaxStepRefPathDepth  = 4
	MaxStepRefsPerStep   = 16
	MaxStepRefValueBytes = 1024
)

type StepRef struct {
	Step int
	Path []string
}

var stepRefPattern = regexp.MustCompile(`^step\.([1-9][0-9]{0,2})\.result((?:\.[A-Za-z_][A-Za-z0-9_]{0,63}){1,4})$`)

func ParseStepRefToken(tok string) (StepRef, error) {
	if len(tok) > MaxStepRefTokenLen {
		return StepRef{}, fmt.Errorf("step reference %q exceeds %d characters", tok, MaxStepRefTokenLen)
	}
	m := stepRefPattern.FindStringSubmatch(tok)
	if m == nil {
		return StepRef{}, fmt.Errorf("invalid step reference %q; use step.<N>.result.<field>[.<field>]", tok)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n < 1 {
		return StepRef{}, fmt.Errorf("invalid step number in %q", tok)
	}
	segs := strings.Split(strings.TrimPrefix(m[2], "."), ".")
	if len(segs) < 1 || len(segs) > MaxStepRefPathDepth {
		return StepRef{}, fmt.Errorf("step reference %q exceeds max field depth %d", tok, MaxStepRefPathDepth)
	}
	return StepRef{Step: n, Path: segs}, nil
}

func CanonicalStepRef(ref StepRef) string {
	return "{{step." + strconv.Itoa(ref.Step) + ".result." + strings.Join(ref.Path, ".") + "}}"
}
