package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

type spanRecord struct {
	TraceID   string
	Service   string
	Name      string
	Component string
}

type localCollector struct {
	mu          sync.Mutex
	addr        string
	srv         *http.Server
	listen      net.Listener
	metricsReqs int
	tracesReqs  int
	logsReqs    int
	metricNames map[string]bool
	services    map[string]bool
	spans       []spanRecord
	logRecords  int
}

func newLocalCollector() (*localCollector, error) {
	addr, _, err := freeAddr()
	if err != nil {
		return nil, err
	}
	c := &localCollector{addr: addr, metricNames: map[string]bool{}, services: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/metrics", c.handleMetrics)
	mux.HandleFunc("POST /v1/traces", c.handleTraces)
	mux.HandleFunc("POST /v1/logs", c.handleLogs)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	c.listen = lis
	c.srv = &http.Server{Handler: mux}
	go func() {
		_ = c.srv.Serve(lis)
	}()
	return c, nil
}

func (c *localCollector) url() string { return "http://" + c.addr }

func (c *localCollector) close() {
	if c.srv != nil {
		_ = c.srv.Close()
	}
	if c.listen != nil {
		_ = c.listen.Close()
	}
}

func decodeBodyMap(r *http.Request) map[string]any {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		return map[string]any{}
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return map[string]any{}
	}
	return m
}

func otlpResourceService(scopeOwner map[string]any) string {
	res := asMap(scopeOwner["resource"])
	for _, a := range asList(res["attributes"]) {
		am := asMap(a)
		if asStr(am["key"]) == "service.name" {
			return asStr(asMap(am["value"])["stringValue"])
		}
	}
	return "unknown"
}

func (c *localCollector) handleMetrics(w http.ResponseWriter, r *http.Request) {
	body := decodeBodyMap(r)
	c.mu.Lock()
	c.metricsReqs++
	for _, rm := range asList(body["resourceMetrics"]) {
		rmm := asMap(rm)
		svc := otlpResourceService(rmm)
		if svc != "" {
			c.services[svc] = true
		}
		for _, sm := range asList(rmm["scopeMetrics"]) {
			for _, m := range asList(asMap(sm)["metrics"]) {
				name := asStr(asMap(m)["name"])
				if name != "" {
					c.metricNames[name] = true
				}
			}
		}
	}
	c.mu.Unlock()
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{}`))
}

func (c *localCollector) handleTraces(w http.ResponseWriter, r *http.Request) {
	body := decodeBodyMap(r)
	c.mu.Lock()
	c.tracesReqs++
	for _, rs := range asList(body["resourceSpans"]) {
		rsm := asMap(rs)
		svc := otlpResourceService(rsm)
		if svc != "" {
			c.services[svc] = true
		}
		for _, ss := range asList(rsm["scopeSpans"]) {
			for _, sp := range asList(asMap(ss)["spans"]) {
				spm := asMap(sp)
				component := ""
				for _, a := range asList(spm["attributes"]) {
					am := asMap(a)
					if asStr(am["key"]) == "component" {
						component = asStr(asMap(am["value"])["stringValue"])
					}
				}
				c.spans = append(c.spans, spanRecord{
					TraceID: asStr(spm["traceId"]), Service: svc,
					Name: asStr(spm["name"]), Component: component,
				})
			}
		}
	}
	c.mu.Unlock()
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{}`))
}

func (c *localCollector) handleLogs(w http.ResponseWriter, r *http.Request) {
	body := decodeBodyMap(r)
	c.mu.Lock()
	c.logsReqs++
	for _, rl := range asList(body["resourceLogs"]) {
		rsm := asMap(rl)
		svc := otlpResourceService(rsm)
		if svc != "" {
			c.services[svc] = true
		}
		for _, sl := range asList(rsm["scopeLogs"]) {
			c.logRecords += len(asList(asMap(sl)["logRecords"]))
		}
	}
	c.mu.Unlock()
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{}`))
}

func (c *localCollector) hasTraceSpan(traceID, service, component string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, sp := range c.spans {
		if sp.TraceID != traceID {
			continue
		}
		if service != "" && sp.Service != service {
			continue
		}
		if component != "" && sp.Component != component {
			continue
		}
		return true
	}
	return false
}

func (c *localCollector) traceSpans(traceID string) []spanRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []spanRecord
	for _, sp := range c.spans {
		if sp.TraceID == traceID {
			out = append(out, sp)
		}
	}
	return out
}

func (c *localCollector) summary() map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	names := make([]string, 0, len(c.metricNames))
	for n := range c.metricNames {
		names = append(names, n)
	}
	services := make([]string, 0, len(c.services))
	for s := range c.services {
		services = append(services, s)
	}
	return map[string]any{
		"metrics_requests": float64(c.metricsReqs), "traces_requests": float64(c.tracesReqs),
		"logs_requests": float64(c.logsReqs), "log_records": float64(c.logRecords),
		"metric_names": len(names), "metric_names_sample": names,
		"services": services, "span_count": float64(len(c.spans)),
	}
}

func waitCollectorSpan(c *localCollector, traceID, service, component string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if c.hasTraceSpan(traceID, service, component) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return c.hasTraceSpan(traceID, service, component)
}
