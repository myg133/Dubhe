package builtin

import (
	"time"

	"agentos/armops"
	"agentos/tool"
)

func init() {
	_ = Register(tool.SourceNameArmOps, validateArmOps, func(cfg GroupConfig) ([]tool.Entry, error) {
		return buildArmOpsWith(cfg, armops.OSFS{}, armops.StatFSUnix, time.Now)
	})
}
