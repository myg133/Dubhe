package gateway

import (
	"log"

	"agentos/core/audit"
	"agentos/core/store"
	"agentos/shared/obs"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func (g *Gateway) handleReceipt(conn *Conn, r *pb.Receipt) {
	g.stats.ReceiptsReceived.Add(1)
	if r == nil {
		return
	}
	if r.TouchpointId == "" {
		r.TouchpointId = conn.TouchpointID
	}
	if r.TouchpointId != conn.TouchpointID {
		g.stats.ReceiptsInvalid.Add(1)
		obs.Default().Counter("agentos.receipts.invalid", map[string]string{"touchpoint": conn.TouchpointID, "reason": "touchpoint_mismatch"}, 1)
		return
	}
	if err := sign.VerifyReceipt(conn.publicKey(), r); err != nil {
		g.stats.ReceiptsInvalid.Add(1)
		g.stats.ReceiptsInvalidSignature.Add(1)
		obs.Default().Counter("agentos.receipts.invalid", map[string]string{"touchpoint": conn.TouchpointID, "reason": "signature"}, 1)
		_, _ = g.audit.Append(audit.Record{
			EventType: audit.TypeReceipt, TouchpointID: conn.TouchpointID, TaskID: r.TaskId, RunID: r.RunId, StepID: r.StepId,
			Principal: &audit.Principal{AgentID: "star-core"},
			ReceiptID: r.ReceiptId, Decision: "signature_invalid", TraceID: r.TraceId, Detail: err.Error(),
		})
		log.Printf("[gateway] invalid receipt signature from %s receipt=%s: %v", conn.TouchpointID, r.ReceiptId, err)
		return
	}
	g.checkReceiptAnomaly(conn.TouchpointID, r)

	if (r.Kind == "" || r.Kind == "command") && r.IdempotencyKey != "" && r.Decision == "allowed" {
		if err := g.storeReceipt(r); err != nil {
			log.Printf("[gateway] store receipt failed: %v", err)
		}
	}
	conn.mu.Lock()
	var waiters []chan *pb.Receipt
	if r.IdempotencyKey != "" {
		if list := conn.receiptWaiters[r.IdempotencyKey]; len(list) > 0 {
			waiters = append(waiters, list...)
			delete(conn.receiptWaiters, r.IdempotencyKey)
		}
	}
	if r.CommandId != "" && r.CommandId != r.IdempotencyKey {
		if list := conn.receiptWaiters[r.CommandId]; len(list) > 0 {
			waiters = append(waiters, list...)
			delete(conn.receiptWaiters, r.CommandId)
		}
	}
	conn.receiptsRouted++
	state := conn.State
	inflight := 0
	for _, list := range conn.receiptWaiters {
		inflight += len(list)
	}
	conn.mu.Unlock()
	for _, ch := range waiters {
		select {
		case ch <- r:
		default:
		}
	}
	obs.Default().Counter("agentos.receipts.received", map[string]string{
		"touchpoint": conn.TouchpointID, "decision": r.Decision, "outcome": r.Outcome, "kind": r.Kind,
	}, 1)
	if state == StateDraining && inflight == 0 {
		g.finishDrain(conn)
	}
}

func (g *Gateway) handleAck(conn *Conn, ack *pb.Ack) {
	if ack == nil {
		return
	}
	g.stats.AcksReceived.Add(1)
	conn.mu.Lock()
	if ack.AckedCommandSeq > conn.ackedCommandSeq {
		conn.ackedCommandSeq = ack.AckedCommandSeq
	}
	var chans []chan *pb.Ack
	for _, id := range ack.AckedCommandIds {
		if ch, ok := conn.ackWaiters[id]; ok {
			chans = append(chans, ch)
			delete(conn.ackWaiters, id)
		}
	}
	conn.mu.Unlock()
	for _, ch := range chans {
		select {
		case ch <- ack:
		default:
		}
	}
}

func (g *Gateway) storeReceipt(r *pb.Receipt) error {
	raw, err := store.MarshalProto(r)
	if err != nil {
		return err
	}
	return g.st.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BReceipts)).Put([]byte(r.IdempotencyKey), raw)
	})
}

func (g *Gateway) LookupStoredReceipt(idemKey string) (*pb.Receipt, bool) {
	if idemKey == "" {
		return nil, false
	}
	var raw []byte
	err := g.st.View(func(tx *store.Tx) error {
		v := tx.Bucket([]byte(store.BReceipts)).Get([]byte(idemKey))
		if v != nil {
			raw = append([]byte(nil), v...)
		}
		return nil
	})
	if err != nil || len(raw) == 0 {
		return nil, false
	}
	r := &pb.Receipt{}
	if err := store.UnmarshalProto(raw, r); err != nil {
		return nil, false
	}
	return r, true
}
