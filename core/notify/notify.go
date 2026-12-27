package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"agentos/shared/obs"
)

const (
	EventApprovalPending  = "approval_pending"
	EventApprovalReminder = "approval_reminder"
)

type Input struct {
	ApprovalID        string
	TaskID            string
	StepID            string
	ToolName          string
	Risk              string
	SideEffect        string
	DeptID            string
	RequiredApprovals int
	ApprovedCount     int
	ExpiresAtMs       int64
	OutOfBandURL      string
}

type Notice struct {
	Event             string `json:"event"`
	ApprovalID        string `json:"approval_id"`
	TaskID            string `json:"task_id,omitempty"`
	StepID            string `json:"step_id,omitempty"`
	ToolName          string `json:"tool_name,omitempty"`
	Risk              string `json:"risk,omitempty"`
	SideEffect        string `json:"side_effect,omitempty"`
	DeptID            string `json:"dept_id,omitempty"`
	RequiredApprovals int    `json:"required_approvals"`
	ApprovedCount     int    `json:"approved_count"`
	ExpiresAtMs       int64  `json:"expires_at_ms"`
	Summary           string `json:"summary"`
	OutOfBandURL      string `json:"out_of_band_url,omitempty"`
}

type TextSender interface {
	SendText(ctx context.Context, chatID, text string) (string, error)
}

type Options struct {
	WebhookURL    string
	WebhookSecret string
	IMTargets     []string
	IMSender      TextSender
	MaxAttempts   int
	BackoffMs     int64
	TimeoutMs     int64
	QueueSize     int
	Now           func() time.Time
}

type Service struct {
	opts   Options
	client *http.Client
	now    func() time.Time

	ctx    context.Context
	cancel context.CancelFunc
	queue  chan Notice
	wg     sync.WaitGroup

	closeMu sync.Mutex
	closed  bool

	remindMu sync.Mutex
	reminded map[string]int64
}

func sanitizeField(v string, max int) string {
	v = strings.TrimSpace(v)
	if v == "" || max <= 0 {
		return ""
	}
	var b strings.Builder
	for _, r := range v {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
		if b.Len() >= max {
			break
		}
	}
	return b.String()
}

func normalizeEvent(event string) string {
	switch strings.TrimSpace(event) {
	case EventApprovalReminder:
		return EventApprovalReminder
	default:
		return EventApprovalPending
	}
}

func sanitizeOOBURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return ""
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	if !strings.HasPrefix(u.Path, "/hub/v1/oob/approval/") {
		return ""
	}
	return raw
}

func BuildSummary(n Notice) string {
	parts := []string{
		"event=" + normalizeEvent(n.Event),
		"approval_id=" + sanitizeField(n.ApprovalID, 128),
	}
	if v := sanitizeField(n.TaskID, 128); v != "" {
		parts = append(parts, "task_id="+v)
	}
	if v := sanitizeField(n.ToolName, 128); v != "" {
		parts = append(parts, "tool="+v)
	}
	if v := sanitizeField(n.Risk, 64); v != "" {
		parts = append(parts, "risk="+v)
	}
	if v := sanitizeField(n.SideEffect, 64); v != "" {
		parts = append(parts, "side_effect="+v)
	}
	parts = append(parts,
		fmt.Sprintf("required_approvals=%d", n.RequiredApprovals),
		fmt.Sprintf("approved=%d", n.ApprovedCount),
		fmt.Sprintf("expires_at_ms=%d", n.ExpiresAtMs),
	)
	if v := sanitizeField(n.DeptID, 128); v != "" {
		parts = append(parts, "dept_id="+v)
	}
	return "approval notice " + strings.Join(parts, " ")
}

func Prepare(notice Notice) Notice {
	out := Notice{
		Event:             normalizeEvent(notice.Event),
		ApprovalID:        sanitizeField(notice.ApprovalID, 128),
		TaskID:            sanitizeField(notice.TaskID, 128),
		StepID:            sanitizeField(notice.StepID, 128),
		ToolName:          sanitizeField(notice.ToolName, 128),
		Risk:              sanitizeField(notice.Risk, 64),
		SideEffect:        sanitizeField(notice.SideEffect, 64),
		DeptID:            sanitizeField(notice.DeptID, 128),
		RequiredApprovals: notice.RequiredApprovals,
		ApprovedCount:     notice.ApprovedCount,
		ExpiresAtMs:       notice.ExpiresAtMs,
		OutOfBandURL:      sanitizeOOBURL(notice.OutOfBandURL),
	}
	if out.RequiredApprovals < 0 {
		out.RequiredApprovals = 0
	}
	if out.ApprovedCount < 0 {
		out.ApprovedCount = 0
	}
	out.Summary = BuildSummary(out)
	return out
}

func BuildNotice(event string, in Input) Notice {
	return Prepare(Notice{
		Event:             event,
		ApprovalID:        in.ApprovalID,
		TaskID:            in.TaskID,
		StepID:            in.StepID,
		ToolName:          in.ToolName,
		Risk:              in.Risk,
		SideEffect:        in.SideEffect,
		DeptID:            in.DeptID,
		RequiredApprovals: in.RequiredApprovals,
		ApprovedCount:     in.ApprovedCount,
		ExpiresAtMs:       in.ExpiresAtMs,
		OutOfBandURL:      in.OutOfBandURL,
	})
}

func New(opts Options) *Service {
	if opts.MaxAttempts <= 0 {
		opts.MaxAttempts = 3
	}
	if opts.BackoffMs <= 0 {
		opts.BackoffMs = 200
	}
	if opts.TimeoutMs <= 0 {
		opts.TimeoutMs = 3000
	}
	if opts.QueueSize <= 0 {
		opts.QueueSize = 256
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{
		opts:     opts,
		client:   &http.Client{Timeout: time.Duration(opts.TimeoutMs) * time.Millisecond},
		now:      opts.Now,
		ctx:      ctx,
		cancel:   cancel,
		queue:    make(chan Notice, opts.QueueSize),
		reminded: map[string]int64{},
	}
	s.wg.Add(1)
	go s.worker()
	return s
}

func (s *Service) worker() {
	defer s.wg.Done()
	for {
		select {
		case <-s.ctx.Done():
			return
		case notice, ok := <-s.queue:
			if !ok {
				return
			}
			s.deliver(notice)
		}
	}
}

func (s *Service) Close() {
	if s == nil {
		return
	}
	s.closeMu.Lock()
	if s.closed {
		s.closeMu.Unlock()
		return
	}
	s.closed = true
	close(s.queue)
	s.closeMu.Unlock()
	s.cancel()
	s.wg.Wait()
}

func (s *Service) Notify(notice Notice) bool {
	if s == nil {
		return false
	}
	prepared := Prepare(notice)
	if prepared.ApprovalID == "" && prepared.TaskID == "" {
		return false
	}
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if s.closed {
		return false
	}
	select {
	case s.queue <- prepared:
		obs.Default().Counter("agentos.notify.enqueued", map[string]string{"event": prepared.Event}, 1)
		return true
	default:
		obs.Default().Counter("agentos.notify.dropped", map[string]string{"event": prepared.Event}, 1)
		obs.Default().Log("warn", "core.notify", "notice_dropped", map[string]any{
			"event": prepared.Event, "approval_id": prepared.ApprovalID,
		})
		return false
	}
}

func (s *Service) ReminderDue(approvalID string, expiresAtMs, nowMs, remindBeforeMs int64) bool {
	if s == nil {
		return false
	}
	approvalID = strings.TrimSpace(approvalID)
	if approvalID == "" || remindBeforeMs <= 0 || expiresAtMs <= 0 {
		return false
	}
	if nowMs > expiresAtMs || nowMs < expiresAtMs-remindBeforeMs {
		return false
	}
	s.remindMu.Lock()
	defer s.remindMu.Unlock()
	if _, ok := s.reminded[approvalID]; ok {
		return false
	}
	if len(s.reminded) >= 1024 {
		for id, exp := range s.reminded {
			if exp > 0 && nowMs > exp {
				delete(s.reminded, id)
			}
		}
	}
	s.reminded[approvalID] = expiresAtMs
	return true
}

func FormatText(n Notice) string {
	parts := []string{"[" + n.Event + "]", n.Summary}
	if n.OutOfBandURL != "" {
		parts = append(parts, n.OutOfBandURL)
	}
	return strings.Join(parts, " ")
}

func (s *Service) deliver(notice Notice) {
	if strings.TrimSpace(s.opts.WebhookURL) != "" {
		if len(s.opts.WebhookSecret) == 0 {
			obs.Default().Counter("agentos.notify.deliveries", map[string]string{"channel": "webhook", "event": notice.Event, "status": "not_signed"}, 1)
		} else if body, err := json.Marshal(notice); err == nil {
			s.deliverWebhook(notice, body)
		}
	}
	if len(s.opts.IMTargets) > 0 && s.opts.IMSender != nil {
		text := FormatText(notice)
		for _, target := range s.opts.IMTargets {
			target = strings.TrimSpace(target)
			if target == "" {
				continue
			}
			s.deliverIM(notice, target, text)
		}
	}
}

func (s *Service) sleepBackoff(attempt int) bool {
	delay := time.Duration(s.opts.BackoffMs) * time.Millisecond
	for i := 1; i < attempt; i++ {
		if delay >= 30*time.Second {
			delay = 30 * time.Second
			break
		}
		delay *= 2
	}
	if delay > 30*time.Second {
		delay = 30 * time.Second
	}
	if delay <= 0 {
		return s.ctx.Err() == nil
	}
	t := time.NewTimer(delay)
	defer t.Stop()
	select {
	case <-s.ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (s *Service) deliverWebhook(notice Notice, body []byte) {
	for attempt := 1; attempt <= s.opts.MaxAttempts; attempt++ {
		err := s.postOnce(notice, body)
		if err == nil {
			obs.Default().Counter("agentos.notify.deliveries", map[string]string{"channel": "webhook", "event": notice.Event, "status": "sent"}, 1)
			return
		}
		obs.Default().Counter("agentos.notify.deliveries", map[string]string{"channel": "webhook", "event": notice.Event, "status": "failed"}, 1)
		if attempt >= s.opts.MaxAttempts {
			obs.Default().Log("warn", "core.notify", "delivery_failed", map[string]any{
				"channel": "webhook", "event": notice.Event, "approval_id": notice.ApprovalID, "attempts": attempt,
			})
			return
		}
		if !s.sleepBackoff(attempt) {
			return
		}
	}
}

func (s *Service) postOnce(notice Notice, body []byte) error {
	ts := fmt.Sprintf("%d", s.now().UnixMilli())
	mac := hmac.New(sha256.New, []byte(s.opts.WebhookSecret))
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write(body)
	req, err := http.NewRequestWithContext(s.ctx, http.MethodPost, s.opts.WebhookURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "agentos-notify/1")
	req.Header.Set("X-AgentOS-Event", notice.Event)
	req.Header.Set("X-AgentOS-Timestamp", ts)
	req.Header.Set("X-AgentOS-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	req.Header.Set("X-AgentOS-Delivery", notice.Event+":"+notice.ApprovalID)
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook status %d", resp.StatusCode)
	}
	return nil
}

func (s *Service) deliverIM(notice Notice, target, text string) {
	for attempt := 1; attempt <= s.opts.MaxAttempts; attempt++ {
		_, err := s.opts.IMSender.SendText(s.ctx, target, text)
		if err == nil {
			obs.Default().Counter("agentos.notify.deliveries", map[string]string{"channel": "im", "event": notice.Event, "status": "sent"}, 1)
			return
		}
		obs.Default().Counter("agentos.notify.deliveries", map[string]string{"channel": "im", "event": notice.Event, "status": "failed"}, 1)
		if attempt >= s.opts.MaxAttempts {
			obs.Default().Log("warn", "core.notify", "delivery_failed", map[string]any{
				"channel": "im", "event": notice.Event, "approval_id": notice.ApprovalID, "attempts": attempt,
			})
			return
		}
		if !s.sleepBackoff(attempt) {
			return
		}
	}
}

func VerifySignature(secret []byte, timestamp string, body []byte, signature string) bool {
	if len(secret) == 0 || strings.TrimSpace(timestamp) == "" {
		return false
	}
	sig := strings.TrimSpace(signature)
	if !strings.HasPrefix(sig, "sha256=") {
		return false
	}
	want, err := hex.DecodeString(strings.TrimPrefix(sig, "sha256="))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	got := mac.Sum(nil)
	if len(got) != len(want) {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}
