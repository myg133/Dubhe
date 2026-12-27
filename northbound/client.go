package northbound

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"agentos/core/hub"
)

type ClientOptions struct {
	Token        string
	ClientID     string
	ClientType   string
	Capabilities *HelloCapabilities
	Locale       string
	TraceID      string
	TLSConfig    *tls.Config
	Headers      http.Header
}

type Client struct {
	conn      *WSConn
	SessionID string
	Welcome   WelcomePayload

	mu        sync.Mutex
	pending   map[string]chan Envelope
	events    chan Envelope
	done      chan struct{}
	closeOnce sync.Once
	readErr   error
}

func wsURLFromBase(base string) (string, error) {
	b := strings.TrimSpace(base)
	if b == "" {
		return "", errors.New("hub base url is required")
	}
	switch {
	case strings.HasPrefix(b, "https://"):
		b = "wss://" + strings.TrimPrefix(b, "https://")
	case strings.HasPrefix(b, "http://"):
		b = "ws://" + strings.TrimPrefix(b, "http://")
	case strings.HasPrefix(b, "wss://"), strings.HasPrefix(b, "ws://"):
	default:
		return "", fmt.Errorf("unsupported hub base url %q", base)
	}
	b = strings.TrimRight(b, "/")
	if !strings.HasSuffix(b, "/hub/v1/ws") {
		b += "/hub/v1/ws"
	}
	return b, nil
}

func Dial(ctx context.Context, baseURL string, opts ClientOptions) (*Client, error) {
	wsURL, err := wsURLFromBase(baseURL)
	if err != nil {
		return nil, err
	}
	if opts.ClientID == "" {
		opts.ClientID = "client-" + strings.ReplaceAll(fmt.Sprintf("%d", time.Now().UnixNano()), " ", "")
	}
	if opts.ClientType == "" {
		opts.ClientType = clientTypeWeb
	}
	headers := http.Header{}
	for k, v := range opts.Headers {
		headers[k] = append([]string(nil), v...)
	}
	if opts.Token != "" && headers.Get("Authorization") == "" {
		headers.Set("Authorization", "Bearer "+opts.Token)
	}
	conn, resp, err := DialWS(ctx, wsURL, opts.TLSConfig, headers)
	if err != nil {
		if resp != nil {
			return nil, fmt.Errorf("hub websocket upgrade failed: HTTP %d", resp.StatusCode)
		}
		return nil, err
	}
	helloPayload := HelloPayload{
		ClientID: opts.ClientID, ClientType: opts.ClientType,
		Capabilities: opts.Capabilities, Locale: opts.Locale, IdPToken: opts.Token,
	}
	hello, err := NewEnvelope(TypeClientHello, "", opts.TraceID, "", helloPayload)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	raw, err := MarshalEnvelope(hello)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := conn.WriteText(raw); err != nil {
		_ = conn.Close()
		return nil, err
	}
	replyRaw, err := conn.ReadText()
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	var reply Envelope
	if err := json.Unmarshal(replyRaw, &reply); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("decode hello reply: %w", err)
	}
	switch reply.Type {
	case TypeServerWelcome:
		var w WelcomePayload
		if err := DecodePayload(reply, &w); err != nil {
			_ = conn.Close()
			return nil, err
		}
		c := &Client{
			conn: conn, SessionID: w.SessionID, Welcome: w,
			pending: map[string]chan Envelope{}, events: make(chan Envelope, 512), done: make(chan struct{}),
		}
		go c.readLoop()
		return c, nil
	case TypeError:
		var herr hub.HubError
		_ = DecodePayload(reply, &herr)
		_ = conn.Close()
		if herr.Code == "" {
			herr.Code = hub.CodeAuthInvalid
		}
		return nil, &herr
	default:
		_ = conn.Close()
		return nil, fmt.Errorf("unexpected hello reply type %q", reply.Type)
	}
}

func (c *Client) readLoop() {
	defer close(c.events)
	for {
		raw, err := c.conn.ReadText()
		if err != nil {
			c.mu.Lock()
			if c.readErr == nil {
				c.readErr = err
			}
			c.mu.Unlock()
			close(c.done)
			return
		}
		var env Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			continue
		}
		if env.ReplyTo != "" {
			c.mu.Lock()
			ch, ok := c.pending[env.ReplyTo]
			if ok {
				delete(c.pending, env.ReplyTo)
			}
			c.mu.Unlock()
			if ok {
				select {
				case ch <- env:
				default:
				}
				continue
			}
		}
		select {
		case c.events <- env:
		case <-c.done:
			return
		}
	}
}

func (c *Client) Close() error {
	var err error
	c.closeOnce.Do(func() {
		err = c.conn.Close()
	})
	return err
}

func (c *Client) Done() <-chan struct{} { return c.done }

func (c *Client) Events() <-chan Envelope { return c.events }

func (c *Client) Next(ctx context.Context) (Envelope, error) {
	select {
	case <-ctx.Done():
		return Envelope{}, ctx.Err()
	case <-c.done:
		return Envelope{}, errors.New("hub connection closed")
	case env, ok := <-c.events:
		if !ok {
			return Envelope{}, errors.New("hub connection closed")
		}
		return env, nil
	}
}

func (c *Client) Request(ctx context.Context, typ string, payload any) (Envelope, *hub.HubError) {
	req, err := NewEnvelope(typ, c.SessionID, "", "", payload)
	if err != nil {
		return Envelope{}, hub.NewError(hub.CodeInternal, err.Error())
	}
	ch := make(chan Envelope, 1)
	c.mu.Lock()
	c.pending[req.ID] = ch
	c.mu.Unlock()
	raw, err := MarshalEnvelope(req)
	if err != nil {
		c.mu.Lock()
		delete(c.pending, req.ID)
		c.mu.Unlock()
		return Envelope{}, hub.NewError(hub.CodeInternal, err.Error())
	}
	if err := c.conn.WriteText(raw); err != nil {
		c.mu.Lock()
		delete(c.pending, req.ID)
		c.mu.Unlock()
		return Envelope{}, hub.NewError(hub.CodeStreamUnavailable, "write request: "+err.Error())
	}
	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, req.ID)
		c.mu.Unlock()
		return Envelope{}, hub.NewError(hub.CodeStreamUnavailable, "request timeout")
	case <-c.done:
		return Envelope{}, hub.NewError(hub.CodeStreamUnavailable, "connection closed")
	case reply := <-ch:
		if reply.Type == TypeError {
			var herr hub.HubError
			_ = DecodePayload(reply, &herr)
			if herr.Code == "" {
				herr.Code = hub.CodeInternal
			}
			if herr.Status == 0 {
				herr.Status = hub.ErrorStatus(herr.Code)
			}
			return reply, &herr
		}
		return reply, nil
	}
}

func (c *Client) SubmitIntent(ctx context.Context, req hub.IntentRequest) (hub.IntentResult, *hub.HubError) {
	reply, herr := c.Request(ctx, TypeIntentSubmit, req)
	if herr != nil {
		return hub.IntentResult{}, herr
	}
	var out hub.IntentResult
	if err := DecodePayload(reply, &out); err != nil {
		return hub.IntentResult{}, hub.NewError(hub.CodeInternal, err.Error())
	}
	return out, nil
}

func (c *Client) SensoryInput(ctx context.Context, req hub.SensoryInputRequest) (hub.SensoryInputResult, *hub.HubError) {
	reply, herr := c.Request(ctx, TypeSensoryInput, req)
	if herr != nil {
		return hub.SensoryInputResult{}, herr
	}
	var out hub.SensoryInputResult
	if err := DecodePayload(reply, &out); err != nil {
		return hub.SensoryInputResult{}, hub.NewError(hub.CodeInternal, err.Error())
	}
	return out, nil
}

func (c *Client) DecideApproval(ctx context.Context, req hub.ApprovalDecisionRequest) (hub.ApprovalDecisionResult, *hub.HubError) {
	reply, herr := c.Request(ctx, TypeApprovalDecision, req)
	if herr != nil {
		return hub.ApprovalDecisionResult{}, herr
	}
	var out hub.ApprovalDecisionResult
	if err := DecodePayload(reply, &out); err != nil {
		return hub.ApprovalDecisionResult{}, hub.NewError(hub.CodeInternal, err.Error())
	}
	return out, nil
}

func (c *Client) CancelTask(ctx context.Context, taskID, reason string) (hub.CancelResult, *hub.HubError) {
	reply, herr := c.Request(ctx, TypeTaskCancel, map[string]any{"task_id": taskID, "reason": reason})
	if herr != nil {
		return hub.CancelResult{}, herr
	}
	var out hub.CancelResult
	if err := DecodePayload(reply, &out); err != nil {
		return hub.CancelResult{}, hub.NewError(hub.CodeInternal, err.Error())
	}
	return out, nil
}

func (c *Client) RequestTakeover(ctx context.Context, scope, target, reason string) (hub.TakeoverResult, *hub.HubError) {
	reply, herr := c.Request(ctx, TypeTakeoverRequest, map[string]any{"scope": scope, "target": target, "reason": reason})
	if herr != nil {
		return hub.TakeoverResult{}, herr
	}
	var out hub.TakeoverResult
	if err := DecodePayload(reply, &out); err != nil {
		return hub.TakeoverResult{}, hub.NewError(hub.CodeInternal, err.Error())
	}
	return out, nil
}

func (c *Client) ReleaseTakeover(ctx context.Context, scope, target string) (hub.TakeoverResult, *hub.HubError) {
	reply, herr := c.Request(ctx, TypeTakeoverRelease, map[string]any{"scope": scope, "target": target})
	if herr != nil {
		return hub.TakeoverResult{}, herr
	}
	var out hub.TakeoverResult
	if err := DecodePayload(reply, &out); err != nil {
		return hub.TakeoverResult{}, hub.NewError(hub.CodeInternal, err.Error())
	}
	return out, nil
}

func (c *Client) EngageEstop(ctx context.Context, scope, target, reason string) (hub.EstopResult, *hub.HubError) {
	reply, herr := c.Request(ctx, TypeEstopEngage, map[string]any{"scope": scope, "target": target, "reason": reason})
	if herr != nil {
		return hub.EstopResult{}, herr
	}
	var out hub.EstopResult
	if err := DecodePayload(reply, &out); err != nil {
		return hub.EstopResult{}, hub.NewError(hub.CodeInternal, err.Error())
	}
	return out, nil
}

func (c *Client) ReleaseEstop(ctx context.Context, scope, target string) (hub.EstopResult, *hub.HubError) {
	reply, herr := c.Request(ctx, TypeEstopRelease, map[string]any{"scope": scope, "target": target})
	if herr != nil {
		return hub.EstopResult{}, herr
	}
	var out hub.EstopResult
	if err := DecodePayload(reply, &out); err != nil {
		return hub.EstopResult{}, hub.NewError(hub.CodeInternal, err.Error())
	}
	return out, nil
}

func (c *Client) SetSubscription(ctx context.Context, topics []string, filters map[string]any) (string, *hub.HubError) {
	reply, herr := c.Request(ctx, TypeSubscriptionSet, map[string]any{"topics": topics, "filters": filters})
	if herr != nil {
		return "", herr
	}
	var out struct {
		SubscriptionID string `json:"subscription_id"`
	}
	if err := DecodePayload(reply, &out); err != nil {
		return "", hub.NewError(hub.CodeInternal, err.Error())
	}
	return out.SubscriptionID, nil
}

func (c *Client) Pull(ctx context.Context, sinceSeq int64) ([]PullEvent, int64, *hub.HubError) {
	reply, herr := c.Request(ctx, TypeSubscriptionPull, map[string]any{"since_seq": sinceSeq})
	if herr != nil {
		return nil, 0, herr
	}
	var out struct {
		Events  []PullEvent `json:"events"`
		NextSeq int64       `json:"next_seq"`
	}
	if err := DecodePayload(reply, &out); err != nil {
		return nil, 0, hub.NewError(hub.CodeInternal, err.Error())
	}
	return out.Events, out.NextSeq, nil
}
