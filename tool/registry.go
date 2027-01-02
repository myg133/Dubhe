package tool

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

type SourceKind string

const (
	SourceBuiltin     SourceKind = "builtin"
	SourceIR          SourceKind = "ir"
	SourceUpstream    SourceKind = "upstream"
	SourceWasmSandbox SourceKind = "wasm-sandbox"
	SourceBoundedLoop SourceKind = "bounded-loop"
)

const (
	SideEffectReadOnly          = "read_only"
	SideEffectReversibleWrite   = "reversible_write"
	SideEffectIrreversibleWrite = "irreversible_write"
	SourceNameIR                = "ir"
	SourceNameWasmSandbox       = "wasm-sandbox"
	SourceNameBoundedLoop       = "bounded-loop"
	SourceNameOSOps             = "osops"
	SourceNameArmOps            = "armops"
	SourceNameDesktop           = "desktop"
	SourceNameSimcloud          = "simcloud"
	SourceNameAnchor            = "anchor"
)

type Source struct {
	Kind SourceKind
	Name string
}

func (s Source) Label() string {
	switch s.Kind {
	case SourceBuiltin:
		return "builtin:" + s.Name
	case SourceUpstream:
		return "upstream:" + s.Name
	case SourceIR:
		return SourceNameIR
	default:
		return string(s.Kind)
	}
}

func (s Source) MCPServer() string {
	switch s.Kind {
	case SourceBuiltin, SourceUpstream:
		return s.Name
	case SourceIR:
		return SourceNameIR
	default:
		return string(s.Kind)
	}
}

type Request struct {
	ToolName string
	Args     map[string]any
	Meta     map[string]any
}

type Result struct {
	Content           []map[string]any
	StructuredContent any
	IsError           bool
}

func (r *Result) RawText() string {
	if r == nil {
		return ""
	}
	var b strings.Builder
	for _, c := range r.Content {
		if t, ok := c["text"].(string); ok {
			if b.Len() > 0 {
				b.WriteString(" | ")
			}
			b.WriteString(t)
		}
	}
	return b.String()
}

type Handler func(ctx context.Context, req Request) (*Result, error)

type Entry struct {
	Name             string
	Source           Source
	Description      string
	InputSchema      string
	OutputSchema     string
	SideEffect       string
	Permissions      []string
	Sensitivity      string
	Idempotent       bool
	Rollback         string
	CompensationTool string
	ToolVersion      string
	Tags             []string
	TimeoutMs        int
	Handler          Handler
}

type Registry struct {
	mu      sync.RWMutex
	entries map[string]Entry
}

func NewRegistry() *Registry {
	return &Registry{entries: map[string]Entry{}}
}

func (r *Registry) Register(e Entry) error {
	if r == nil {
		return errors.New("tool registry is nil")
	}
	if strings.TrimSpace(e.Name) == "" || strings.TrimSpace(e.Name) != e.Name {
		return errors.New("tool name is required")
	}
	if e.Source.Kind == "" {
		return fmt.Errorf("tool %s: source kind is required", e.Name)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries == nil {
		r.entries = map[string]Entry{}
	}
	if prev, exists := r.entries[e.Name]; exists {
		return fmt.Errorf("tool name conflict: %s (existing source %s, new source %s)", e.Name, prev.Source.Label(), e.Source.Label())
	}
	r.entries[e.Name] = e
	return nil
}

func (r *Registry) Get(name string) (Entry, bool) {
	if r == nil {
		return Entry{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.entries[name]
	return e, ok
}

func (r *Registry) Len() int {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.entries)
}

func (r *Registry) Entries() []Entry {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Entry, 0, len(r.entries))
	for _, e := range r.entries {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

var builtinGroupNames = map[string]bool{
	SourceNameOSOps:    true,
	SourceNameArmOps:   true,
	SourceNameDesktop:  true,
	SourceNameSimcloud: true,
	SourceNameAnchor:   true,
}

var reservedSourceNames = map[string]bool{
	SourceNameOSOps:       true,
	SourceNameArmOps:      true,
	SourceNameDesktop:     true,
	SourceNameSimcloud:    true,
	SourceNameAnchor:      true,
	SourceNameIR:          true,
	SourceNameWasmSandbox: true,
	SourceNameBoundedLoop: true,
}

var (
	builtinMu               sync.RWMutex
	registeredBuiltinGroups = map[string]bool{}
)

func KnownBuiltinGroup(name string) bool {
	return builtinGroupNames[name]
}

func RegisterBuiltinGroup(name string) error {
	if !KnownBuiltinGroup(name) {
		return fmt.Errorf("unknown builtin group %q", name)
	}
	builtinMu.Lock()
	registeredBuiltinGroups[name] = true
	builtinMu.Unlock()
	return nil
}

func BuiltinGroupRegistered(name string) bool {
	builtinMu.RLock()
	defer builtinMu.RUnlock()
	return registeredBuiltinGroups[name]
}

func ReservedSourceName(name string) bool {
	return reservedSourceNames[name]
}
