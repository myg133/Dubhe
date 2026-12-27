package gateway

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/encoding/protojson"

	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

const (
	relayKindSkill      = "skill"
	relayKindCommand    = "command"
	relayKindDecision   = "decision"
	relayKindCore       = "core"
	relayCallTimeout    = 8 * time.Second
	relayHandlerTimeout = 12 * time.Second
	relayClockSkewMs    = 120000
	relayDomainRequest  = "agentos-relay-request-v1"
	relayDomainResponse = "agentos-relay-response-v1"
)

type RelayConfig struct {
	Addr       string
	Password   string
	DB         int
	Prefix     string
	InstanceID string
	LeaseTTL   time.Duration
	Secret     []byte
}

type relayRequest struct {
	ID      string `json:"id"`
	From    string `json:"from"`
	To      string `json:"to"`
	Kind    string `json:"kind"`
	TPID    string `json:"tpid"`
	Payload []byte `json:"payload"`
	WantAck bool   `json:"want_ack,omitempty"`
	TS      int64  `json:"ts"`
	Nonce   string `json:"nonce"`
	MAC     string `json:"mac"`
}

type relayResponse struct {
	ID      string `json:"id"`
	From    string `json:"from"`
	To      string `json:"to"`
	Payload []byte `json:"payload,omitempty"`
	Acked   bool   `json:"acked,omitempty"`
	Error   string `json:"error,omitempty"`
	TS      int64  `json:"ts"`
	Nonce   string `json:"nonce"`
	MAC     string `json:"mac"`
}

type relayPending struct {
	ch   chan relayResponse
	from string
}

type gatewayRelay struct {
	g      *Gateway
	cfg    RelayConfig
	client *redis.Client
	reqCh  string
	respCh string

	mu      sync.Mutex
	pending map[string]relayPending
	baseCtx context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	stopped bool

	nonceMu sync.Mutex
	seen    map[string]int64
}

func newGatewayRelay(g *Gateway, cfg RelayConfig) *gatewayRelay {
	if cfg.LeaseTTL <= 0 {
		cfg.LeaseTTL = 10 * time.Second
	}
	return &gatewayRelay{
		g:       g,
		cfg:     cfg,
		reqCh:   cfg.Prefix + "relay:req:" + cfg.InstanceID,
		respCh:  cfg.Prefix + "relay:resp:" + cfg.InstanceID,
		pending: map[string]relayPending{},
		seen:    map[string]int64{},
	}
}

func relayHMAC(secret []byte, domain string, payload []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(domain))
	mac.Write([]byte("\n"))
	mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}

func signRelayRequest(secret []byte, req *relayRequest) error {
	if len(secret) == 0 {
		return errors.New("relay secret is required")
	}
	c := *req
	c.MAC = ""
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	req.MAC = relayHMAC(secret, relayDomainRequest, raw)
	return nil
}

func verifyRelayRequest(secret []byte, req *relayRequest) bool {
	if len(secret) == 0 || req.MAC == "" || req.ID == "" || req.From == "" || req.To == "" || req.Kind == "" || req.Nonce == "" || req.TS <= 0 {
		return false
	}
	c := *req
	c.MAC = ""
	raw, err := json.Marshal(c)
	if err != nil {
		return false
	}
	want := relayHMAC(secret, relayDomainRequest, raw)
	return hmac.Equal([]byte(req.MAC), []byte(want))
}

func signRelayResponse(secret []byte, resp *relayResponse) error {
	if len(secret) == 0 {
		return errors.New("relay secret is required")
	}
	c := *resp
	c.MAC = ""
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	resp.MAC = relayHMAC(secret, relayDomainResponse, raw)
	return nil
}

func verifyRelayResponse(secret []byte, resp *relayResponse) bool {
	if len(secret) == 0 || resp.MAC == "" || resp.ID == "" || resp.From == "" || resp.To == "" || resp.Nonce == "" || resp.TS <= 0 {
		return false
	}
	c := *resp
	c.MAC = ""
	raw, err := json.Marshal(c)
	if err != nil {
		return false
	}
	want := relayHMAC(secret, relayDomainResponse, raw)
	return hmac.Equal([]byte(resp.MAC), []byte(want))
}

func (r *gatewayRelay) nowMs() int64 {
	if r.g != nil && r.g.now != nil {
		return r.g.now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

func (r *gatewayRelay) withinSkew(ts int64) bool {
	delta := r.nowMs() - ts
	if delta < 0 {
		delta = -delta
	}
	return delta <= relayClockSkewMs
}

func (r *gatewayRelay) acceptNonce(nonce string) bool {
	if nonce == "" {
		return false
	}
	now := r.nowMs()
	r.nonceMu.Lock()
	defer r.nonceMu.Unlock()
	if r.seen == nil {
		r.seen = map[string]int64{}
	}
	for k, t := range r.seen {
		if now-t > 2*relayClockSkewMs {
			delete(r.seen, k)
		}
	}
	if _, dup := r.seen[nonce]; dup {
		return false
	}
	r.seen[nonce] = now
	return true
}

func (r *gatewayRelay) start(parent context.Context) error {
	if r == nil {
		return nil
	}
	if strings.TrimSpace(r.cfg.Addr) == "" {
		return errors.New("gateway relay: redis addr is required")
	}
	if strings.TrimSpace(r.cfg.InstanceID) == "" {
		return errors.New("gateway relay: instance id is required")
	}
	if len(r.cfg.Secret) == 0 {
		if envSecret := strings.TrimSpace(os.Getenv("AGENTOS_RELAY_SECRET")); envSecret != "" {
			r.cfg.Secret = []byte(envSecret)
		}
	}
	if len(r.cfg.Secret) == 0 {
		return errors.New("gateway relay: relay credential is required (set AGENTOS_RELAY_SECRET or registry.redis.relay_secret_env)")
	}
	client := redis.NewClient(&redis.Options{Addr: r.cfg.Addr, Password: r.cfg.Password, DB: r.cfg.DB})
	pingCtx, pingCancel := context.WithTimeout(parent, 3*time.Second)
	err := client.Ping(pingCtx).Err()
	pingCancel()
	if err != nil {
		_ = client.Close()
		return fmt.Errorf("gateway relay: redis ping failed: %w", err)
	}
	ctx, cancel := context.WithCancel(parent)
	ps := client.Subscribe(ctx, r.reqCh, r.respCh)
	subCtx, subCancel := context.WithTimeout(parent, 3*time.Second)
	_, err = ps.Receive(subCtx)
	subCancel()
	if err != nil {
		cancel()
		_ = ps.Close()
		_ = client.Close()
		return fmt.Errorf("gateway relay: subscribe failed: %w", err)
	}
	r.mu.Lock()
	r.client = client
	r.baseCtx = ctx
	r.cancel = cancel
	r.done = make(chan struct{})
	r.stopped = false
	r.mu.Unlock()
	r.nonceMu.Lock()
	r.seen = map[string]int64{}
	r.nonceMu.Unlock()
	go r.loop(ctx, ps)
	return nil
}

func (r *gatewayRelay) stop() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return
	}
	r.stopped = true
	client := r.client
	r.client = nil
	cancel := r.cancel
	done := r.done
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		close(done)
	}
	if client != nil {
		_ = client.Close()
	}
}

func (r *gatewayRelay) loop(ctx context.Context, ps *redis.PubSub) {
	defer func() { _ = ps.Close() }()
	ch := ps.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			switch msg.Channel {
			case r.respCh:
				var resp relayResponse
				if err := json.Unmarshal([]byte(msg.Payload), &resp); err != nil {
					continue
				}
				if !verifyRelayResponse(r.cfg.Secret, &resp) {
					continue
				}
				if resp.To != r.cfg.InstanceID || !r.withinSkew(resp.TS) || !r.acceptNonce(resp.Nonce) {
					continue
				}
				r.deliver(resp)
			case r.reqCh:
				var req relayRequest
				if err := json.Unmarshal([]byte(msg.Payload), &req); err != nil {
					continue
				}
				if !verifyRelayRequest(r.cfg.Secret, &req) {
					continue
				}
				if req.To != r.cfg.InstanceID || req.From == r.cfg.InstanceID || !r.withinSkew(req.TS) || !r.acceptNonce(req.Nonce) {
					continue
				}
				go r.handle(req)
			}
		}
	}
}

func (r *gatewayRelay) deliver(resp relayResponse) {
	r.mu.Lock()
	p, ok := r.pending[resp.ID]
	if ok && p.from == resp.From {
		delete(r.pending, resp.ID)
	} else {
		ok = false
	}
	r.mu.Unlock()
	if ok {
		select {
		case p.ch <- resp:
		default:
		}
	}
}

func (r *gatewayRelay) ownerKey(tpID string) string {
	return r.cfg.Prefix + "relay:owner:" + tpID
}

func (r *gatewayRelay) ownerValue(connID string) string {
	return r.cfg.InstanceID + "|" + connID
}

func (r *gatewayRelay) getClient() *redis.Client {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.client
}

func (r *gatewayRelay) setOwner(tpID, connID string) error {
	client := r.getClient()
	if client == nil || tpID == "" || connID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return client.Set(ctx, r.ownerKey(tpID), r.ownerValue(connID), r.cfg.LeaseTTL).Err()
}

func (r *gatewayRelay) refreshOwner(tpID, connID string) error {
	return r.setOwner(tpID, connID)
}

func (r *gatewayRelay) clearOwner(tpID, connID string) {
	client := r.getClient()
	if client == nil || tpID == "" || connID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	script := `if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('DEL', KEYS[1]) else return 0 end`
	_ = client.Eval(ctx, script, []string{r.ownerKey(tpID)}, r.ownerValue(connID)).Err()
}

func (r *gatewayRelay) owner(ctx context.Context, tpID string) (string, error) {
	client := r.getClient()
	if client == nil {
		return "", errors.New("relay unavailable")
	}
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	val, err := client.Get(c, r.ownerKey(tpID)).Result()
	if errors.Is(err, redis.Nil) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if i := strings.Index(val, "|"); i >= 0 {
		val = val[:i]
	}
	return val, nil
}

func (r *gatewayRelay) call(ctx context.Context, tpID, kind string, payload []byte, wantAck bool) (relayResponse, error) {
	if r.getClient() == nil {
		return relayResponse{}, fmt.Errorf("touchpoint_unavailable: %s", tpID)
	}
	owner, err := r.owner(ctx, tpID)
	if err != nil {
		return relayResponse{}, fmt.Errorf("touchpoint_unavailable: %s (relay owner: %v)", tpID, err)
	}
	if owner == "" || owner == r.cfg.InstanceID {
		return relayResponse{}, fmt.Errorf("touchpoint_unavailable: %s", tpID)
	}
	id := uuid.NewString()
	ch := make(chan relayResponse, 1)
	r.mu.Lock()
	if r.stopped || r.done == nil {
		r.mu.Unlock()
		return relayResponse{}, fmt.Errorf("touchpoint_unavailable: %s (relay stopped)", tpID)
	}
	r.pending[id] = relayPending{ch: ch, from: owner}
	done := r.done
	client := r.client
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.pending, id)
		r.mu.Unlock()
	}()
	req := relayRequest{
		ID: id, From: r.cfg.InstanceID, To: owner, Kind: kind, TPID: tpID,
		Payload: payload, WantAck: wantAck, TS: r.nowMs(), Nonce: uuid.NewString(),
	}
	if err := signRelayRequest(r.cfg.Secret, &req); err != nil {
		return relayResponse{}, err
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return relayResponse{}, err
	}
	pubCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	perr := client.Publish(pubCtx, r.cfg.Prefix+"relay:req:"+owner, raw).Err()
	cancel()
	if perr != nil {
		return relayResponse{}, fmt.Errorf("touchpoint_unavailable: %s (relay publish: %v)", tpID, perr)
	}
	timeout := relayCallTimeout
	if dl, ok := ctx.Deadline(); ok {
		rem := time.Until(dl)
		if rem <= 0 {
			return relayResponse{}, fmt.Errorf("touchpoint_unavailable: %s (relay: %v)", tpID, ctx.Err())
		}
		if rem < timeout {
			timeout = rem
		}
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case resp := <-ch:
		if resp.Error != "" {
			return resp, errors.New(resp.Error)
		}
		return resp, nil
	case <-ctx.Done():
		return relayResponse{}, fmt.Errorf("touchpoint_unavailable: %s (relay: %v)", tpID, ctx.Err())
	case <-done:
		return relayResponse{}, fmt.Errorf("touchpoint_unavailable: %s (relay stopped)", tpID)
	case <-timer.C:
		return relayResponse{}, fmt.Errorf("touchpoint_unavailable: %s (relay timeout)", tpID)
	}
}

func (r *gatewayRelay) reply(requester string, resp relayResponse) {
	if requester == "" {
		return
	}
	r.mu.Lock()
	client := r.client
	r.mu.Unlock()
	if client == nil {
		return
	}
	resp.From = r.cfg.InstanceID
	resp.To = requester
	resp.TS = r.nowMs()
	resp.Nonce = uuid.NewString()
	if err := signRelayResponse(r.cfg.Secret, &resp); err != nil {
		return
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = client.Publish(ctx, r.cfg.Prefix+"relay:resp:"+requester, raw).Err()
}

func (r *gatewayRelay) handle(req relayRequest) {
	r.mu.Lock()
	base := r.baseCtx
	r.mu.Unlock()
	if base == nil {
		return
	}
	ctx, cancel := context.WithTimeout(base, relayHandlerTimeout)
	defer cancel()
	resp := relayResponse{ID: req.ID}
	switch req.Kind {
	case relayKindSkill:
		raw, err := r.g.relayHandleSkill(ctx, req.TPID, req.Payload)
		if err != nil {
			resp.Error = err.Error()
		} else {
			resp.Payload = raw
		}
	case relayKindCommand:
		raw, acked, err := r.g.relayHandleCommand(ctx, req.TPID, req.Payload, req.WantAck)
		if err != nil {
			resp.Error = err.Error()
		} else {
			resp.Payload = raw
			resp.Acked = acked
		}
	case relayKindDecision:
		if err := r.g.relayHandleDecision(ctx, req.TPID, req.Payload); err != nil {
			resp.Error = err.Error()
		}
	case relayKindCore:
		if err := r.g.relayHandleCore(ctx, req.TPID, req.Payload); err != nil {
			resp.Error = err.Error()
		}
	default:
		resp.Error = "gateway relay: unknown kind " + req.Kind
	}
	r.reply(req.From, resp)
}

func (r *gatewayRelay) callSkill(ctx context.Context, tpID, requestID string, msg *pb.CoreMessage) (*pb.TouchpointMessage, error) {
	raw, err := protojson.Marshal(msg)
	if err != nil {
		return nil, err
	}
	resp, err := r.call(ctx, tpID, relayKindSkill, raw, false)
	if err != nil {
		return nil, err
	}
	out := &pb.TouchpointMessage{}
	if err := protojson.Unmarshal(resp.Payload, out); err != nil {
		return nil, fmt.Errorf("gateway relay: decode skill response: %w", err)
	}
	return out, nil
}

func (r *gatewayRelay) sendCommand(ctx context.Context, tpID string, cmd *pb.Command, wantAck bool) (*pb.Receipt, bool, error) {
	raw, err := protojson.Marshal(cmd)
	if err != nil {
		return nil, false, err
	}
	resp, err := r.call(ctx, tpID, relayKindCommand, raw, wantAck)
	if err != nil {
		return nil, false, err
	}
	receipt := &pb.Receipt{}
	if err := protojson.Unmarshal(resp.Payload, receipt); err != nil {
		return nil, false, fmt.Errorf("gateway relay: decode receipt: %w", err)
	}
	return receipt, resp.Acked, nil
}

func (r *gatewayRelay) sendDecision(ctx context.Context, tpID string, dec *pb.ApprovalDecision) error {
	raw, err := protojson.Marshal(dec)
	if err != nil {
		return err
	}
	_, err = r.call(ctx, tpID, relayKindDecision, raw, false)
	return err
}

func (r *gatewayRelay) sendCore(ctx context.Context, tpID string, msg *pb.CoreMessage) error {
	raw, err := protojson.Marshal(msg)
	if err != nil {
		return err
	}
	_, err = r.call(ctx, tpID, relayKindCore, raw, false)
	return err
}

func (g *Gateway) relayHandleSkill(ctx context.Context, tpID string, payload []byte) ([]byte, error) {
	msg := &pb.CoreMessage{}
	if err := protojson.Unmarshal(payload, msg); err != nil {
		return nil, err
	}
	conn := g.commandConn(tpID)
	if conn == nil {
		return nil, fmt.Errorf("touchpoint_unavailable: %s", tpID)
	}
	requestID := ""
	if msg.GetDescribeSkill() != nil {
		requestID = msg.GetDescribeSkill().GetRequestId()
	} else if msg.GetFetchSkill() != nil {
		requestID = msg.GetFetchSkill().GetRequestId()
	}
	resp, err := g.callSkillOnConn(ctx, conn, requestID, msg)
	if err != nil {
		return nil, err
	}
	return protojson.Marshal(resp)
}

func (g *Gateway) relayHandleCommand(ctx context.Context, tpID string, payload []byte, wantAck bool) ([]byte, bool, error) {
	cmd := &pb.Command{}
	if err := protojson.Unmarshal(payload, cmd); err != nil {
		return nil, false, err
	}
	conn, err := g.connectionForCommand(tpID)
	if err != nil {
		return nil, false, err
	}
	if conn.getState() == StateDegraded && cmd.Action != "read" && cmd.Action != "reconcile" && cmd.Action != "cancel" && cmd.Action != "replay" {
		g.stats.CommandsRejectedDegraded.Add(1)
		return nil, false, fmt.Errorf("touchpoint_degraded_read_only: %s", tpID)
	}
	cmd.CommandSeq = conn.nextCmdSeq()
	g.stats.CommandsDispatched.Add(1)
	waitKey := cmd.IdempotencyKey
	if waitKey == "" {
		waitKey = cmd.CommandId
	}
	ch := make(chan *pb.Receipt, 1)
	conn.addWaiter(waitKey, ch)
	if cmd.CommandId != "" && cmd.CommandId != waitKey {
		conn.addWaiter(cmd.CommandId, ch)
	}
	var ackCh chan *pb.Ack
	if wantAck && cmd.CommandId != "" {
		ackCh = make(chan *pb.Ack, 1)
		conn.addAckWaiter(cmd.CommandId, ackCh)
	}
	defer func() {
		conn.removeWaiter(waitKey, ch)
		if cmd.CommandId != "" && cmd.CommandId != waitKey {
			conn.removeWaiter(cmd.CommandId, ch)
		}
		if ackCh != nil {
			conn.removeAckWaiter(cmd.CommandId)
		}
		if conn.getState() == StateDraining && conn.inflightCount() == 0 {
			g.finishDrain(conn)
		}
	}()
	if err := conn.send(&pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_Command{Command: cmd}}); err != nil {
		return nil, false, fmt.Errorf("send command: %w", err)
	}
	acked := false
	if ackCh != nil {
		select {
		case <-ackCh:
			acked = true
		case r := <-ch:
			raw, merr := protojson.Marshal(r)
			return raw, false, merr
		case <-ctx.Done():
			return nil, false, fmt.Errorf("wait receipt for command %s: %w", cmd.CommandId, ctx.Err())
		}
	}
	select {
	case r := <-ch:
		raw, merr := protojson.Marshal(r)
		return raw, acked, merr
	case <-ctx.Done():
		return nil, acked, fmt.Errorf("wait receipt for command %s: %w", cmd.CommandId, ctx.Err())
	}
}

func (g *Gateway) relayHandleDecision(ctx context.Context, tpID string, payload []byte) error {
	dec := &pb.ApprovalDecision{}
	if err := protojson.Unmarshal(payload, dec); err != nil {
		return err
	}
	if dec.ApprovalId == "" {
		return errors.New("relay approval decision: approval_id is required")
	}
	switch dec.Decision {
	case "approved":
		if dec.Approval == nil {
			return errors.New("relay approval decision: approval credential is required")
		}
		if err := sign.VerifyApprovalCredential(g.kp.Public, dec.Approval); err != nil {
			return fmt.Errorf("relay approval decision: invalid credential: %w", err)
		}
		if dec.Approval.ApprovalId != dec.ApprovalId || dec.Approval.ArgsDigest != dec.ArgsDigest {
			return errors.New("relay approval decision: credential binding mismatch")
		}
	case "rejected":
	default:
		return fmt.Errorf("relay approval decision: invalid decision %q", dec.Decision)
	}
	conn, err := g.connectionForCommand(tpID)
	if err != nil {
		return err
	}
	return conn.send(&pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_ApprovalDecision{ApprovalDecision: dec}})
}

func (g *Gateway) relayHandleCore(ctx context.Context, tpID string, payload []byte) error {
	msg := &pb.CoreMessage{}
	if err := protojson.Unmarshal(payload, msg); err != nil {
		return err
	}
	conn := g.commandConn(tpID)
	if conn == nil {
		return fmt.Errorf("touchpoint_unavailable: %s", tpID)
	}
	return conn.send(msg)
}
