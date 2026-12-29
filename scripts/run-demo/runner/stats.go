package main

import (
	"agentos/scripts/e2e/harness"
)

func asMap(v any) map[string]any {
	return harness.AsMap(v)
}

func asList(v any) []any {
	return harness.AsList(v)
}

func asStr(v any) string {
	return harness.AsStr(v)
}

func asNum(v any) float64 {
	return harness.AsNum(v)
}

func asBool(v any) bool {
	return harness.AsBool(v)
}

func short(s string) string {
	return harness.Short(s, 14)
}

func statNum(st map[string]any, key string) int64 {
	return harness.StatNum(st, key)
}

func funnelNum(st map[string]any, key string) int64 {
	f := asMap(st["funnel"])
	return int64(asNum(f[key]))
}

func tasksTotal(st map[string]any) int64 {
	t := asMap(st["tasks"])
	return int64(asNum(t["total"]))
}

func ackedCursorOf(st map[string]any, source string) int64 {
	return harness.AckedCursorOf(st, source)
}

func manifestIDOf(task map[string]any) string {
	m := asMap(task["manifest"])
	return asStr(m["manifest_id"])
}
