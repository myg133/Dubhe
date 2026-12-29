package obs

import (
	"context"
	"strconv"
	"strings"
	"sync"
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

func StartSpan(ctx context.Context, name, component string, attrs map[string]string) (context.Context, *SpanHandle) {
	rec := Default()
	tc := TraceFromContext(ctx)
	if tc.TraceID == "" {
		tc = TraceContext{TraceID: NewTraceID(), Flags: "01"}
	}
	parent := tc.SpanID
	spanID := NewSpanID()
	span := Span{
		TraceID:      tc.TraceID,
		W3CTraceID:   W3CTraceID(tc.TraceID),
		SpanID:       spanID,
		ParentSpanID: parent,
		Name:         name,
		Component:    component,
		StartMs:      rec.nowMs(),
		Attributes:   cloneAttrs(attrs),
	}
	ctx = ContextWithTrace(ctx, TraceContext{TraceID: tc.TraceID, SpanID: spanID, Flags: "01"})
	return ctx, &SpanHandle{rec: rec, span: span, start: time.Now()}
}

func StartSpanTrace(traceID, parentSpanID, name, component string, attrs map[string]string) context.Context {
	if strings.TrimSpace(traceID) == "" {
		traceID = NewTraceID()
	}
	rec := Default()
	spanID := NewSpanID()
	span := Span{
		TraceID:      traceID,
		W3CTraceID:   W3CTraceID(traceID),
		SpanID:       spanID,
		ParentSpanID: parentSpanID,
		Name:         name,
		Component:    component,
		StartMs:      rec.nowMs(),
		Attributes:   cloneAttrs(attrs),
	}
	rec.recordSpan(&span)
	ctx := ContextWithTrace(context.Background(), TraceContext{TraceID: traceID, SpanID: spanID, Flags: "01"})
	ctx = context.WithValue(ctx, finishedSpanKey{}, spanID)
	return ctx
}

type finishedSpanKey struct{}

func cloneAttrs(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

type SpanHandle struct {
	mu    sync.Mutex
	rec   *Recorder
	span  Span
	start time.Time
	ended bool
}

func (h *SpanHandle) SetAttr(k, v string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.span.Attributes == nil {
		h.span.Attributes = map[string]string{}
	}
	h.span.Attributes[k] = v
}

func (h *SpanHandle) End(status string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.ended {
		h.mu.Unlock()
		return
	}
	h.ended = true
	if status == "" {
		status = "ok"
	}
	h.span.Status = status
	h.span.EndMs = h.rec.nowMs()
	h.span.DurationMs = float64(time.Since(h.start).Microseconds()) / 1000.0
	if h.span.DurationMs < 0 {
		h.span.DurationMs = 0
	}
	span := h.span
	h.mu.Unlock()
	h.rec.recordSpan(&span)
}

func (r *Recorder) recordSpan(span *Span) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cfg.TraceSampleRate > 0 && r.cfg.TraceSampleRate < 1 {
		b, err := strconv.ParseUint(W3CTraceID(span.TraceID)[:2], 16, 8)
		if err == nil && float64(b)/255.0 >= r.cfg.TraceSampleRate {
			return
		}
	}
	r.spans = append(r.spans, *span)
	maxSpans := r.cfg.MaxSpans
	if maxSpans <= 0 {
		maxSpans = 2000
	}
	if len(r.spans) > maxSpans {
		drop := len(r.spans) - maxSpans
		r.spans = append([]Span(nil), r.spans[drop:]...)
		if r.exportedSpan >= drop {
			r.exportedSpan -= drop
		} else {
			r.exportedSpan = 0
		}
	}
}
