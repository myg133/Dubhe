package touchpoint

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

const (
	sandboxInputOffset  = 1024
	sandboxOutputOffset = 20480
)

type SandboxConfig struct {
	MemoryLimitPages uint32   `json:"memory_limit_pages,omitempty"`
	TimeoutMs        int64    `json:"timeout_ms,omitempty"`
	MaxInputBytes    int      `json:"max_input_bytes,omitempty"`
	MaxOutputBytes   int      `json:"max_output_bytes,omitempty"`
	HostFunctions    []string `json:"host_functions,omitempty"`
}

func defaultSandboxConfig(in SandboxConfig) SandboxConfig {
	out := in
	if out.MemoryLimitPages == 0 {
		out.MemoryLimitPages = 16
	}
	if out.TimeoutMs <= 0 {
		out.TimeoutMs = 2000
	}
	if out.MaxInputBytes <= 0 {
		out.MaxInputBytes = 8192
	}
	if out.MaxOutputBytes <= 0 {
		out.MaxOutputBytes = 8192
	}
	return out
}

type Sandbox struct {
	cfg SandboxConfig
}

func NewSandbox(cfg SandboxConfig) (*Sandbox, error) {
	cfg = defaultSandboxConfig(cfg)
	for _, fn := range cfg.HostFunctions {
		if fn != "log" && fn != "now_ms" {
			return nil, fmt.Errorf("sandbox: host function %q is not whitelisted", fn)
		}
	}
	return &Sandbox{cfg: cfg}, nil
}

func (s *Sandbox) Config() SandboxConfig { return s.cfg }

func (s *Sandbox) config() wazero.RuntimeConfig {
	return wazero.NewRuntimeConfig().
		WithCloseOnContextDone(true).
		WithMemoryLimitPages(s.cfg.MemoryLimitPages)
}

func (s *Sandbox) allowedHost(name string) bool {
	for _, fn := range s.cfg.HostFunctions {
		if fn == name {
			return true
		}
	}
	return false
}

func (s *Sandbox) validateImports(compiled wazero.CompiledModule) error {
	for _, def := range compiled.ImportedFunctions() {
		moduleName, name, isImport := def.Import()
		if !isImport || moduleName != "env" || !s.allowedHost(name) {
			return fmt.Errorf("sandbox: import %s.%s is not allowed", moduleName, name)
		}
	}
	if len(compiled.ImportedMemories()) > 0 {
		return errors.New("sandbox: imported memory is not allowed")
	}
	return nil
}

func (s *Sandbox) instantiateHost(ctx context.Context, rt wazero.Runtime) error {
	builder := rt.NewHostModuleBuilder("env")
	if s.allowedHost("log") {
		builder.NewFunctionBuilder().WithFunc(func(ctx context.Context, mod api.Module, ptr, length uint32) {
			if length > uint32(s.cfg.MaxOutputBytes) {
				return
			}
			_, _ = mod.Memory().Read(ptr, length)
		}).Export("log")
	}
	if s.allowedHost("now_ms") {
		builder.NewFunctionBuilder().WithFunc(func(ctx context.Context) int64 {
			return time.Now().UnixMilli()
		}).Export("now_ms")
	}
	_, err := builder.Instantiate(ctx)
	return err
}

func (s *Sandbox) Validate(ctx context.Context, wasm []byte) error {
	rt := wazero.NewRuntimeWithConfig(ctx, s.config())
	defer rt.Close(ctx)
	compiled, err := rt.CompileModule(ctx, wasm)
	if err != nil {
		return fmt.Errorf("sandbox: compile module: %w", err)
	}
	defer compiled.Close(ctx)
	return s.validateImports(compiled)
}

func (s *Sandbox) Run(ctx context.Context, wasm []byte, input []byte, entrypoint string) ([]byte, error) {
	if len(wasm) == 0 {
		return nil, errors.New("sandbox: wasm module is empty")
	}
	if len(input) > s.cfg.MaxInputBytes {
		return nil, fmt.Errorf("sandbox: input %d bytes exceeds limit %d", len(input), s.cfg.MaxInputBytes)
	}
	if entrypoint == "" {
		entrypoint = "run"
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.TimeoutMs)*time.Millisecond)
	defer cancel()
	rt := wazero.NewRuntimeWithConfig(runCtx, s.config())
	defer rt.Close(runCtx)
	if err := s.instantiateHost(runCtx, rt); err != nil {
		return nil, fmt.Errorf("sandbox: host module: %w", err)
	}
	compiled, err := rt.CompileModule(runCtx, wasm)
	if err != nil {
		return nil, fmt.Errorf("sandbox: compile module: %w", err)
	}
	if err := s.validateImports(compiled); err != nil {
		return nil, err
	}
	mod, err := rt.InstantiateModule(runCtx, compiled, wazero.NewModuleConfig().WithName("").WithStartFunctions().WithArgs().WithStdout(io.Discard).WithStderr(io.Discard))
	if err != nil {
		return nil, fmt.Errorf("sandbox: instantiate module: %w", err)
	}
	defer mod.Close(runCtx)
	mem := mod.Memory()
	if mem == nil {
		return nil, errors.New("sandbox: module has no exported memory")
	}
	outCap := s.cfg.MaxOutputBytes
	if uint32(len(input))+sandboxInputOffset > sandboxOutputOffset || outCap > (1<<20) {
		return nil, errors.New("sandbox: invalid buffer layout")
	}
	if !mem.Write(sandboxInputOffset, input) {
		return nil, errors.New("sandbox: input write out of bounds")
	}
	fn := mod.ExportedFunction(entrypoint)
	if fn == nil {
		return nil, fmt.Errorf("sandbox: entrypoint %q not exported", entrypoint)
	}
	results, err := fn.Call(runCtx, uint64(sandboxInputOffset), uint64(len(input)), uint64(sandboxOutputOffset), uint64(outCap))
	if err != nil {
		return nil, fmt.Errorf("sandbox: execute: %w", err)
	}
	if len(results) != 1 {
		return nil, errors.New("sandbox: entrypoint must return one i32 length")
	}
	outLen := int32(results[0])
	if outLen < 0 || int(outLen) > outCap {
		return nil, fmt.Errorf("sandbox: output length %d out of range", outLen)
	}
	out, ok := mem.Read(sandboxOutputOffset, uint32(outLen))
	if !ok {
		return nil, errors.New("sandbox: output read out of bounds")
	}
	return append([]byte(nil), out...), nil
}
