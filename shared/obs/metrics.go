package obs

import (
	"sort"
	"strings"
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
