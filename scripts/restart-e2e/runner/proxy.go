package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

type proxyPhase struct {
	mode          string
	arrived       chan struct{}
	released      chan struct{}
	responded     chan struct{}
	arrivedOnce   sync.Once
	releaseOnce   sync.Once
	respondedOnce sync.Once
}

func (p *proxyPhase) markArrived()   { p.arrivedOnce.Do(func() { close(p.arrived) }) }
func (p *proxyPhase) Release()       { p.releaseOnce.Do(func() { close(p.released) }) }
func (p *proxyPhase) markResponded() { p.respondedOnce.Do(func() { close(p.responded) }) }

type slowProxy struct {
	target string
	client *http.Client
	addr   string
	mu     sync.Mutex
	phase  *proxyPhase
	srv    *http.Server
	lis    net.Listener
}

func newSlowProxy(listenAddr, targetAddr string) (*slowProxy, error) {
	lis, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return nil, err
	}
	p := &slowProxy{
		target: targetAddr,
		client: &http.Client{Timeout: 10 * time.Second},
		addr:   lis.Addr().String(),
		phase:  newProxyPhase("pass"),
		lis:    lis,
	}
	p.srv = &http.Server{Handler: http.HandlerFunc(p.handle)}
	go func() {
		_ = p.srv.Serve(lis)
	}()
	return p, nil
}

func newProxyPhase(mode string) *proxyPhase {
	return &proxyPhase{
		mode:      mode,
		arrived:   make(chan struct{}),
		released:  make(chan struct{}),
		responded: make(chan struct{}),
	}
}

func (p *slowProxy) Arm(mode string) *proxyPhase {
	ph := newProxyPhase(mode)
	p.mu.Lock()
	p.phase = ph
	p.mu.Unlock()
	return ph
}

func (p *slowProxy) current() *proxyPhase {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.phase
}

func (p *slowProxy) Close() {
	_ = p.srv.Close()
	_ = p.lis.Close()
}

func (p *slowProxy) handle(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		http.Error(w, "read body: "+err.Error(), http.StatusBadRequest)
		return
	}
	ph := p.current()
	if r.URL.Path != "/mcp" || !isAckToolCall(body) || ph.mode == "" || ph.mode == "pass" {
		status, header, respBody, ferr := p.forward(r.Context(), r, body)
		if ferr != nil {
			http.Error(w, ferr.Error(), http.StatusBadGateway)
			return
		}
		writeForwarded(w, status, header, respBody)
		return
	}
	switch ph.mode {
	case "hold_before":
		ph.markArrived()
		select {
		case <-ph.released:
		case <-r.Context().Done():
			return
		}
		http.Error(w, "held request aborted without forwarding", http.StatusServiceUnavailable)
	case "hold_after":
		status, header, respBody, ferr := p.forward(r.Context(), r, body)
		if ferr != nil {
			http.Error(w, ferr.Error(), http.StatusBadGateway)
			return
		}
		ph.markArrived()
		select {
		case <-ph.released:
		case <-r.Context().Done():
			return
		}
		writeForwarded(w, status, header, respBody)
		ph.markResponded()
	default:
		status, header, respBody, ferr := p.forward(r.Context(), r, body)
		if ferr != nil {
			http.Error(w, ferr.Error(), http.StatusBadGateway)
			return
		}
		writeForwarded(w, status, header, respBody)
	}
}

func isAckToolCall(body []byte) bool {
	return bytes.Contains(body, []byte(`"tools/call"`)) && bytes.Contains(body, []byte(`"alerting.ack_ticket"`))
}

func (p *slowProxy) forward(ctx context.Context, r *http.Request, body []byte) (int, http.Header, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, r.Method, "http://"+p.target+r.URL.RequestURI(), bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	if ct := r.Header.Get("Content-Type"); ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("forward to %s: %w", p.target, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return 0, nil, nil, err
	}
	return resp.StatusCode, resp.Header, raw, nil
}

func writeForwarded(w http.ResponseWriter, status int, header http.Header, body []byte) {
	if ct := header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
