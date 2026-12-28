package gateway

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/registry"
	"agentos/core/store"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func TestR18QuarantineBlocksInboundEventAndCommand(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{
		DataDir: dir, DedupWindowMs: 60000, ProtocolVersion: "tp.v1",
		Command: config.CommandConfig{TimeoutMs: 100, MaxAttempts: 1},
	}
	st, err := store.Open(filepath.Join(dir, "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	au := audit.New(st)
	reg := registry.New()
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	g := New(cfg, kp, st, reg, au, nil, nil)
	reg.SetQuarantine(registry.QuarantineState{TouchpointID: "tp-q", Serial: "abc", Reason: "compromise", AtMs: time.Now().UnixMilli()})
	conn := &Conn{
		ID: "c-q", TouchpointID: "tp-q", PublicKey: kp.Public,
		sendCh: make(chan *pb.CoreMessage, 4), done: make(chan struct{}),
		receiptWaiters: map[string][]chan *pb.Receipt{}, ackWaiters: map[string]chan *pb.Ack{},
		pendingSkills: map[string]chan *pb.TouchpointMessage{},
	}
	ev := &pb.Event{
		EventId: "evt-q1", TouchpointId: "tp-q", Source: "src", SchemaId: "src.e", SchemaVersion: "1",
		Cursor: 1, DedupKey: "dk-q1", Sensitivity: "S1", Payload: []byte(`{}`), EventType: "src.e",
	}
	g.handleEvent(conn, ev)
	recs, err := st.ReadEventsAfter(0, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range recs {
		pbEv, _ := rec.EventPB()
		if pbEv != nil && pbEv.TouchpointId == "tp-q" {
			t.Fatalf("event from quarantined touchpoint was ingested: %+v", pbEv)
		}
	}
	audits, _ := au.List(0)
	blocked := false
	for _, r := range audits {
		if r.Decision == "event_quarantine_blocked" && r.TouchpointID == "tp-q" {
			blocked = true
		}
	}
	if !blocked {
		t.Fatal("event_quarantine_blocked audit missing")
	}
	if _, err := g.connectionForCommand("tp-q"); err == nil || !strings.Contains(err.Error(), "touchpoint_quarantined") {
		t.Fatalf("connectionForCommand not blocked: %v", err)
	}
	cmd := &pb.Command{
		CommandId: "cmd-q1", Action: "read", ToolName: "selfops.status",
		Requester: &pb.RequesterToken{Audience: "tp-q"},
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := g.SendCommandAndWaitReceipt(ctx, cmd); err == nil || !strings.Contains(err.Error(), "touchpoint_quarantined") {
		t.Fatalf("command to quarantined touchpoint not blocked: %v", err)
	}
}
