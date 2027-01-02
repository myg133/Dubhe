package builtin

import (
	"time"

	"agentos/osops"
	"agentos/tool"
)

var osopsDefaultSystem = osops.DefaultSystem

func init() {
	_ = Register(tool.SourceNameOSOps, validateOSOps, func(cfg GroupConfig) ([]tool.Entry, error) {
		return buildOSOpsWith(cfg, osopsDefaultSystem(), time.Now)
	})
}
