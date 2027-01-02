package builtin

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"agentos/tool"
)

type GroupConfig struct {
	ReadOnly            bool
	WriteTools          []string
	AllowedUnits        []string
	AllowedRestartUnits []string
	AllowedPaths        []string
	AllowedLogs         []string
	AllowedServices     []string
	StateFile           string
	TimeoutMs           int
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
	if err != nil {
		return &tool.Result{
			Content: []map[string]any{{"type": "text", "text": err.Error()}},
			IsError: true,
		}
	}
	raw, _ := json.Marshal(data)
	return &tool.Result{
		Content:           []map[string]any{{"type": "text", "text": string(raw)}},
		StructuredContent: data,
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
