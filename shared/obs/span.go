package obs

import (
	"strconv"
	"time"
)

type Span struct {
	TraceID      string            `json:"trace_id"`
	W3CTraceID   string            `json:"w3c_trace_id"`
	SpanID       string            `json:"span_id"`
	ParentSpanID string            `json:"parent_span_id,omitempty"`
	Name         string            `json:"name"`
	Component    string            `json:"component"`
	StartMs      int64             `json:"start_ms"`
	EndMs        int64             `json:"end_ms"`
	DurationMs   float64           `json:"duration_ms"`
	Status       string            `json:"status"`
	Attributes   map[string]string `json:"attributes,omitempty"`
}

func nowUnixNanoString() string {
	return strconv.FormatInt(time.Now().UnixNano(), 10)
}
