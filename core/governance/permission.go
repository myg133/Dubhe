package governance

import (
	"strconv"
	"strings"
)

func PermissionSatisfied(scope []string, required []string) bool {
	has := func(p string) bool {
		for _, s := range scope {
			if s == p || s == "*" {
				return true
			}
		}
		return false
	}
	if len(required) == 0 {
		return has("*")
	}
	for _, r := range required {
		if !has(r) {
			return false
		}
	}
	return true
}

func SensitivityAllowed(maxSensitivity string, required string) bool {
	mr, ok1 := sensitivityRank(maxSensitivity)
	rr, ok2 := sensitivityRank(required)
	if !ok1 || !ok2 {
		return false
	}
	return rr <= mr
}

func sensitivityRank(v string) (int, bool) {
	s := strings.ToUpper(strings.TrimSpace(v))
	if !strings.HasPrefix(s, "S") {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(s, "S"))
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}
