package obs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

type OTLPStats struct {
	Enabled     bool   `json:"enabled"`
	Endpoint    string `json:"endpoint,omitempty"`
	Exports     int64  `json:"exports"`
	Errors      int64  `json:"errors"`
	MetricsSent int64  `json:"metrics_sent"`
	SpansSent   int64  `json:"spans_sent"`
	LogsSent    int64  `json:"logs_sent"`
	LastError   string `json:"last_error,omitempty"`
}

func (r *Recorder) configure(cfg Config, component string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if component != "" {
		r.component = component
	}
	if cfg.ServiceName == "" && component != "" {
		cfg.ServiceName = component
	}
	if cfg.ExportIntervalMs <= 0 {
		cfg.ExportIntervalMs = 500
	}
	if cfg.ExportTimeoutMs <= 0 {
		cfg.ExportTimeoutMs = 3000
	}
	if cfg.TraceSampleRate <= 0 {
		cfg.TraceSampleRate = 1
	}
	if cfg.MaxSpans <= 0 {
		cfg.MaxSpans = 2000
	}
	if cfg.MaxLogs <= 0 {
		cfg.MaxLogs = 1000
	}
	r.cfg = cfg
	if !cfg.Disabled && strings.TrimSpace(cfg.OTLPEndpoint) != "" {
		if r.exportCancel == nil || r.otlp.Endpoint != cfg.OTLPEndpoint {
			r.startExporterLocked()
		}
	}
}

func (r *Recorder) startExporterLocked() {
	if r.exportCancel != nil {
		r.exportCancel()
		if r.exportDone != nil {
			done := r.exportDone
			r.exportCancel = nil
			r.mu.Unlock()
			<-done
			r.mu.Lock()
		}
	}
	r.exportGen++
	gen := r.exportGen
	endpoint := r.cfg.OTLPEndpoint
	interval := time.Duration(r.cfg.ExportIntervalMs) * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	r.exportCancel = cancel
	r.exportDone = done
	r.otlp.Enabled = true
	r.otlp.Endpoint = endpoint
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				r.mu.Lock()
				active := r.exportGen == gen
				r.mu.Unlock()
				if !active {
					return
				}
				_ = r.ExportOnce(context.Background())
			}
		}
	}()
}

func (r *Recorder) shutdown(ctx context.Context) {
	r.mu.Lock()
	cancel := r.exportCancel
	done := r.exportDone
	r.exportCancel = nil
	r.exportDone = nil
	r.mu.Unlock()
	if cancel != nil {
		_ = r.ExportOnce(ctx)
		cancel()
		if done != nil {
			select {
			case <-done:
			case <-ctx.Done():
			}
		}
	}
}

func (r *Recorder) ExportNow(ctx context.Context) error {
	return r.ExportOnce(ctx)
}

var errNoEndpoint = errors.New("obs: otlp endpoint is not configured")

func (r *Recorder) ExportOnce(ctx context.Context) error {
	r.mu.Lock()
	endpoint := strings.TrimSpace(r.cfg.OTLPEndpoint)
	disabled := r.cfg.Disabled
	timeoutMs := r.cfg.ExportTimeoutMs
	r.mu.Unlock()
	if disabled || endpoint == "" {
		return errNoEndpoint
	}
	if timeoutMs <= 0 {
		timeoutMs = 3000
	}
	metrics, traces, logs := r.buildOTLPPayloads()
	client := &http.Client{Timeout: time.Duration(timeoutMs) * time.Millisecond}
	var firstErr error
	if metrics != nil {
		if err := postOTLP(ctx, client, endpoint+"/v1/metrics", metrics); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if traces != nil {
		if err := postOTLP(ctx, client, endpoint+"/v1/traces", traces); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if logs != nil {
		if err := postOTLP(ctx, client, endpoint+"/v1/logs", logs); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	r.recordExportResult(firstErr)
	return firstErr
}

func postOTLP(ctx context.Context, client *http.Client, url string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(string(raw)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("otlp export %s: HTTP %d", url, resp.StatusCode)
	}
	return nil
}

func otlpAttrValue(v any) map[string]any {
	switch t := v.(type) {
	case int:
		return map[string]any{"intValue": strconv.FormatInt(int64(t), 10)}
	case int64:
		return map[string]any{"intValue": strconv.FormatInt(t, 10)}
	case float64:
		return map[string]any{"doubleValue": t}
	case bool:
		return map[string]any{"boolValue": t}
	default:
		return map[string]any{"stringValue": fmt.Sprint(v)}
	}
}

func otlpAttrs(labels map[string]string) []map[string]any {
	if len(labels) == 0 {
		return []map[string]any{}
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		out = append(out, map[string]any{"key": k, "value": map[string]any{"stringValue": labels[k]}})
	}
	return out
}

func resourceObj(serviceName string) map[string]any {
	if serviceName == "" {
		serviceName = "agentos"
	}
	return map[string]any{
		"attributes": []map[string]any{
			{"key": "service.name", "value": map[string]any{"stringValue": serviceName}},
			{"key": "telemetry.sdk.name", "value": map[string]any{"stringValue": "agentos-obs"}},
		},
	}
}

func (r *Recorder) buildOTLPPayloads() (metrics any, traces any, logs any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.counters) == 0 && len(r.gauges) == 0 && len(r.hists) == 0 && len(r.spans) == 0 && len(r.logs) == 0 {
		return nil, nil, nil
	}
	nowNs := strconv.FormatInt(r.now().UnixNano(), 10)
	startNs := strconv.FormatInt(time.UnixMilli(r.startMs).UnixNano(), 10)
	service := r.cfg.ServiceName
	var metricList []map[string]any
	names := make([]string, 0, len(r.counters))
	for name := range r.counters {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		series := r.counters[name]
		if len(series) == 0 {
			continue
		}
		keys := make([]string, 0, len(series))
		for k := range series {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		points := make([]map[string]any, 0, len(keys))
		for _, k := range keys {
			item := series[k]
			points = append(points, map[string]any{
				"attributes":        otlpAttrs(item.labels),
				"startTimeUnixNano": startNs,
				"timeUnixNano":      nowNs,
				"asInt":             strconv.FormatInt(item.value, 10),
			})
		}
		metricList = append(metricList, map[string]any{
			"name": name,
			"unit": "1",
			"sum": map[string]any{
				"dataPoints":             points,
				"aggregationTemporality": 2,
				"isMonotonic":            true,
			},
		})
	}
	names = names[:0]
	for name := range r.gauges {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		series := r.gauges[name]
		if len(series) == 0 {
			continue
		}
		keys := make([]string, 0, len(series))
		for k := range series {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		points := make([]map[string]any, 0, len(keys))
		for _, k := range keys {
			item := series[k]
			points = append(points, map[string]any{
				"attributes":   otlpAttrs(item.labels),
				"timeUnixNano": nowNs,
				"asDouble":     item.value,
			})
		}
		metricList = append(metricList, map[string]any{
			"name":  name,
			"unit":  "1",
			"gauge": map[string]any{"dataPoints": points},
		})
	}
	names = names[:0]
	for name := range r.hists {
		names = append(names, name)
	}
	sort.Strings(names)
	bounds := []float64{1, 5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000}
	for _, name := range names {
		series := r.hists[name]
		if len(series) == 0 {
			continue
		}
		keys := make([]string, 0, len(series))
		for k := range series {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		points := make([]map[string]any, 0, len(keys))
		for _, k := range keys {
			item := series[k]
			bucketCounts := make([]string, len(bounds)+1)
			counts := make([]int64, len(bounds)+1)
			for _, v := range item.values {
				idx := len(bounds)
				for i, b := range bounds {
					if v <= b {
						idx = i
						break
					}
				}
				counts[idx]++
			}
			for i, c := range counts {
				bucketCounts[i] = strconv.FormatInt(c, 10)
			}
			points = append(points, map[string]any{
				"attributes":        otlpAttrs(item.labels),
				"startTimeUnixNano": startNs,
				"timeUnixNano":      nowNs,
				"count":             strconv.FormatInt(item.count, 10),
				"sum":               item.sum,
				"min":               item.min,
				"max":               item.max,
				"bucketCounts":      bucketCounts,
				"explicitBounds":    bounds,
			})
		}
		metricList = append(metricList, map[string]any{
			"name": name,
			"unit": "ms",
			"histogram": map[string]any{
				"dataPoints":             points,
				"aggregationTemporality": 2,
			},
		})
	}
	if len(metricList) > 0 {
		metrics = map[string]any{
			"resourceMetrics": []map[string]any{{
				"resource": resourceObj(service),
				"scopeMetrics": []map[string]any{{
					"scope":   map[string]any{"name": "agentos", "version": "0.1.0"},
					"metrics": metricList,
				}},
			}},
		}
		r.otlp.MetricsSent += int64(len(metricList))
	}

	spanStart := r.exportedSpan
	if spanStart < 0 || spanStart > len(r.spans) {
		spanStart = 0
	}
	newSpans := r.spans[spanStart:]
	if len(newSpans) > 0 {
		spanList := make([]map[string]any, 0, len(newSpans))
		for _, sp := range newSpans {
			attrs := otlpAttrs(map[string]string{"component": sp.Component})
			for k, v := range sp.Attributes {
				attrs = append(attrs, map[string]any{"key": k, "value": map[string]any{"stringValue": v}})
			}
			statusCode := 1
			if sp.Status == "error" || sp.Status == "failed" || sp.Status == "denied" {
				statusCode = 2
			}
			item := map[string]any{
				"traceId":           W3CTraceID(sp.TraceID),
				"spanId":            sp.SpanID,
				"name":              sp.Name,
				"kind":              2,
				"startTimeUnixNano": strconv.FormatInt(time.UnixMilli(sp.StartMs).UnixNano(), 10),
				"endTimeUnixNano":   strconv.FormatInt(time.UnixMilli(sp.EndMs).UnixNano(), 10),
				"attributes":        attrs,
				"status":            map[string]any{"code": statusCode},
			}
			if sp.ParentSpanID != "" {
				item["parentSpanId"] = sp.ParentSpanID
			}
			spanList = append(spanList, item)
		}
		traces = map[string]any{
			"resourceSpans": []map[string]any{{
				"resource": resourceObj(service),
				"scopeSpans": []map[string]any{{
					"scope": map[string]any{"name": "agentos", "version": "0.1.0"},
					"spans": spanList,
				}},
			}},
		}
		r.exportedSpan = len(r.spans)
		r.otlp.SpansSent += int64(len(spanList))
	}

	logStart := r.exportedLog
	if logStart < 0 || logStart > len(r.logs) {
		logStart = 0
	}
	newLogs := r.logs[logStart:]
	if len(newLogs) > 0 {
		records := make([]map[string]any, 0, len(newLogs))
		for _, entry := range newLogs {
			attrs := []map[string]any{
				{"key": "component", "value": map[string]any{"stringValue": entry.Component}},
			}
			if entry.TaskID != "" {
				attrs = append(attrs, map[string]any{"key": "task_id", "value": map[string]any{"stringValue": entry.TaskID}})
			}
			if entry.AuditID != "" {
				attrs = append(attrs, map[string]any{"key": "audit_id", "value": map[string]any{"stringValue": entry.AuditID}})
			}
			if entry.EventType != "" {
				attrs = append(attrs, map[string]any{"key": "event_type", "value": map[string]any{"stringValue": entry.EventType}})
			}
			for k, v := range entry.Fields {
				attrs = append(attrs, map[string]any{"key": k, "value": otlpAttrValue(v)})
			}
			rec := map[string]any{
				"timeUnixNano":         strconv.FormatInt(time.UnixMilli(entry.TimestampMs).UnixNano(), 10),
				"observedTimeUnixNano": strconv.FormatInt(time.UnixMilli(entry.TimestampMs).UnixNano(), 10),
				"severityText":         strings.ToUpper(entry.Level),
				"body":                 map[string]any{"stringValue": entry.Message},
				"attributes":           attrs,
			}
			if entry.TraceID != "" {
				rec["traceId"] = W3CTraceID(entry.TraceID)
			}
			if entry.SpanID != "" {
				rec["spanId"] = entry.SpanID
			}
			records = append(records, rec)
		}
		logs = map[string]any{
			"resourceLogs": []map[string]any{{
				"resource": resourceObj(service),
				"scopeLogs": []map[string]any{{
					"scope":      map[string]any{"name": "agentos", "version": "0.1.0"},
					"logRecords": records,
				}},
			}},
		}
		r.exportedLog = len(r.logs)
		r.otlp.LogsSent += int64(len(records))
	}
	return metrics, traces, logs
}

func (r *Recorder) recordExportResult(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.otlp.Exports++
	if err != nil {
		r.otlp.Errors++
		r.otlp.LastError = err.Error()
	}
}
