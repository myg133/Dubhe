package builtin

import (
	"time"

	"agentos/osops"
	"agentos/tool"
)

func init() {
	_ = Register(tool.SourceNameOSOps, validateOSOps, func(cfg GroupConfig) ([]tool.Entry, error) {
		return buildOSOpsWith(cfg, osops.DefaultSystem(), time.Now)
	})
}
