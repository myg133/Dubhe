package tool

import (
	"context"
	"strings"
	"testing"
)

func testEntry(name string, src Source) Entry {
	return Entry{
		Name: name, Source: src, Description: "desc", InputSchema: `{"type":"object"}`,
		SideEffect: SideEffectReadOnly, Sensitivity: "S1", Idempotent: true,
		Rollback: "none", Handler: func(ctx context.Context, req Request) (*Result, error) {
			return &Result{Content: []map[string]any{{"type": "text", "text": "ok"}}}, nil
		},
	}
}

func TestRegistryRegisterConflictAndLookup(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(testEntry("up.one", Source{Kind: SourceUpstream, Name: "up"})); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(testEntry("up.two", Source{Kind: SourceUpstream, Name: "up"})); err != nil {
		t.Fatal(err)
	}
	err := reg.Register(testEntry("up.one", Source{Kind: SourceWasmSandbox, Name: SourceNameWasmSandbox}))
	if err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("duplicate tool name must conflict: %v", err)
	}
	if reg.Len() != 2 {
		t.Fatalf("registry len=%d want 2", reg.Len())
	}
	entries := reg.Entries()
	if len(entries) != 2 || entries[0].Name != "up.one" || entries[1].Name != "up.two" {
		t.Fatalf("entries not sorted: %+v", entries)
	}
	e, ok := reg.Get("up.one")
	if !ok || e.Handler == nil || e.Source.Kind != SourceUpstream || e.Source.Label() != "upstream:up" || e.Source.MCPServer() != "up" {
		t.Fatalf("lookup entry unexpected: %+v", e)
	}
	res, err := e.Handler(context.Background(), Request{ToolName: "up.one"})
	if err != nil || res.RawText() != "ok" {
		t.Fatalf("handler result unexpected: res=%+v err=%v", res, err)
	}
}

func TestRegistryValidationAndNilSafety(t *testing.T) {
	var nilReg *Registry
	if nilReg.Len() != 0 || nilReg.Entries() != nil {
		t.Fatal("nil registry must be safe")
	}
	if _, ok := nilReg.Get("x"); ok {
		t.Fatal("nil registry lookup must miss")
	}
	reg := NewRegistry()
	if err := reg.Register(Entry{Name: " ", Source: Source{Kind: SourceIR}}); err == nil {
		t.Fatal("blank name must be rejected")
	}
	if err := reg.Register(Entry{Name: "x"}); err == nil {
		t.Fatal("missing source kind must be rejected")
	}
	if err := reg.Register(Entry{Name: " padded", Source: Source{Kind: SourceIR}}); err == nil {
		t.Fatal("padded name must be rejected")
	}
}

func TestSourceLabelsAndReservedNames(t *testing.T) {
	cases := []struct {
		src    Source
		label  string
		server string
	}{
		{Source{Kind: SourceBuiltin, Name: "osops"}, "builtin:osops", "osops"},
		{Source{Kind: SourceUpstream, Name: "up"}, "upstream:up", "up"},
		{Source{Kind: SourceIR, Name: "ir"}, "ir", "ir"},
		{Source{Kind: SourceWasmSandbox, Name: "wasm-sandbox"}, "wasm-sandbox", "wasm-sandbox"},
		{Source{Kind: SourceBoundedLoop, Name: "bounded-loop"}, "bounded-loop", "bounded-loop"},
	}
	for _, tc := range cases {
		if tc.src.Label() != tc.label || tc.src.MCPServer() != tc.server {
			t.Fatalf("source %+v label=%q server=%q", tc.src, tc.src.Label(), tc.src.MCPServer())
		}
	}
	for _, name := range []string{"osops", "armops", "desktop", "simcloud", "anchor", "ir", "wasm-sandbox", "bounded-loop"} {
		if !ReservedSourceName(name) {
			t.Fatalf("%s must be reserved", name)
		}
	}
	if ReservedSourceName("alerting-demo") {
		t.Fatal("normal upstream name must not be reserved")
	}
	for _, name := range []string{"osops", "armops", "desktop", "simcloud", "anchor"} {
		if !KnownBuiltinGroup(name) {
			t.Fatalf("%s must be a known builtin group", name)
		}
	}
	if KnownBuiltinGroup("unknown") || BuiltinGroupRegistered("osops") {
		t.Fatal("unknown group or unregistered builtin group reported as available")
	}
	if err := RegisterBuiltinGroup("unknown"); err == nil {
		t.Fatal("unknown builtin group registration must fail")
	}
}
