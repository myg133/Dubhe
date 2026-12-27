package obs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
)

type Config struct {
	ServiceName      string  `json:"service_name,omitempty"`
	OTLPEndpoint     string  `json:"otlp_endpoint,omitempty"`
	ExportIntervalMs int64   `json:"export_interval_ms,omitempty"`
	ExportTimeoutMs  int64   `json:"export_timeout_ms,omitempty"`
	LogFile          string  `json:"log_file,omitempty"`
	TraceSampleRate  float64 `json:"trace_sample_rate,omitempty"`
	MaxSpans         int     `json:"max_spans,omitempty"`
	MaxLogs          int     `json:"max_logs,omitempty"`
	Disabled         bool    `json:"disabled,omitempty"`
}

type TraceContext struct {
	TraceID string
	SpanID  string
	Flags   string
}

type traceCtxKey struct{}

func NewTraceID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		sum := sha256.Sum256([]byte(nowUnixNanoString()))
		return hex.EncodeToString(sum[:16])
	}
	return hex.EncodeToString(b)
}

func NewSpanID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		sum := sha256.Sum256([]byte(nowUnixNanoString() + "span"))
		return hex.EncodeToString(sum[:8])
	}
	return hex.EncodeToString(b)
}

func IsHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') {
			continue
		}
		return false
	}
	return true
}

func W3CTraceID(traceID string) string {
	t := strings.ToLower(strings.TrimSpace(traceID))
	if IsHex(t, 32) && t != strings.Repeat("0", 32) {
		return t
	}
	sum := sha256.Sum256([]byte(traceID))
	return hex.EncodeToString(sum[:16])
}

func NormalizeSpanID(spanID string) string {
	s := strings.ToLower(strings.TrimSpace(spanID))
	if IsHex(s, 16) && s != strings.Repeat("0", 16) {
		return s
	}
	return NewSpanID()
}

func FormatTraceparent(traceID, spanID string) string {
	return "00-" + W3CTraceID(traceID) + "-" + NormalizeSpanID(spanID) + "-01"
}

func ParseTraceparent(raw string) (TraceContext, bool) {
	s := strings.TrimSpace(raw)
	if i := strings.Index(s, ","); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	parts := strings.Split(s, "-")
	if len(parts) < 4 {
		return TraceContext{}, false
	}
	if parts[0] != "00" && parts[0] != "01" {
		return TraceContext{}, false
	}
	traceID := strings.ToLower(parts[1])
	spanID := strings.ToLower(parts[2])
	flags := strings.ToLower(parts[3])
	if !IsHex(traceID, 32) || traceID == strings.Repeat("0", 32) {
		return TraceContext{}, false
	}
	if !IsHex(spanID, 16) || spanID == strings.Repeat("0", 16) {
		return TraceContext{}, false
	}
	if !IsHex(flags, 2) {
		flags = "01"
	}
	return TraceContext{TraceID: traceID, SpanID: spanID, Flags: flags}, true
}

func ContextWithTrace(ctx context.Context, tc TraceContext) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if tc.Flags == "" {
		tc.Flags = "01"
	}
	return context.WithValue(ctx, traceCtxKey{}, tc)
}

func TraceFromContext(ctx context.Context) TraceContext {
	if ctx == nil {
		return TraceContext{}
	}
	if v, ok := ctx.Value(traceCtxKey{}).(TraceContext); ok {
		return v
	}
	return TraceContext{}
}

func TraceIDFromContext(ctx context.Context) string {
	tc := TraceFromContext(ctx)
	if tc.TraceID != "" {
		return tc.TraceID
	}
	return ""
}

func ContextWithTraceID(ctx context.Context, traceID string) context.Context {
	if strings.TrimSpace(traceID) == "" {
		return ctx
	}
	tc := TraceFromContext(ctx)
	if tc.TraceID == traceID && tc.SpanID != "" {
		return ContextWithTrace(ctx, tc)
	}
	return ContextWithTrace(ctx, TraceContext{TraceID: traceID, Flags: "01"})
}

func ExtractTraceparent(r *http.Request) TraceContext {
	if r == nil {
		return TraceContext{}
	}
	if tc, ok := ParseTraceparent(r.Header.Get("traceparent")); ok {
		return tc
	}
	if x := strings.TrimSpace(r.Header.Get("X-Trace-Id")); x != "" {
		return TraceContext{TraceID: x, Flags: "01"}
	}
	return TraceContext{}
}

func InjectTraceparent(ctx context.Context, h http.Header) {
	if h == nil {
		return
	}
	tc := TraceFromContext(ctx)
	if tc.TraceID == "" {
		return
	}
	if tc.SpanID == "" {
		tc.SpanID = NewSpanID()
	}
	h.Set("traceparent", FormatTraceparent(tc.TraceID, tc.SpanID))
}
