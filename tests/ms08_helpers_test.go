package tests

import (
	"encoding/json"
	"testing"
	"time"
)

func asSlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func mustStatus(t *testing.T, want, got int, body map[string]any, what string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: status=%d want=%d body=%v", what, got, want, body)
	}
}

func findMapBy(list []any, key, val string) map[string]any {
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if asStr(m[key]) == val {
			return m
		}
	}
	return nil
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func asNum(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case int:
		return float64(t)
	case int64:
		return float64(t)
	}
	return 0
}

func ms08NowMs() int64 { return time.Now().UnixMilli() }
