package ir

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"agentos/tool"
)

func (t *Tool) Handler(resolve CredentialResolver) tool.Handler {
	return func(ctx context.Context, req tool.Request) (out *tool.Result, err error) {
		defer func() {
			if r := recover(); r != nil {
				out = failure("tool_panic", "tool handler panic")
				err = nil
			}
		}()
		return t.Invoke(ctx, req.Args, resolve), nil
	}
}

func (t *Tool) Invoke(ctx context.Context, args map[string]any, resolve CredentialResolver) *tool.Result {
	if args == nil {
		args = map[string]any{}
	}
	prepared := t.applyDefaults(args)
	if err := validateArguments(t.inputSchema, prepared); err != nil {
		return failure("invalid_params", err.Error())
	}
	switch t.Kind {
	case "workflow":
		structured, err := t.workflow.run(ctx, prepared, resolve)
		if err != nil {
			return resultFromError(err)
		}
		raw, merr := json.Marshal(structured)
		if merr != nil {
			return failure("ir_error", "encode workflow result failed")
		}
		return &tool.Result{
			Content:           []map[string]any{{"type": "text", "text": string(raw)}},
			StructuredContent: structured,
		}
	case "cli":
		return t.cli.invoke(ctx, prepared, resolve)
	default:
		return failure("ir_error", "unsupported tool kind")
	}
}

func (t *Tool) applyDefaults(args map[string]any) map[string]any {
	out := make(map[string]any, len(args))
	for k, v := range args {
		out[k] = v
	}
	if t.Kind == "workflow" && t.workflow != nil {
		for _, in := range t.workflow.workflow.Inputs {
			if _, ok := out[in.Name]; !ok && in.Default != nil {
				out[in.Name] = in.Default
			}
		}
	}
	if t.Kind == "cli" && t.cli != nil && t.cli.tool != nil {
		for i := range t.cli.tool.Args {
			arg := &t.cli.tool.Args[i]
			if _, ok := out[arg.Name]; !ok && arg.Default != nil {
				out[arg.Name] = arg.Default
			}
		}
	}
	return out
}

func failure(code, message string) *tool.Result {
	text := code
	if message != "" {
		text = code + ": " + message
	}
	return &tool.Result{
		Content: []map[string]any{{"type": "text", "text": text}},
		IsError: true,
	}
}

func resultFromError(err error) *tool.Result {
	if e, ok := err.(*execError); ok {
		return failure(e.code, e.msg)
	}
	return failure("ir_error", sanitizeErrorMessage(err.Error()))
}

func sanitizeErrorMessage(msg string) string {
	if len(msg) > 300 {
		return msg[:300]
	}
	return msg
}

func validateArguments(schema map[string]any, args map[string]any) error {
	if schema == nil {
		return nil
	}
	if err := validateRequiredArgs(schema, args); err != nil {
		return err
	}
	return validateProvidedArgs(schema, args)
}

func validateRequiredArgs(schema map[string]any, args map[string]any) error {
	switch req := schema["required"].(type) {
	case []string:
		for _, name := range req {
			if _, present := args[name]; !present {
				return fmt.Errorf("missing required argument %q", name)
			}
		}
	case []any:
		for _, item := range req {
			name, _ := item.(string)
			if name == "" {
				continue
			}
			if _, present := args[name]; !present {
				return fmt.Errorf("missing required argument %q", name)
			}
		}
	}
	return nil
}

func validateProvidedArgs(schema map[string]any, args map[string]any) error {
	props, _ := schema["properties"].(map[string]any)
	for name, val := range args {
		prop, ok := props[name].(map[string]any)
		if !ok {
			continue
		}
		if err := validateArgValue(name, val, prop); err != nil {
			return err
		}
	}
	return nil
}

func validateArgValue(name string, val any, prop map[string]any) error {
	if val == nil {
		return nil
	}
	if typ, ok := prop["type"]; ok {
		if !matchesSchemaType(val, typ) {
			return fmt.Errorf("argument %q has invalid type", name)
		}
	}
	if enum, ok := prop["enum"].([]any); ok && len(enum) > 0 {
		found := false
		for _, allowed := range enum {
			if jsonValuesEqual(val, allowed) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("argument %q is not an allowed value", name)
		}
	}
	return nil
}

func matchesSchemaType(val any, typ any) bool {
	switch t := typ.(type) {
	case string:
		return matchesSingleType(val, t)
	case []any:
		for _, item := range t {
			if s, ok := item.(string); ok && matchesSingleType(val, s) {
				return true
			}
		}
		return false
	}
	return true
}

func matchesSingleType(val any, typ string) bool {
	switch typ {
	case "string":
		_, ok := val.(string)
		return ok
	case "boolean":
		_, ok := val.(bool)
		return ok
	case "integer":
		return isIntegerValue(val)
	case "number":
		return isNumberValue(val)
	case "array":
		_, ok := val.([]any)
		return ok
	case "object":
		_, ok := val.(map[string]any)
		return ok
	case "null":
		return val == nil
	}
	return true
}

func isIntegerValue(val any) bool {
	switch t := val.(type) {
	case int, int8, int16, int32, int64:
		return true
	case float64:
		return t == math.Trunc(t)
	case float32:
		return t == float32(math.Trunc(float64(t)))
	case json.Number:
		_, err := t.Int64()
		return err == nil
	}
	return false
}

func isNumberValue(val any) bool {
	switch val.(type) {
	case int, int8, int16, int32, int64, float32, float64, json.Number:
		return true
	}
	return false
}

func jsonValuesEqual(a, b any) bool {
	ab, err1 := json.Marshal(a)
	bb, err2 := json.Marshal(b)
	if err1 != nil || err2 != nil {
		return false
	}
	return strings.TrimSpace(string(ab)) == strings.TrimSpace(string(bb))
}
