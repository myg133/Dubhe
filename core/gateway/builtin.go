package gateway

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"agentos/core/audit"
	"agentos/core/registry"
	"agentos/core/store"
	"agentos/shared/obs"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type BuiltinSpec struct {
	TouchpointID string
	OwnerDept    string
	Scope        string
	Kind         string
	PublicKey    []byte
	Manifest     *pb.CapabilityManifest
}

type BuiltinHandler interface {
	HandleCoreMessage(msg *pb.CoreMessage)
}

func (g *Gateway) AttachBuiltin(spec BuiltinSpec, handler BuiltinHandler) (string, error) {
	if handler == nil {
		return "", errors.New("builtin handler is required")
	}
	if spec.TouchpointID == "" || len(spec.PublicKey) == 0 || spec.Manifest == nil {
		return "", errors.New("builtin spec requires touchpoint_id, public_key and manifest")
	}
	if g.isQuarantined(spec.TouchpointID) {
		return "", fmt.Errorf("touchpoint_quarantined: %s", spec.TouchpointID)
	}
	nowMs := g.now().UnixMilli()
	connCtx, cancel := context.WithCancel(g.ctx)
	kind := spec.Kind
	if kind == "" {
		kind = "self"
	}
	conn := &Conn{
		ID:              "conn-" + spec.TouchpointID + "-" + uuid.NewString()[:8],
		TouchpointID:    spec.TouchpointID,
		OwnerDept:       spec.OwnerDept,
		Scope:           spec.Scope,
		Kind:            kind,
		Builtin:         true,
		PublicKey:       ed25519.PublicKey(append([]byte(nil), spec.PublicKey...)),
		State:           StateRegistering,
		CreatedAtMs:     nowMs,
		CertIdentity:    spec.TouchpointID,
		CertSerial:      "builtin",
		sendCh:          make(chan *pb.CoreMessage, 512),
		done:            make(chan struct{}),
		cancel:          cancel,
		lastHeartbeatMs: nowMs,
		pendingSkills:   map[string]chan *pb.TouchpointMessage{},
		receiptWaiters:  map[string][]chan *pb.Receipt{},
		ackWaiters:      map[string]chan *pb.Ack{},
	}
	g.mu.Lock()
	if old, ok := g.byTP[spec.TouchpointID]; ok && old != conn {
		old.close()
	}
	g.conns[conn.ID] = conn
	g.byTP[spec.TouchpointID] = conn
	g.mu.Unlock()
	go func() {
		for {
			select {
			case <-conn.done:
				return
			case <-connCtx.Done():
				return
			case msg := <-conn.sendCh:
				if msg == nil {
					continue
				}
				handler.HandleCoreMessage(msg)
			}
		}
	}()
	go func() {
		<-conn.done
		g.mu.Lock()
		delete(g.conns, conn.ID)
		if cur, ok := g.byTP[spec.TouchpointID]; ok && cur == conn {
			delete(g.byTP, spec.TouchpointID)
			g.mu.Unlock()
			if g.relay != nil {
				g.relay.clearOwner(spec.TouchpointID, conn.ID)
			}
			_ = g.reg.SetConnected(spec.TouchpointID, false, conn.ID)
			_, _ = g.audit.Append(audit.Record{EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"}, Decision: "touchpoint_disconnected", TouchpointID: spec.TouchpointID, Detail: "connection_id=" + conn.ID + " builtin=true"})
			g.notifyTouchpointState(spec.TouchpointID)
			return
		}
		g.mu.Unlock()
	}()
	g.handleRegister(conn, &pb.CapabilityManifestRegister{Manifest: spec.Manifest})
	state := conn.getState()
	if state != StateActive {
		conn.close()
		return "", fmt.Errorf("builtin register rejected for %s", spec.TouchpointID)
	}
	return conn.ID, nil
}

func (g *Gateway) BuiltinAvailable(tpID string) bool {
	return g.builtinConn(tpID) != nil
}

func (g *Gateway) RotateBuiltinKey(tpID string, pub ed25519.PublicKey, manifest *pb.CapabilityManifest) error {
	if len(pub) != ed25519.PublicKeySize || manifest == nil {
		return errors.New("builtin rotate requires public key and manifest")
	}
	conn := g.builtinConn(tpID)
	if conn == nil {
		return fmt.Errorf("builtin_touchpoint_unavailable: %s", tpID)
	}
	if g.isQuarantined(tpID) {
		return fmt.Errorf("touchpoint_quarantined: %s", tpID)
	}
	conn.setPublicKey(pub)
	g.handleManifestChanged(conn, &pb.CapabilityManifestChanged{
		ManifestVersion: manifest.GetManifestVersion(),
		Manifest:        manifest,
		Changed:         []string{"public_key"},
	})
	return nil
}

func (g *Gateway) builtinConn(tpID string) *Conn {
	g.mu.Lock()
	conn := g.byTP[tpID]
	g.mu.Unlock()
	if conn == nil || !conn.Builtin {
		return nil
	}
	return conn
}

func (g *Gateway) PublishBuiltinMessage(tpID string, msg *pb.TouchpointMessage) error {
	if msg == nil {
		return errors.New("message is required")
	}
	conn := g.builtinConn(tpID)
	if conn == nil {
		return fmt.Errorf("builtin_touchpoint_unavailable: %s", tpID)
	}
	g.handleMessage(conn, msg)
	return nil
}

func (g *Gateway) PublishBuiltinEvent(tpID string, ev *pb.Event) error {
	if ev == nil {
		return errors.New("event is required")
	}
	if g.isQuarantined(tpID) {
		g.auditEventBlocked(tpID, ev)
		return fmt.Errorf("touchpoint_quarantined: %s", tpID)
	}
	conn := g.builtinConn(tpID)
	if conn == nil {
		return fmt.Errorf("builtin_touchpoint_unavailable: %s", tpID)
	}
	g.handleEvent(conn, ev)
	return nil
}

func (g *Gateway) DeliverBuiltinReceipt(tpID string, r *pb.Receipt) error {
	if r == nil {
		return errors.New("receipt is required")
	}
	conn := g.builtinConn(tpID)
	if conn == nil {
		return fmt.Errorf("builtin_touchpoint_unavailable: %s", tpID)
	}
	g.handleReceipt(conn, r)
	return nil
}

func (g *Gateway) QuarantineTouchpoint(tpID, serial, reason, actor string) error {
	tpID = strings.TrimSpace(tpID)
	if tpID == "" {
		return errors.New("touchpoint_id is required")
	}
	return g.quarantineTouchpoint(tpID, serial, reason, actor)
}

type quarantineRecord struct {
	TouchpointID    string `json:"touchpoint_id"`
	Serial          string `json:"serial,omitempty"`
	Reason          string `json:"reason,omitempty"`
	Actor           string `json:"actor,omitempty"`
	AtMs            int64  `json:"at_ms"`
	Builtin         bool   `json:"builtin,omitempty"`
	Kind            string `json:"kind,omitempty"`
	ManifestVersion string `json:"manifest_version,omitempty"`
}

func (s quarantineRecord) state() registry.QuarantineState {
	return registry.QuarantineState{
		TouchpointID: s.TouchpointID, Serial: s.Serial, Reason: s.Reason, Actor: s.Actor, AtMs: s.AtMs,
		Builtin: s.Builtin, Kind: s.Kind, ManifestVersion: s.ManifestVersion,
	}
}

func quarantineKey(tpID string) string { return "quarantine:" + tpID }

func (g *Gateway) loadQuarantine() error {
	recs := []quarantineRecord{}
	if g.st != nil {
		if err := g.st.View(func(tx *store.Tx) error {
			return tx.Bucket([]byte(store.BKv)).ForEach(func(k, v []byte) error {
				if !strings.HasPrefix(string(k), "quarantine:") {
					return nil
				}
				var rec quarantineRecord
				if err := json.Unmarshal(v, &rec); err != nil {
					return nil
				}
				if rec.TouchpointID != "" {
					recs = append(recs, rec)
				}
				return nil
			})
		}); err != nil {
			return err
		}
	}
	for _, rec := range recs {
		g.reg.SetQuarantine(rec.state())
	}
	return nil
}

func (g *Gateway) isQuarantined(tpID string) bool {
	if g.reg == nil || tpID == "" {
		return false
	}
	return g.reg.IsQuarantined(tpID)
}

func (g *Gateway) quarantineTouchpoint(tpID, serial, reason, actor string) error {
	if tpID == "" || g.isQuarantined(tpID) {
		return nil
	}
	nowMs := g.now().UnixMilli()
	rec := quarantineRecord{TouchpointID: tpID, Serial: serial, Reason: reason, Actor: actor, AtMs: nowMs, ManifestVersion: ""}
	if info, ok := g.reg.Get(tpID); ok && info != nil {
		rec.Builtin = info.Builtin
		rec.Kind = info.Kind
		rec.ManifestVersion = info.ManifestVersion
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if g.st != nil {
		if err := g.st.Update(func(tx *store.Tx) error {
			return tx.Bucket([]byte(store.BKv)).Put([]byte(quarantineKey(tpID)), raw)
		}); err != nil {
			return err
		}
	}
	g.reg.SetQuarantine(rec.state())
	_, _ = g.audit.Append(audit.Record{
		EventType: audit.TypeAdmin, RequesterID: actor, Principal: &audit.Principal{UserID: actor, AgentID: "star-core"},
		TouchpointID: tpID, Decision: "touchpoint_quarantined",
		Detail: fmt.Sprintf("touchpoint=%s serial=%s reason=%s isolation=new_tasks_rejected,in_flight_converged,approvals_blocked,events_isolated,commands_isolated", tpID, serial, reason),
	})
	g.notifyTouchpointState(tpID)
	g.mu.Lock()
	tpConns := []*Conn{}
	for _, c := range g.conns {
		if c.TouchpointID == tpID {
			tpConns = append(tpConns, c)
		}
	}
	g.mu.Unlock()
	for _, c := range tpConns {
		c.close()
	}
	g.quarantineHandlerMu.RLock()
	h := g.quarantineHandler
	g.quarantineHandlerMu.RUnlock()
	if h != nil {
		h(tpID, serial, reason, actor)
	}
	return nil
}

func (g *Gateway) UnquarantineTouchpoint(tpID, actor, reason string) (bool, error) {
	if tpID == "" {
		return false, errors.New("touchpoint_id is required")
	}
	if !g.isQuarantined(tpID) {
		return false, nil
	}
	if g.st != nil {
		if err := g.st.Update(func(tx *store.Tx) error {
			return tx.Bucket([]byte(store.BKv)).Delete([]byte(quarantineKey(tpID)))
		}); err != nil {
			return false, err
		}
	}
	g.reg.ClearQuarantine(tpID)
	_, _ = g.audit.Append(audit.Record{
		EventType: audit.TypeAdmin, RequesterID: actor, Principal: &audit.Principal{UserID: actor, AgentID: "star-core"},
		TouchpointID: tpID, Decision: "touchpoint_unquarantined", Detail: "touchpoint=" + tpID + " reason=" + reason,
	})
	g.notifyTouchpointState(tpID)
	return true, nil
}

func (g *Gateway) SetQuarantineHandler(fn func(tpID, serial, reason, actor string)) {
	g.quarantineHandlerMu.Lock()
	g.quarantineHandler = fn
	g.quarantineHandlerMu.Unlock()
}

func (g *Gateway) QuarantinedTouchpoints() []registry.QuarantineState {
	if g.reg == nil {
		return nil
	}
	out := []registry.QuarantineState{}
	for _, info := range g.reg.All() {
		if info == nil || !info.Quarantined {
			continue
		}
		st, ok := g.reg.Quarantine(info.TouchpointID)
		if !ok {
			st = registry.QuarantineState{TouchpointID: info.TouchpointID, Reason: info.QuarantineReason, AtMs: info.QuarantinedAtMs, Builtin: info.Builtin}
		}
		out = append(out, st)
	}
	return out
}

func (g *Gateway) auditEventBlocked(tpID string, ev *pb.Event) {
	_, _ = g.audit.Append(audit.Record{
		EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"}, TouchpointID: tpID,
		Decision: "event_quarantine_blocked", TraceID: ev.GetTraceId(),
		Detail: fmt.Sprintf("source=%s event_id=%s schema=%s", ev.GetSource(), ev.GetEventId(), ev.GetSchemaId()),
	})
}

func (g *Gateway) checkReceiptAnomaly(tpID string, r *pb.Receipt) {
	if r == nil || g.cfg == nil {
		return
	}
	maxLatency := g.cfg.SelfAnchor.ReceiptAnomalyMaxLatencyMs
	toolCall := r.Kind == "" || r.Kind == "command"
	anomaly := ""
	if r.FinishedAtMs > 0 && r.StartedAtMs > 0 && r.FinishedAtMs < r.StartedAtMs {
		anomaly = "negative_latency"
	}
	if anomaly == "" && toolCall && r.Outcome == "succeeded" && strings.TrimSpace(r.ToolName) == "" {
		anomaly = "missing_tool_name"
	}
	if anomaly == "" && strings.TrimSpace(r.ResultJson) != "" && !json.Valid([]byte(r.ResultJson)) {
		anomaly = "invalid_result_json"
	}
	latencyMs := int64(0)
	if r.FinishedAtMs > r.StartedAtMs && r.StartedAtMs > 0 {
		latencyMs = r.FinishedAtMs - r.StartedAtMs
	}
	if anomaly == "" && toolCall && maxLatency > 0 && latencyMs > maxLatency && !strings.Contains(r.ResultJson, "boot_id_before") && !strings.Contains(r.Reason, "recovered") {
		anomaly = "latency_outlier"
	}
	if anomaly == "" || g.ctx == nil || g.ctx.Err() != nil {
		return
	}
	nowMs := g.now().UnixMilli()
	g.mu.Lock()
	if g.anomalySeen == nil {
		g.anomalySeen = map[string]int64{}
	}
	if _, seen := g.anomalySeen[r.ReceiptId]; seen {
		g.mu.Unlock()
		return
	}
	g.anomalySeen[r.ReceiptId] = nowMs
	g.mu.Unlock()
	_, _ = g.audit.Append(audit.Record{
		EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"}, TouchpointID: tpID,
		Decision: "receipt_anomaly", ReceiptID: r.ReceiptId, TaskID: r.TaskId, StepID: r.StepId,
		TraceID: r.TraceId, Detail: fmt.Sprintf("reason=%s latency_ms=%d tool=%s outcome=%s", anomaly, latencyMs, r.ToolName, r.Outcome),
	})
	payload, _ := json.Marshal(map[string]any{
		"type": "governance.receipt_anomaly", "reason": anomaly, "touchpoint_id": tpID, "receipt_id": r.ReceiptId,
		"latency_ms": latencyMs, "tool": r.ToolName, "outcome": r.Outcome, "severity": "warning",
		"title": "回执异常", "detail": fmt.Sprintf("touchpoint=%s reason=%s latency_ms=%d", tpID, anomaly, latencyMs),
	})
	if g.st != nil {
		g.govEventMu.Lock()
		last, _ := g.st.LastEventSeq()
		ev := &pb.Event{
			EventId: "gov-" + uuid.NewString(), TouchpointId: "", Source: "core-governance",
			SchemaId: "governance.alert", SchemaVersion: "1", Cursor: int64(last) + 1,
			EventType: "governance.receipt_anomaly", Priority: pb.Event_NORMAL, Sensitivity: "S1",
			OccurredAtMs: nowMs, Payload: payload, EntityId: tpID,
		}
		res, err := g.st.AppendEvent("", ev, nowMs, g.cfg.DedupWindowMs)
		g.govEventMu.Unlock()
		if err == nil && !res.Duplicate && g.disp != nil {
			g.disp.Notify()
		}
	}
	obs.Default().Counter("agentos.receipts.anomaly", map[string]string{"touchpoint": tpID, "reason": anomaly}, 1)
}
