package touchpoint

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"time"

	"agentos/shared/obs"
)

func (t *Touchpoint) HealthAddr() string {
	t.healthMu.Lock()
	defer t.healthMu.Unlock()
	return t.healthAddr
}

func (t *Touchpoint) stopHealth() {
	t.healthMu.Lock()
	srv := t.healthSrv
	t.healthSrv = nil
	t.healthAddr = ""
	t.healthMu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
}

func (t *Touchpoint) startHealth(ctx context.Context) error {
	lis, err := net.Listen("tcp", t.cfg.Health.Listen)
	if err != nil {
		return fmt.Errorf("health listen %s: %w", t.cfg.Health.Listen, err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", t.handleHealthz)
	mux.HandleFunc("/readyz", t.handleReadyz)
	srv := &http.Server{Handler: mux}
	t.healthMu.Lock()
	t.healthSrv = srv
	t.healthAddr = lis.Addr().String()
	t.healthMu.Unlock()
	go func() {
		_ = srv.Serve(lis)
	}()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = srv.Shutdown(shutdownCtx)
		cancel()
		t.healthMu.Lock()
		if t.healthSrv == srv {
			t.healthSrv = nil
			t.healthAddr = ""
		}
		t.healthMu.Unlock()
	}()
	obs.Default().Log("info", "touchpoint", "health_listening", map[string]any{
		"touchpoint_id": t.cfg.TouchpointID, "listen": lis.Addr().String(),
	})
	return nil
}

func writeHealthJSON(w http.ResponseWriter, status int, body map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func (t *Touchpoint) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	writeHealthJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (t *Touchpoint) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	checks := map[string]string{"storage": "ok", "mcp": "ok", "channel": "ok", "tools": "ok"}
	ready := true
	if t.store == nil || t.store.Writable() != nil {
		checks["storage"] = "error"
		ready = false
	}
	probeMs := t.cfg.MCPTimeoutMs
	if probeMs <= 0 || probeMs > 2000 {
		probeMs = 2000
	}
	probeCtx, cancel := context.WithTimeout(r.Context(), time.Duration(probeMs)*time.Millisecond)
	var probeErr error
	if len(t.upstreams) == 0 {
		checks["mcp"] = "disabled"
	} else {
		probeErr = t.probeUpstreams(probeCtx)
		if probeErr != nil {
			checks["mcp"] = "error"
			ready = false
		}
	}
	cancel()
	if !t.toolsReady(probeErr) {
		checks["tools"] = "error"
		ready = false
	}
	t.ch.mu.Lock()
	state := t.ch.state
	t.ch.mu.Unlock()
	if state != "active" {
		checks["channel"] = "not_connected"
		ready = false
	}
	status := "not_ready"
	code := http.StatusServiceUnavailable
	if ready {
		status = "ready"
		code = http.StatusOK
	}
	writeHealthJSON(w, code, map[string]any{"status": status, "checks": checks})
}
