package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"agentos/core/audit"
	"agentos/core/governance"
	"agentos/core/store"
	"agentos/shared/identity"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func (g *Gateway) Replay(ctx context.Context, tpID, source string, fromCursor, toCursor int64, actor string) (*pb.Receipt, error) {
	if actor == "" {
		actor = "platform-operator"
	}
	tok, err := g.gov.IssueRequesterToken(governance.TokenClaims{
		Subject:        actor,
		DeptID:         "platform",
		Scope:          []string{"protocol.replay"},
		MaxSensitivity: "S3",
		TouchpointID:   tpID,
	})
	if err != nil {
		return nil, err
	}
	params, _ := json.Marshal(map[string]any{"source": source, "from_cursor": fromCursor, "to_cursor": toCursor})
	cmd := &pb.Command{
		CommandId:        "cmd-replay-" + uuid.NewString()[:12],
		IntentId:         "replay",
		Action:           "replay",
		Params:           params,
		Requester:        tok,
		DeadlineMs:       g.now().UnixMilli() + g.cfg.Command.TimeoutMs,
		TraceId:          "replay-" + uuid.NewString()[:8],
		SkillRef:         "",
		ReplaySource:     source,
		ReplayFromCursor: fromCursor,
		ReplayToCursor:   toCursor,
	}
	waitCtx, cancel := context.WithTimeout(ctx, time.Duration(g.cfg.Command.TimeoutMs)*time.Millisecond)
	defer cancel()
	return g.SendCommandAndWaitReceipt(waitCtx, cmd)
}

func (g *Gateway) DisconnectTouchpoint(tpID string) bool {
	g.mu.Lock()
	conn := g.byTP[tpID]
	g.mu.Unlock()
	if conn == nil {
		return false
	}
	conn.close()
	return true
}

func (g *Gateway) RevokeCertificate(serial, actor, reason string) error {
	n := identity.NormalizeSerial(serial)
	if n == "" {
		return errors.New("certificate serial is required")
	}
	if err := g.st.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BRevoked)).Put([]byte(n), []byte("revoked"))
	}); err != nil {
		return err
	}
	g.revMu.Lock()
	if g.revoked == nil {
		g.revoked = map[string]bool{}
	}
	g.revoked[n] = true
	g.revMu.Unlock()
	_, _ = g.audit.Append(audit.Record{
		EventType:   audit.TypeAdmin,
		Decision:    "cert_revoked",
		RequesterID: actor,
		Principal:   &audit.Principal{UserID: actor, AgentID: "star-core"},
		Detail:      "serial=" + n + " reason=" + reason,
	})
	g.mu.Lock()
	conns := make([]*Conn, 0, len(g.conns))
	for _, c := range g.conns {
		if identity.NormalizeSerial(c.CertSerial) == n {
			conns = append(conns, c)
		}
	}
	g.mu.Unlock()
	for _, c := range conns {
		c.close()
	}
	return nil
}

func (g *Gateway) RevokeTouchpointCertificate(tpID, actor, reason string) (string, error) {
	g.mu.Lock()
	conn := g.byTP[tpID]
	g.mu.Unlock()
	if conn == nil {
		return "", fmt.Errorf("touchpoint %s not connected", tpID)
	}
	serial := conn.CertSerial
	if serial == "" {
		return "", fmt.Errorf("touchpoint %s has no client certificate identity", tpID)
	}
	if err := g.RevokeCertificate(serial, actor, reason); err != nil {
		return "", err
	}
	return serial, nil
}

func (g *Gateway) RevokedCertCount() int {
	g.revMu.RLock()
	defer g.revMu.RUnlock()
	return len(g.revoked)
}
