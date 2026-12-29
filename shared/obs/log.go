package obs

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

type LogEntry struct {
	TimestampMs int64          `json:"ts_ms"`
	Level       string         `json:"level"`
	Component   string         `json:"component"`
	Message     string         `json:"msg"`
	TraceID     string         `json:"trace_id,omitempty"`
	SpanID      string         `json:"span_id,omitempty"`
	TaskID      string         `json:"task_id,omitempty"`
	AuditID     string         `json:"audit_id,omitempty"`
	EventType   string         `json:"event_type,omitempty"`
	Fields      map[string]any `json:"fields,omitempty"`
}

func (r *Recorder) Log(level, component, msg string, fields map[string]any) {
	if level == "" {
		level = "info"
	}
	entry := LogEntry{
		TimestampMs: r.nowMs(),
		Level:       strings.ToLower(level),
		Component:   component,
		Message:     msg,
	}
	clean := map[string]any{}
	for k, v := range fields {
		switch k {
		case "trace_id":
			entry.TraceID = fmt.Sprint(v)
		case "span_id":
			entry.SpanID = fmt.Sprint(v)
		case "task_id":
			entry.TaskID = fmt.Sprint(v)
		case "audit_id":
			entry.AuditID = fmt.Sprint(v)
		case "event_type":
			entry.EventType = fmt.Sprint(v)
		default:
			clean[k] = v
		}
	}
	if len(clean) > 0 {
		entry.Fields = clean
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	r.mu.Lock()
	r.logs = append(r.logs, entry)
	maxLogs := r.cfg.MaxLogs
	if maxLogs <= 0 {
		maxLogs = 1000
	}
	if len(r.logs) > maxLogs {
		drop := len(r.logs) - maxLogs
		r.logs = append([]LogEntry(nil), r.logs[drop:]...)
		if r.exportedLog >= drop {
			r.exportedLog -= drop
		} else {
			r.exportedLog = 0
		}
	}
	logPath := r.cfg.LogFile
	disabled := r.cfg.Disabled
	r.mu.Unlock()
	if logPath != "" && !disabled {
		if f, ferr := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); ferr == nil {
			_, _ = f.Write(append(line, '\n'))
			_ = f.Close()
		}
	}
}

func (r *Recorder) LogWithContext(ctx context.Context, level, component, msg string, fields map[string]any) {
	if fields == nil {
		fields = map[string]any{}
	}
	if tc := TraceFromContext(ctx); tc.TraceID != "" {
		if _, ok := fields["trace_id"]; !ok {
			fields["trace_id"] = tc.TraceID
		}
		if _, ok := fields["span_id"]; !ok && tc.SpanID != "" {
			fields["span_id"] = tc.SpanID
		}
	}
	r.Log(level, component, msg, fields)
}
