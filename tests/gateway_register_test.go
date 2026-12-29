package tests

import (
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/gateway"
	"agentos/core/governance"
	"agentos/core/pipeline"
	"agentos/core/registry"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func TestMS10ReworkGatewayUnavailableRegisterDecision(t *testing.T) {
	redisAddr := "127.0.0.1:6379"
	ms10CheckRedis(t, redisAddr)
	proxy := startMS10CutProxy(t, redisAddr)
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tpID := "tp-unavailable-register"
	cfg := baseCoreConfig(t)
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: tpID, OwnerDept: "it-ops", Scope: "shared",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	st := openMS10BoltStore(t)
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	au := audit.New(st)
	prefix := "ms10-unavailable-register-" + time.Now().Format("150405.000000") + ":"
	reg, err := registry.NewRedis(proxy.addr(), "", 0, prefix, 2*time.Second)
	if err != nil {
		t.Fatalf("create redis registry: %v", err)
	}
	gov := governance.New(cfg, kp, st, au, reg)
	disp := pipeline.NewDispatcher(st, nil)
	gw := gateway.New(cfg, kp, st, reg, au, disp, gov)
	if err := gw.Start(context.Background()); err != nil {
		t.Fatalf("start gateway: %v", err)
	}
	t.Cleanup(gw.Stop)
	proxy.close()

	f := dialFakeTP(t, gw.Addr(), tpID, tpKeys)
	if w := f.sendHello("tp.v1"); !w.Accepted {
		t.Fatalf("hello rejected: %s", w.RejectReason)
	}
	ack := f.sendRegister(testManifest(t, tpKeys, tpID))
	if ack.Accepted {
		t.Fatal("registration accepted while registry unavailable")
	}
	if !strings.HasPrefix(ack.Reason, "registry unavailable: ") {
		t.Fatalf("unavailable rejection reason=%q missing registry unavailable prefix", ack.Reason)
	}
	if strings.Contains(ack.Reason, "stale connection") {
		t.Fatalf("unavailable rejection reason=%q mislabeled stale", ack.Reason)
	}
	var records []audit.Record
	waitUntil(t, 3*time.Second, "register_unavailable audit record", func() bool {
		recs, lerr := au.List(0)
		if lerr != nil {
			return false
		}
		records = records[:0]
		for _, rec := range recs {
			if rec.TouchpointID == tpID && rec.Decision == "register_unavailable" {
				records = append(records, rec)
			}
		}
		return len(records) == 1
	})
	if !strings.HasPrefix(records[0].Detail, "registry unavailable: ") {
		t.Fatalf("register_unavailable audit detail=%q missing prefix", records[0].Detail)
	}
	if strings.Contains(records[0].Detail, "stale connection") {
		t.Fatalf("register_unavailable audit detail=%q mislabeled stale", records[0].Detail)
	}

	fMissing := dialFakeTP(t, gw.Addr(), tpID, tpKeys)
	if w := fMissing.sendHello("tp.v1"); !w.Accepted {
		t.Fatalf("hello rejected: %s", w.RejectReason)
	}
	ackMissing := fMissing.sendRegister(nil)
	if ackMissing.Accepted || ackMissing.Reason != "missing manifest" {
		t.Fatalf("missing manifest ack accepted=%v reason=%q", ackMissing.Accepted, ackMissing.Reason)
	}

	invalid := &pb.CapabilityManifest{
		TouchpointId: tpID, OwnerDept: "it-ops", Scope: "shared", ProtocolVersion: "tp.v1",
		Description:   "invalid manifest without tools",
		Events:        []*pb.EventSource{{Source: "src", SchemaId: "src.event", SchemaVersion: "1"}},
		Connection:    &pb.ConnectionInfo{Transport: "grpc-bidi-stream"},
		GeneratedAtMs: time.Now().UnixMilli(),
	}
	if err := sign.PrepareManifest(tpKeys, invalid); err != nil {
		t.Fatalf("sign invalid manifest: %v", err)
	}
	fInvalid := dialFakeTP(t, gw.Addr(), tpID, tpKeys)
	if w := fInvalid.sendHello("tp.v1"); !w.Accepted {
		t.Fatalf("hello rejected: %s", w.RejectReason)
	}
	ackInvalid := fInvalid.sendRegister(invalid)
	if ackInvalid.Accepted || !strings.HasPrefix(ackInvalid.Reason, "manifest contract invalid: ") {
		t.Fatalf("invalid contract ack accepted=%v reason=%q", ackInvalid.Accepted, ackInvalid.Reason)
	}

	var rejected []audit.Record
	var otherDecisions []string
	waitUntil(t, 3*time.Second, "manifest rejections audited as register_rejected", func() bool {
		recs, lerr := au.List(0)
		if lerr != nil {
			return false
		}
		rejected = rejected[:0]
		otherDecisions = otherDecisions[:0]
		unavailable := 0
		for _, rec := range recs {
			if rec.TouchpointID != tpID {
				continue
			}
			switch rec.Decision {
			case "register_rejected":
				rejected = append(rejected, rec)
			case "register_unavailable":
				unavailable++
			case "register_stale", "touchpoint_registered":
				otherDecisions = append(otherDecisions, rec.Decision+":"+rec.Detail)
			}
		}
		if unavailable != 1 {
			otherDecisions = append(otherDecisions, "register_unavailable count mismatch")
		}
		return len(rejected) == 2
	})
	if len(otherDecisions) != 0 {
		t.Fatalf("unexpected register audit decisions: %v", otherDecisions)
	}
	sawMissing, sawInvalid := false, false
	for _, rec := range rejected {
		if rec.Detail == "missing manifest" {
			sawMissing = true
		}
		if strings.HasPrefix(rec.Detail, "manifest contract invalid: ") {
			sawInvalid = true
		}
	}
	if !sawMissing || !sawInvalid {
		t.Fatalf("register_rejected details missing expected manifest errors: %+v", rejected)
	}
}

type ms10CutProxy struct {
	ln     net.Listener
	target string
	mu     sync.Mutex
	closed bool
	conns  map[net.Conn]struct{}
	wg     sync.WaitGroup
}

func startMS10CutProxy(t *testing.T, target string) *ms10CutProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &ms10CutProxy{ln: ln, target: target, conns: map[net.Conn]struct{}{}}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			p.mu.Lock()
			if p.closed {
				p.mu.Unlock()
				_ = c.Close()
				return
			}
			p.mu.Unlock()
			p.wg.Add(1)
			go p.pipe(c)
		}
	}()
	t.Cleanup(p.close)
	return p
}

func (p *ms10CutProxy) addr() string { return p.ln.Addr().String() }

func (p *ms10CutProxy) pipe(client net.Conn) {
	defer p.wg.Done()
	upstream, err := net.DialTimeout("tcp", p.target, 2*time.Second)
	if err != nil {
		_ = client.Close()
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = client.Close()
		_ = upstream.Close()
		return
	}
	p.conns[client] = struct{}{}
	p.conns[upstream] = struct{}{}
	p.mu.Unlock()
	defer func() {
		_ = client.Close()
		_ = upstream.Close()
		p.mu.Lock()
		delete(p.conns, client)
		delete(p.conns, upstream)
		p.mu.Unlock()
	}()
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upstream, client)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(client, upstream)
		done <- struct{}{}
	}()
	<-done
}

func (p *ms10CutProxy) close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		p.wg.Wait()
		return
	}
	p.closed = true
	_ = p.ln.Close()
	for c := range p.conns {
		_ = c.Close()
	}
	p.mu.Unlock()
	p.wg.Wait()
}

func TestMS10ReworkGatewayStaleRegisterDecision(t *testing.T) {
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-stale-register", OwnerDept: "it-ops", Scope: "shared",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	a, _ := startCore(t, cfg)
	if err := a.Registry.Register(&registry.TouchpointInfo{
		TouchpointID: "tp-stale-register", OwnerDept: "it-ops", Scope: "shared",
		PublicKey: tpKeys.Public, Connected: true, ConnectionID: "conn-newer",
		RegisteredAtMs: time.Now().UnixMilli() + 60000,
		Tools:          map[string]*pb.ToolContract{},
	}); err != nil {
		t.Fatalf("seed newer registry record: %v", err)
	}
	f := dialFakeTP(t, a.GRPCAddr(), "tp-stale-register", tpKeys)
	if w := f.sendHello("tp.v1"); !w.Accepted {
		t.Fatalf("hello rejected: %s", w.RejectReason)
	}
	if err := f.sendRegisterFrame(testManifest(t, tpKeys, "tp-stale-register")); err != nil {
		t.Fatalf("send stale register: %v", err)
	}
	ack, closed := f.waitRegisterAckOrClose(3 * time.Second)
	if ack != nil {
		if ack.Accepted {
			t.Fatal("stale connection registration was accepted")
		}
		if !strings.Contains(ack.Reason, "stale connection") {
			t.Fatalf("stale rejection reason=%q does not identify stale connection", ack.Reason)
		}
		if strings.Contains(ack.Reason, "registry unavailable") {
			t.Fatalf("stale rejection reason=%q mislabeled registry unavailable", ack.Reason)
		}
	} else if !closed {
		t.Fatal("stale rejection neither sent register ack nor closed stream")
	}
	var staleRecords []audit.Record
	var otherDecisions []string
	waitUntil(t, 3*time.Second, "register_stale audit record", func() bool {
		recs, lerr := a.Audit.List(0)
		if lerr != nil {
			return false
		}
		staleRecords = staleRecords[:0]
		otherDecisions = otherDecisions[:0]
		for _, rec := range recs {
			if rec.TouchpointID != "tp-stale-register" {
				continue
			}
			if rec.Decision == "register_stale" {
				staleRecords = append(staleRecords, rec)
			}
			if rec.Decision == "register_rejected" || rec.Decision == "register_unavailable" || rec.Decision == "touchpoint_registered" {
				otherDecisions = append(otherDecisions, rec.Decision+":"+rec.Detail)
			}
		}
		return len(staleRecords) == 1
	})
	if len(otherDecisions) != 0 {
		t.Fatalf("unexpected register audit decisions: %v", otherDecisions)
	}
	if !strings.Contains(staleRecords[0].Detail, "stale connection") || strings.Contains(staleRecords[0].Detail, "registry unavailable") {
		t.Fatalf("register_stale audit detail=%q wrong classification", staleRecords[0].Detail)
	}
	if info, ok := a.Registry.Get("tp-stale-register"); !ok || info == nil || !info.Connected || info.ConnectionID != "conn-newer" {
		t.Fatalf("stale registration altered newer record: info=%+v", info)
	}
}
