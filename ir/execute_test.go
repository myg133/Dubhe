package ir

import (
	"context"
	"strings"
	"testing"

	"agentos/tool"
)

func TestToolHandlerRecoversPanic(t *testing.T) {
	broken := &Tool{Name: "broken.tool", Kind: "workflow", workflow: &workflowExec{}}
	res, err := broken.Handler(nil)(context.Background(), tool.Request{ToolName: "broken.tool"})
	if err != nil {
		t.Fatalf("panic should be converted to result, got err %v", err)
	}
	if res == nil || !res.IsError || !strings.Contains(res.RawText(), "tool_panic") {
		t.Fatalf("panic result mismatch: %+v", res)
	}
}
