package obs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type counterSeries struct {
	labels map[string]string
	value  int64
}

type gaugeSeries struct {
	labels map[string]string
	value  float64
}

type histSeries struct {
	labels map[string]string
	values []float64
	sum    float64
	min    float64
	max    float64
	count  int64
}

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

type HistogramSnapshot struct {
	Count int64   `json:"count"`
	Sum   float64 `json:"sum"`
	Min   float64 `json:"min"`
	Max   float64 `json:"max"`
	P50   float64 `json:"p50"`
	P95   float64 `json:"p95"`
	P99   float64 `json:"p99"`
}

type TraceSummary struct {
	TraceID    string   `json:"trace_id"`
	W3CTraceID string   `json:"w3c_trace_id"`
	Components []string `json:"components"`
	SpanCount  int      `json:"span_count"`
	SpanNames  []string `json:"span_names"`
	Spans      []Span   `json:"spans"`
}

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

type Overview struct {
	EventsTotal              int64              `json:"events_total"`
	EventsAccepted           int64              `json:"events_accepted"`
	FunnelEntered            int64              `json:"funnel_entered"`
	FunnelPassed             int64              `json:"funnel_passed"`
	FunnelPassRate           float64            `json:"funnel_pass_rate"`
	FunnelDropped            int64              `json:"funnel_dropped"`
	Wakeups                  int64              `json:"wakeups"`
	TasksCreated             int64              `json:"tasks_created"`
	TasksSucceeded           int64              `json:"tasks_succeeded"`
	TasksFailed              int64              `json:"tasks_failed"`
	TasksCanceled            int64              `json:"tasks_canceled"`
	TasksRejected            int64              `json:"tasks_rejected"`
	TaskSuccessRate          float64            `json:"task_success_rate"`
	StepsExecuted            int64              `json:"steps_executed"`
	CommandsDispatched       int64              `json:"commands_dispatched"`
	ApprovalsCreated         int64              `json:"approvals_created"`
	ApprovalsDecided         int64              `json:"approvals_decided"`
	ApprovalsRejected        int64              `json:"approvals_rejected"`
	ApprovalWaitMsAvg        float64            `json:"approval_wait_ms_avg"`
	ApprovalWaitMsP95        float64            `json:"approval_wait_ms_p95"`
	GovernanceDenied         int64              `json:"governance_denied"`
	EstopEngaged             int64              `json:"estop_engaged"`
	TakeoverRequests         int64              `json:"takeover_requests"`
	ReconcileTotal           int64              `json:"reconcile_total"`
	UnknownTotal             int64              `json:"unknown_total"`
	CommandLatencyP99Ms      float64            `json:"command_latency_p99_ms"`
	StepLatencyP99Ms         float64            `json:"step_latency_p99_ms"`
	TaskLatencyP99Ms         float64            `json:"task_latency_p99_ms"`
	ApprovalLatencyP99       float64            `json:"approval_latency_p99_ms"`
	AuditRecords             int64              `json:"audit_records"`
	AuditChainValid          int                `json:"audit_chain_valid"`
	AuditOutboxPending       float64            `json:"audit_outbox_pending"`
	TokensTotal              int64              `json:"tokens_total"`
	CostUsdTotal             float64            `json:"cost_usd_total"`
	InferenceDecisions       int64              `json:"inference_decisions"`
	InferenceErrors          int64              `json:"inference_errors"`
	IntentSkillMatchTotal    int64              `json:"intent_skill_match_total"`
	IntentSkillMatched       int64              `json:"intent_skill_matched"`
	IntentSkillMatchAccuracy float64            `json:"intent_skill_match_accuracy"`
	PlansOK                  int64              `json:"plans_ok"`
	PlansFailed              int64              `json:"plans_failed"`
	PlanSuccessRate          float64            `json:"plan_success_rate"`
	PlanSuccessByMode        map[string]float64 `json:"plan_success_by_mode,omitempty"`
	ToolFailuresTotal        int64              `json:"tool_failures_total"`
	ToolFailureAttribution   map[string]int64   `json:"tool_failure_attribution,omitempty"`
	Traces                   int                `json:"traces"`
	Spans                    int                `json:"spans"`
	LogRecords               int                `json:"log_records"`
}

type Snapshot struct {
	ServiceName string                                  `json:"service_name"`
	Component   string                                  `json:"component"`
	UptimeMs    int64                                   `json:"uptime_ms"`
	Overview    Overview                                `json:"overview"`
	Counters    map[string]map[string]int64             `json:"counters"`
	Gauges      map[string]map[string]float64           `json:"gauges"`
	Histograms  map[string]map[string]HistogramSnapshot `json:"histograms"`
	Traces      []TraceSummary                          `json:"traces"`
	RecentLogs  []LogEntry                              `json:"recent_logs"`
	LogCount    int                                     `json:"log_count"`
	OTLP        OTLPStats                               `json:"otlp"`
}

type Recorder struct {
	mu           sync.Mutex
	component    string
	cfg          Config
	startMs      int64
	counters     map[string]map[string]*counterSeries
	gauges       map[string]map[string]*gaugeSeries
	hists        map[string]map[string]*histSeries
	spans        []Span
	logs         []LogEntry
	exportedSpan int
	exportedLog  int
	otlp         OTLPStats
	exportCancel context.CancelFunc
	exportDone   chan struct{}
	exportGen    int64
	now          func() time.Time
}

func NewRecorder() *Recorder {
	return &Recorder{
		cfg:      Config{TraceSampleRate: 1},
		startMs:  time.Now().UnixMilli(),
		counters: map[string]map[string]*counterSeries{},
		gauges:   map[string]map[string]*gaugeSeries{},
		hists:    map[string]map[string]*histSeries{},
		now:      time.Now,
	}
}

var (
	defaultMu  sync.RWMutex
	defaultRec = NewRecorder()
)

func Default() *Recorder {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	return defaultRec
}

func Configure(cfg Config, component string) *Recorder {
	defaultMu.Lock()
	rec := defaultRec
	defaultMu.Unlock()
	rec.configure(cfg, component)
	return rec
}

func Reset() {
	defaultMu.Lock()
	old := defaultRec
	defaultRec = NewRecorder()
	defaultMu.Unlock()
	old.shutdown(context.Background())
}

func SnapshotNow() Snapshot {
	return Default().Snapshot()
}

func OverviewNow() Overview {
	return Default().Overview()
}

func Shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	Default().shutdown(ctx)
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

func (r *Recorder) nowMs() int64 { return r.now().UnixMilli() }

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

func (r *Recorder) Counter(name string, labels map[string]string, delta int64) {
	if name == "" || delta == 0 {
		return
	}
	key := labelKey(labels)
	r.mu.Lock()
	defer r.mu.Unlock()
	series := r.counters[name]
	if series == nil {
		series = map[string]*counterSeries{}
		r.counters[name] = series
	}
	item := series[key]
	if item == nil {
		item = &counterSeries{labels: cloneAttrs(labels)}
		series[key] = item
	}
	item.value += delta
}

func (r *Recorder) GaugeSet(name string, labels map[string]string, value float64) {
	if name == "" {
		return
	}
	key := labelKey(labels)
	r.mu.Lock()
	defer r.mu.Unlock()
	series := r.gauges[name]
	if series == nil {
		series = map[string]*gaugeSeries{}
		r.gauges[name] = series
	}
	item := series[key]
	if item == nil {
		item = &gaugeSeries{labels: cloneAttrs(labels)}
		series[key] = item
	}
	item.value = value
}

func (r *Recorder) GaugeAdd(name string, labels map[string]string, delta float64) {
	if name == "" || delta == 0 {
		return
	}
	key := labelKey(labels)
	r.mu.Lock()
	defer r.mu.Unlock()
	series := r.gauges[name]
	if series == nil {
		series = map[string]*gaugeSeries{}
		r.gauges[name] = series
	}
	item := series[key]
	if item == nil {
		item = &gaugeSeries{labels: cloneAttrs(labels), value: delta}
		series[key] = item
		return
	}
	item.value += delta
}

func (r *Recorder) Observe(name string, labels map[string]string, value float64) {
	if name == "" {
		return
	}
	key := labelKey(labels)
	r.mu.Lock()
	defer r.mu.Unlock()
	series := r.hists[name]
	if series == nil {
		series = map[string]*histSeries{}
		r.hists[name] = series
	}
	item := series[key]
	if item == nil {
		item = &histSeries{labels: cloneAttrs(labels), min: value, max: value}
		series[key] = item
	}
	if item.count == 0 {
		item.min = value
		item.max = value
	} else {
		if value < item.min {
			item.min = value
		}
		if value > item.max {
			item.max = value
		}
	}
	item.values = append(item.values, value)
	item.sum += value
	item.count++
}

func labelKey(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+labels[k])
	}
	return strings.Join(parts, ",")
}

func parseLabelKey(key string) map[string]string {
	if key == "" {
		return map[string]string{}
	}
	out := map[string]string{}
	for _, part := range strings.Split(key, ",") {
		if i := strings.Index(part, "="); i > 0 {
			out[part[:i]] = part[i+1:]
		}
	}
	return out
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

func (r *Recorder) Snapshot() Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	snap := Snapshot{
		ServiceName: r.cfg.ServiceName,
		Component:   r.component,
		UptimeMs:    r.nowMs() - r.startMs,
		Counters:    map[string]map[string]int64{},
		Gauges:      map[string]map[string]float64{},
		Histograms:  map[string]map[string]HistogramSnapshot{},
		LogCount:    len(r.logs),
		OTLP:        r.otlp,
	}
	for name, series := range r.counters {
		out := map[string]int64{}
		for k, item := range series {
			out[k] = item.value
		}
		snap.Counters[name] = out
	}
	for name, series := range r.gauges {
		out := map[string]float64{}
		for k, item := range series {
			out[k] = item.value
		}
		snap.Gauges[name] = out
	}
	for name, series := range r.hists {
		out := map[string]HistogramSnapshot{}
		for k, item := range series {
			out[k] = summarizeHist(item)
		}
		snap.Histograms[name] = out
	}
	traceMap := map[string]*TraceSummary{}
	order := []string{}
	for _, sp := range r.spans {
		ts := traceMap[sp.TraceID]
		if ts == nil {
			ts = &TraceSummary{TraceID: sp.TraceID, W3CTraceID: W3CTraceID(sp.TraceID)}
			traceMap[sp.TraceID] = ts
			order = append(order, sp.TraceID)
		}
		ts.Spans = append(ts.Spans, sp)
		ts.SpanCount++
		ts.SpanNames = appendUnique(ts.SpanNames, sp.Name)
		ts.Components = appendUnique(ts.Components, sp.Component)
	}
	for _, id := range order {
		snap.Traces = append(snap.Traces, *traceMap[id])
	}
	if len(r.logs) > 0 {
		start := 0
		if len(r.logs) > 100 {
			start = len(r.logs) - 100
		}
		snap.RecentLogs = append([]LogEntry(nil), r.logs[start:]...)
	}
	snap.Overview = r.overviewLocked()
	return snap
}

func appendUnique(list []string, v string) []string {
	for _, item := range list {
		if item == v {
			return list
		}
	}
	return append(list, v)
}

func summarizeHist(item *histSeries) HistogramSnapshot {
	out := HistogramSnapshot{Count: item.count, Sum: item.sum, Min: item.min, Max: item.max}
	if item.count == 0 {
		return out
	}
	values := append([]float64(nil), item.values...)
	sort.Float64s(values)
	out.P50 = percentileSorted(values, 0.50)
	out.P95 = percentileSorted(values, 0.95)
	out.P99 = percentileSorted(values, 0.99)
	return out
}

func percentileSorted(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if len(sorted) == 1 {
		return sorted[0]
	}
	rank := p * float64(len(sorted)-1)
	lower := int(rank)
	upper := lower + 1
	if upper >= len(sorted) {
		return sorted[len(sorted)-1]
	}
	frac := rank - float64(lower)
	return sorted[lower] + frac*(sorted[upper]-sorted[lower])
}

func (r *Recorder) mergedHistLocked(name string) ([]float64, float64, int64) {
	var values []float64
	var sum float64
	var count int64
	for _, item := range r.hists[name] {
		values = append(values, item.values...)
		sum += item.sum
		count += item.count
	}
	sort.Float64s(values)
	return values, sum, count
}

func (r *Recorder) sumCounterLocked(name string) int64 {
	var total int64
	for _, item := range r.counters[name] {
		total += item.value
	}
	return total
}

func (r *Recorder) sumCounterLabelLocked(name, labelKeyName, labelValue string) int64 {
	var total int64
	for _, item := range r.counters[name] {
		if item.labels[labelKeyName] == labelValue {
			total += item.value
		}
	}
	return total
}

func (r *Recorder) sumGaugeLocked(name string) float64 {
	var total float64
	for _, item := range r.gauges[name] {
		total += item.value
	}
	return total
}

func (r *Recorder) gaugeValueLocked(name string) (float64, bool) {
	for _, item := range r.gauges[name] {
		return item.value, true
	}
	return 0, false
}

func (r *Recorder) overviewLocked() Overview {
	ov := Overview{}
	ov.EventsTotal = r.sumCounterLocked("agentos.events.received")
	ov.EventsAccepted = r.sumCounterLocked("agentos.events.accepted")
	if ov.EventsAccepted == 0 {
		ov.EventsAccepted = ov.EventsTotal
	}
	ov.FunnelEntered = r.sumCounterLocked("agentos.funnel.entered")
	ov.FunnelPassed = r.sumCounterLocked("agentos.funnel.passed")
	ov.FunnelDropped = r.sumCounterLocked("agentos.funnel.dropped")
	if ov.FunnelEntered > 0 {
		ov.FunnelPassRate = float64(ov.FunnelPassed) / float64(ov.FunnelEntered)
	}
	ov.Wakeups = r.sumCounterLocked("agentos.wakeups")
	ov.TasksCreated = r.sumCounterLocked("agentos.tasks.created")
	ov.TasksSucceeded = r.sumCounterLabelLocked("agentos.tasks.terminal", "status", "succeeded")
	ov.TasksFailed = r.sumCounterLabelLocked("agentos.tasks.terminal", "status", "failed")
	ov.TasksCanceled = r.sumCounterLabelLocked("agentos.tasks.terminal", "status", "canceled")
	ov.TasksRejected = r.sumCounterLabelLocked("agentos.tasks.terminal", "status", "rejected")
	if denom := ov.TasksSucceeded + ov.TasksFailed; denom > 0 {
		ov.TaskSuccessRate = float64(ov.TasksSucceeded) / float64(denom)
	}
	ov.StepsExecuted = r.sumCounterLocked("agentos.steps.outcome")
	ov.CommandsDispatched = r.sumCounterLocked("agentos.commands.dispatched")
	ov.ApprovalsCreated = r.sumCounterLocked("agentos.approvals.created")
	ov.ApprovalsDecided = r.sumCounterLocked("agentos.approvals.decided")
	ov.ApprovalsRejected = r.sumCounterLabelLocked("agentos.approvals.decided", "decision", "rejected")
	vals, sum, count := r.mergedHistLocked("agentos.approval.wait_ms")
	if count > 0 {
		ov.ApprovalWaitMsAvg = sum / float64(count)
		ov.ApprovalWaitMsP95 = percentileSorted(vals, 0.95)
		ov.ApprovalLatencyP99 = percentileSorted(vals, 0.99)
	}
	ov.GovernanceDenied = r.sumCounterLocked("agentos.governance.denied")
	ov.EstopEngaged = r.sumCounterLabelLocked("agentos.estop.events", "action", "engaged")
	ov.TakeoverRequests = r.sumCounterLabelLocked("agentos.takeover.events", "action", "requested")
	ov.ReconcileTotal = r.sumCounterLocked("agentos.reconcile.outcomes")
	ov.UnknownTotal = r.sumCounterLocked("agentos.unknown.created")
	cmdVals, _, _ := r.mergedHistLocked("agentos.command.latency_ms")
	ov.CommandLatencyP99Ms = percentileSorted(cmdVals, 0.99)
	stepVals, _, _ := r.mergedHistLocked("agentos.step.duration_ms")
	ov.StepLatencyP99Ms = percentileSorted(stepVals, 0.99)
	taskVals, _, _ := r.mergedHistLocked("agentos.task.duration_ms")
	ov.TaskLatencyP99Ms = percentileSorted(taskVals, 0.99)
	ov.AuditRecords = r.sumCounterLocked("agentos.audit.records")
	if v, ok := r.gaugeValueLocked("agentos.audit.chain_valid"); ok {
		ov.AuditChainValid = int(v)
	}
	if v, ok := r.gaugeValueLocked("agentos.audit.outbox_pending"); ok {
		ov.AuditOutboxPending = v
	}
	ov.TokensTotal = r.sumCounterLocked("agentos.inference.tokens")
	ov.CostUsdTotal = r.sumGaugeLocked("agentos.inference.cost_usd")
	ov.InferenceDecisions = r.sumCounterLabelLocked("agentos.inference.decisions", "outcome", "ok")
	ov.InferenceErrors = r.sumCounterLabelLocked("agentos.inference.decisions", "outcome", "error")
	var matchTotal, matched int64
	for _, item := range r.counters["agentos.quality.intent_skill_match"] {
		switch item.labels["result"] {
		case "matched":
			matched += item.value
			matchTotal += item.value
		case "mismatch":
			matchTotal += item.value
		}
	}
	ov.IntentSkillMatchTotal = matchTotal
	ov.IntentSkillMatched = matched
	if matchTotal > 0 {
		ov.IntentSkillMatchAccuracy = float64(matched) / float64(matchTotal)
	}
	var plansOK, plansFailed int64
	modeOK := map[string]int64{}
	modeTotal := map[string]int64{}
	for _, item := range r.counters["agentos.plan.outcomes"] {
		mode := item.labels["planning_mode"]
		if mode == "" {
			mode = "unknown"
		}
		switch item.labels["outcome"] {
		case "ok":
			plansOK += item.value
			modeOK[mode] += item.value
			modeTotal[mode] += item.value
		case "failed", "guardrail":
			plansFailed += item.value
			modeTotal[mode] += item.value
		}
	}
	ov.PlansOK = plansOK
	ov.PlansFailed = plansFailed
	if denom := plansOK + plansFailed; denom > 0 {
		ov.PlanSuccessRate = float64(plansOK) / float64(denom)
	}
	if len(modeTotal) > 0 {
		byMode := map[string]float64{}
		for mode, total := range modeTotal {
			if total > 0 {
				byMode[mode] = float64(modeOK[mode]) / float64(total)
			}
		}
		ov.PlanSuccessByMode = byMode
	}
	var toolFailures int64
	attribution := map[string]int64{}
	for _, item := range r.counters["agentos.tool.failures"] {
		toolFailures += item.value
		key := item.labels["touchpoint"] + "/" + item.labels["tool"] + "/" + item.labels["reason_class"]
		attribution[key] += item.value
	}
	ov.ToolFailuresTotal = toolFailures
	if len(attribution) > 0 {
		ov.ToolFailureAttribution = attribution
	}
	traceSet := map[string]bool{}
	for _, sp := range r.spans {
		traceSet[sp.TraceID] = true
	}
	ov.Traces = len(traceSet)
	ov.Spans = len(r.spans)
	ov.LogRecords = len(r.logs)
	return ov
}

func (r *Recorder) Overview() Overview {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.overviewLocked()
}

func (r *Recorder) TraceSpans(traceID string) []Span {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Span
	want := W3CTraceID(traceID)
	for _, sp := range r.spans {
		if sp.TraceID == traceID || W3CTraceID(sp.TraceID) == want {
			out = append(out, sp)
		}
	}
	return out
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

func (r *Recorder) Reset() {
	r.mu.Lock()
	r.counters = map[string]map[string]*counterSeries{}
	r.gauges = map[string]map[string]*gaugeSeries{}
	r.hists = map[string]map[string]*histSeries{}
	r.spans = nil
	r.logs = nil
	r.exportedSpan = 0
	r.exportedLog = 0
	r.startMs = r.nowMs()
	r.mu.Unlock()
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
