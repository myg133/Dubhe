package builtin

import (
	"time"

	"agentos/osops"
	"agentos/tool"
)

var osopsDefaultSystem = osops.DefaultSystem

func init() {
	_ = Register(tool.SourceNameOSOps, validateOSOps, func(cfg GroupConfig) ([]tool.Entry, error) {
		sys := cfg.OSSystem
		if sys == nil {
			sys = osopsDefaultSystem()
		}
		return buildOSOpsFullWith(cfg, sys, cfg.Runner, cfg.KV, time.Now)
	})
}
