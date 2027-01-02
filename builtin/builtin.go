package builtin

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"agentos/desktop"
	"agentos/osops"
	"agentos/tool"
)

type KV interface {
	GetKV(key string) (string, bool)
	PutKV(key, value string) error
}

type GroupConfig struct {
	Enabled             bool
	ReadOnly            bool
	WriteTools          []string
	AllowedUnits        []string
	AllowedRestartUnits []string
	AllowedPaths        []string
	AllowedLogs         []string
	AllowedServices     []string
	StateFile           string
	TimeoutMs           int
	Desktop             desktop.Config
	DesktopService      *desktop.Service
	OSSystem            osops.System
	Runner              osops.Runner
	KV                  KV
	RuntimeKey          string
}

type Validator func(cfg GroupConfig) error
type Builder func(cfg GroupConfig) ([]tool.Entry, error)

var (
	registryMu sync.RWMutex
	validators = map[string]Validator{}
	builders   = map[string]Builder{}
)

func Register(name string, validate Validator, build Builder) error {
	if build == nil {
		return errors.New("builtin builder is required")
	}
	if err := tool.RegisterBuiltinGroup(name); err != nil {
		return err
	}
	registryMu.Lock()
	validators[name] = validate
	builders[name] = build
	registryMu.Unlock()
	return nil
}

func Registered(name string) bool {
	registryMu.RLock()
	defer registryMu.RUnlock()
	_, ok := builders[name]
	return ok
}

func Validate(name string, cfg GroupConfig) error {
	registryMu.RLock()
	v := validators[name]
	registryMu.RUnlock()
	if v == nil {
		return nil
	}
	return v(cfg)
}

func Build(name string, cfg GroupConfig) ([]tool.Entry, error) {
	registryMu.RLock()
	b := builders[name]
	registryMu.RUnlock()
	if b == nil {
		return nil, fmt.Errorf("builtin group %s is not supported on this platform", name)
	}
	return b(cfg)
}

func jsonResult(data map[string]any, err error) *tool.Result {
	return ResultFromValue(data, err)
}

func ResultFromValue(v any, err error) *tool.Result {
	if err != nil {
		return &tool.Result{
			Content: []map[string]any{{"type": "text", "text": err.Error()}},
			IsError: true,
		}
	}
	raw, merr := json.Marshal(v)
	if merr != nil {
		return &tool.Result{
			Content: []map[string]any{{"type": "text", "text": "encode result: " + merr.Error()}},
			IsError: true,
		}
	}
	return &tool.Result{
		Content:           []map[string]any{{"type": "text", "text": string(raw)}},
		StructuredContent: v,
	}
}

func ResultFromJSONValue(v any, err error) *tool.Result {
	if err != nil {
		return ResultFromValue(nil, err)
	}
	raw, merr := json.Marshal(v)
	if merr != nil {
		return ResultFromValue(nil, merr)
	}
	var decoded any
	if uerr := json.Unmarshal(raw, &decoded); uerr != nil {
		return ResultFromValue(nil, uerr)
	}
	return &tool.Result{
		Content:           []map[string]any{{"type": "text", "text": string(raw)}},
		StructuredContent: decoded,
	}
}

func schemaJSON(schema map[string]any) string {
	raw, err := json.Marshal(schema)
	if err != nil {
		return `{"type":"object"}`
	}
	return string(raw)
}

func readOnlyConfigError(cfg GroupConfig) error {
	if !cfg.ReadOnly {
		return errors.New("write tools are not supported by this read-only group")
	}
	if len(cfg.WriteTools) > 0 {
		return errors.New("write tools are not supported by this read-only group")
	}
	return nil
}

func normalizeToolName(group, raw string) string {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, ".") {
		return group + "." + raw
	}
	return raw
}

func SelectWriteTools(cfg GroupConfig, group string, supported map[string]bool) (map[string]bool, error) {
	enabled := map[string]bool{}
	if cfg.ReadOnly {
		if len(cfg.WriteTools) > 0 {
			return nil, errors.New("write_tools requires read_only=false")
		}
		return enabled, nil
	}
	if len(cfg.WriteTools) == 0 {
		return nil, errors.New("read_only=false requires write_tools")
	}
	for _, raw := range cfg.WriteTools {
		name := normalizeToolName(group, raw)
		if !supported[name] {
			return nil, fmt.Errorf("unsupported write tool %q", raw)
		}
		if enabled[name] {
			return nil, fmt.Errorf("duplicate write tool %q", raw)
		}
		enabled[name] = true
	}
	return enabled, nil
}

func GroupEnabled(cfg GroupConfig) bool {
	return cfg.Enabled
}
