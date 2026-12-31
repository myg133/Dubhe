package inference

import (
	"context"
	"strings"
	"testing"
)

func TestParseStepRefToken(t *testing.T) {
	valid := []string{
		"step.1.result.id",
		"step.2.result.data.ticket_id",
		"step.12.result.a.b.c.d",
	}
	for _, tok := range valid {
		ref, err := ParseStepRefToken(tok)
		if err != nil {
			t.Fatalf("valid token %q rejected: %v", tok, err)
		}
		if ref.Step < 1 || len(ref.Path) < 1 || len(ref.Path) > MaxStepRefPathDepth {
			t.Fatalf("unexpected ref for %q: %+v", tok, ref)
		}
	}
	invalid := []string{
		"step",
		"step.0.result.id",
		"step.1.result",
		"step.1.id",
		"step.1.result.a.b.c.d.e",
		"step.1.result.bad-field",
		"step.1000.result.id",
		"step.1.result." + strings.Repeat("a", 70),
		"step.1.result." + strings.Repeat("a", 100),
	}
	for _, tok := range invalid {
		if _, err := ParseStepRefToken(tok); err == nil {
			t.Fatalf("invalid token %q accepted", tok)
		}
	}
}

func mockStepRefRequest(proc string) *Request {
	return &Request{
		TaskID: "task-1", RunID: "run-1", DeptID: "it-ops", Requester: "requester",
		IntentSummary: "step ref test",
		Event:         map[string]any{"payload": map[string]any{"id": "item-1"}},
		Skill: &SkillContext{
			SkillID: "skill-1", Version: "1.0.0", Content: "# skill", ProcedureJSON: proc,
			BoundTools: []string{"svc.read", "svc.write"},
		},
		Tools: []ToolContext{{Name: "svc.read"}, {Name: "svc.write"}},
	}
}

func TestMockPreservesStepRefsForDeferredResolution(t *testing.T) {
	proc := `{"steps":[{"tool":"svc.read","params":{"id":"{{event.payload.id}}"},"reason":"read"},{"tool":"svc.write","params":{"id":"{{step.1.result.item_id}}","n":"{{step.1.result.count}}","label":"ref-{{step.1.result.item_id}}"},"reason":"write"}]}`
	dec, err := NewMock("mock-deterministic-v1").Decide(context.Background(), mockStepRefRequest(proc))
	if err != nil {
		t.Fatalf("mock decide failed: %v", err)
	}
	if len(dec.Steps) != 2 {
		t.Fatalf("expected 2 steps, got %d", len(dec.Steps))
	}
	first := dec.Steps[0].Params
	if first["id"] != "item-1" {
		t.Fatalf("step 1 event param not rendered: %v", first)
	}
	second := dec.Steps[1].Params
	if second["id"] != "{{step.1.result.item_id}}" {
		t.Fatalf("step 2 id should stay as placeholder, got %v", second["id"])
	}
	if second["n"] != "{{step.1.result.count}}" {
		t.Fatalf("step 2 n should stay as placeholder, got %v", second["n"])
	}
	if second["label"] != "ref-{{step.1.result.item_id}}" {
		t.Fatalf("step 2 embedded placeholder unexpected: %v", second["label"])
	}
}

func TestMockRejectsNonPriorAndMalformedStepRefs(t *testing.T) {
	cases := []string{
		`{"steps":[{"tool":"svc.read","params":{"id":"{{step.1.result.id}}"},"reason":"self"}]}`,
		`{"steps":[{"tool":"svc.read","params":{"id":"{{event.payload.id}}"},"reason":"read"},{"tool":"svc.write","params":{"id":"{{step.2.result.id}}"},"reason":"self"}]}`,
		`{"steps":[{"tool":"svc.read","params":{"id":"{{event.payload.id}}"},"reason":"read"},{"tool":"svc.write","params":{"id":"{{step.1.id}}"},"reason":"bad"}]}`,
		`{"steps":[{"tool":"svc.read","params":{"id":"{{event.payload.id}}"},"reason":"read"},{"tool":"svc.write","params":{"id":"{{step.1.result.a.b.c.d.e}}"},"reason":"deep"}]}`,
	}
	for i, proc := range cases {
		if _, err := NewMock("mock-deterministic-v1").Decide(context.Background(), mockStepRefRequest(proc)); err == nil {
			t.Fatalf("case %d expected error for procedure %s", i, proc)
		}
	}
}
