package touchpoint

import (
	"fmt"
	"sort"

	"agentos/builtin"
	"agentos/tool"
)

func (t *Touchpoint) validateBuiltinToolContracts() error {
	names := make([]string, 0, len(t.cfg.BuiltinTools))
	for name, g := range t.cfg.BuiltinTools {
		if g.Enabled {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		if !tool.BuiltinGroupRegistered(name) || !builtin.Registered(name) {
			return fmt.Errorf("builtin_tools.%s is not supported on this platform or build", name)
		}
		entries, err := builtin.Build(name, t.builtinGroupConfig(t.cfg.BuiltinTools[name]))
		if err != nil {
			return fmt.Errorf("builtin_tools.%s: %w", name, err)
		}
		for _, e := range entries {
			if _, err := t.buildBuiltinContract(e); err != nil {
				return fmt.Errorf("builtin tool %s: %w", e.Name, err)
			}
		}
	}
	return nil
}
