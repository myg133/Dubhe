package im

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"agentos/core/hub"
	"agentos/northbound"
)

type CardAction struct {
	Label      string `json:"label"`
	Kind       string `json:"kind"`
	ApprovalID string `json:"approval_id"`
	ArgsDigest string `json:"args_digest"`
	Ticket     string `json:"ticket"`
}

type Card struct {
	Title   string       `json:"title"`
	Body    string       `json:"body"`
	Actions []CardAction `json:"actions"`
	Footer  string       `json:"footer,omitempty"`
}

type Outbound interface {
	SendText(ctx context.Context, chatID, text string) (string, error)
	EditText(ctx context.Context, chatID, msgID, text string) error
	SendCard(ctx context.Context, chatID string, card Card) (string, error)
	EditCardResult(ctx context.Context, chatID, msgID, text string) error
}

type WebhookEvent struct {
	Type           string        `json:"type"`
	ChatID         string        `json:"chat_id"`
	User           string        `json:"user,omitempty"`
	IdPToken       string        `json:"idp_token"`
	Text           string        `json:"text,omitempty"`
	IdempotencyKey string        `json:"idempotency_key,omitempty"`
	TaskHint       *hub.TaskHint `json:"task_hint,omitempty"`
	ApprovalID     string        `json:"approval_id,omitempty"`
	ArgsDigest     string        `json:"args_digest,omitempty"`
	Ticket         string        `json:"ticket,omitempty"`
	Decision       string        `json:"decision,omitempty"`
	Comment        string        `json:"comment,omitempty"`
}

type chatState struct {
	chatID   string
	client   *northbound.Client
	cardMsgs map[string]string
	progMsgs map[string]string
	progText map[string]string
	notices  map[string]bool
	closed   bool
}

type Bridge struct {
	HubURL     string
	Out        Outbound
	TLSConfig  *tls.Config
	ChunkLimit int
	Now        func() time.Time

	mu    sync.Mutex
	chats map[string]*chatState
}

func NewBridge(hubURL string, out Outbound) *Bridge {
	return &Bridge{HubURL: hubURL, Out: out, ChunkLimit: 160, Now: time.Now, chats: map[string]*chatState{}}
}

func (b *Bridge) chunkLimit() int {
	if b.ChunkLimit <= 0 {
		return 160
	}
	return b.ChunkLimit
}

func (b *Bridge) clock() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

func Segments(text string, limit int) []string {
	if limit <= 0 || len(text) <= limit {
		return []string{text}
	}
	lines := strings.Split(text, "\n")
	out := []string{}
	cur := ""
	for _, line := range lines {
		if cur == "" {
			cur = line
			continue
		}
		if len(cur)+1+len(line) > limit {
			out = append(out, cur)
			cur = line
			continue
		}
		cur += "\n" + line
	}
	if cur != "" {
		out = append(out, cur)
	}
	if len(out) == 0 {
		out = []string{text}
	}
	return out
}

func (b *Bridge) ensureChat(ctx context.Context, ev WebhookEvent) (*chatState, *hub.HubError) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if st, ok := b.chats[ev.ChatID]; ok && st.client != nil && !st.closed {
		return st, nil
	}
	if strings.TrimSpace(ev.IdPToken) == "" {
		return nil, hub.NewError(hub.CodeAuthInvalid, "idp_token is required in IM webhook")
	}
	user := ev.User
	if user == "" {
		user = ev.ChatID
	}
	streaming := false
	approvalUI := true
	rich := false
	push := true
	async := true
	client, err := northbound.Dial(ctx, b.HubURL, northbound.ClientOptions{
		Token: ev.IdPToken, ClientID: "im-" + user, ClientType: "im", TLSConfig: b.TLSConfig,
		Capabilities: &northbound.HelloCapabilities{
			Streaming: &streaming, ApprovalUI: &approvalUI, RichMedia: &rich, Push: &push, Async: &async,
		},
	})
	if err != nil {
		if herr, ok := err.(*hub.HubError); ok {
			return nil, herr
		}
		return nil, hub.NewError(hub.CodeAuthInvalid, err.Error())
	}
	st := &chatState{
		chatID: ev.ChatID, client: client, cardMsgs: map[string]string{},
		progMsgs: map[string]string{}, progText: map[string]string{}, notices: map[string]bool{},
	}
	b.chats[ev.ChatID] = st
	go b.listen(st)
	return st, nil
}

func formatProgress(data map[string]any) string {
	taskID, _ := data["task_id"].(string)
	state, _ := data["state"].(string)
	var sb strings.Builder
	sb.WriteString("Task " + taskID + " [" + state + "]")
	if reason, _ := data["reason"].(string); reason != "" {
		sb.WriteString("\nreason: " + reason)
	}
	if steps, ok := data["steps"].([]any); ok {
		for _, s := range steps {
			sm, _ := s.(map[string]any)
			if sm == nil {
				continue
			}
			stepID, _ := sm["step_id"].(string)
			tool, _ := sm["tool_name"].(string)
			status, _ := sm["status"].(string)
			summary, _ := sm["summary"].(string)
			line := fmt.Sprintf("- %s %s: %s", stepID, tool, status)
			if summary != "" {
				line += " (" + summary + ")"
			}
			sb.WriteString("\n" + line)
		}
	}
	return sb.String()
}

func formatTerminal(data map[string]any) string {
	taskID, _ := data["task_id"].(string)
	status, _ := data["status"].(string)
	var sb strings.Builder
	sb.WriteString("Task " + taskID + " terminal: " + status)
	if summary, _ := data["summary"].(string); summary != "" {
		sb.WriteString("\n" + summary)
	}
	if reason, _ := data["reason"].(string); reason != "" {
		sb.WriteString("\nreason: " + reason)
	}
	if mid, _ := data["manifest_id"].(string); mid != "" {
		sb.WriteString("\nmanifest: " + mid)
	}
	if artifacts, ok := data["artifacts"].([]any); ok {
		for _, art := range artifacts {
			am, _ := art.(map[string]any)
			if am == nil {
				continue
			}
			name, _ := am["name"].(string)
			ref, _ := am["ref"].(string)
			if ref != "" {
				sb.WriteString("\nartifact " + name + ": " + ref)
			}
		}
	}
	return sb.String()
}

func (b *Bridge) listen(st *chatState) {
	ctx := context.Background()
	for {
		env, err := st.client.Next(ctx)
		if err != nil {
			b.mu.Lock()
			st.closed = true
			b.mu.Unlock()
			return
		}
		switch env.Type {
		case northbound.TypeTaskProgress, northbound.TypeTaskTerminal:
			var data map[string]any
			if err := json.Unmarshal(env.Payload, &data); err != nil {
				continue
			}
			text := formatProgress(data)
			if env.Type == northbound.TypeTaskTerminal {
				text = formatTerminal(data)
			}
			taskID, _ := data["task_id"].(string)
			b.mu.Lock()
			msgID := st.progMsgs[taskID]
			b.mu.Unlock()
			if msgID == "" {
				parts := Segments(text, b.chunkLimit())
				id, serr := b.Out.SendText(ctx, st.chatID, parts[0])
				if serr == nil && id != "" {
					b.mu.Lock()
					st.progMsgs[taskID] = id
					st.progText[taskID] = parts[0]
					b.mu.Unlock()
				}
				for _, extra := range parts[1:] {
					_, _ = b.Out.SendText(ctx, st.chatID, extra)
				}
			} else {
				b.mu.Lock()
				prev := st.progText[taskID]
				b.mu.Unlock()
				if prev != text {
					parts := Segments(text, b.chunkLimit())
					if len(parts) == 1 {
						_ = b.Out.EditText(ctx, st.chatID, msgID, parts[0])
						b.mu.Lock()
						st.progText[taskID] = parts[0]
						b.mu.Unlock()
					} else {
						_ = b.Out.EditText(ctx, st.chatID, msgID, parts[0])
						for _, extra := range parts[1:] {
							_, _ = b.Out.SendText(ctx, st.chatID, extra)
						}
						b.mu.Lock()
						st.progText[taskID] = text
						b.mu.Unlock()
					}
				}
			}
		case northbound.TypeApprovalRequest:
			var data map[string]any
			if err := json.Unmarshal(env.Payload, &data); err != nil {
				continue
			}
			approvalID, _ := data["approval_id"].(string)
			argsDigest, _ := data["args_digest"].(string)
			ticket, _ := data["ticket"].(string)
			summary, _ := data["summary"].(string)
			impact, _ := data["impact"].(string)
			rollback, _ := data["rollback"].(string)
			risk, _ := data["risk"].(string)
			body := summary + "\nrisk=" + risk + "\nimpact=" + impact + "\nrollback=" + rollback
			if ms := data["expires_at_ms"]; ms != nil {
				body += fmt.Sprintf("\nexpires_at_ms=%v", ms)
			}
			card := Card{
				Title: "Approval required: " + approvalID,
				Body:  body,
				Actions: []CardAction{
					{Label: "Approve", Kind: "approve", ApprovalID: approvalID, ArgsDigest: argsDigest, Ticket: ticket},
					{Label: "Reject", Kind: "reject", ApprovalID: approvalID, ArgsDigest: argsDigest, Ticket: ticket},
				},
				Footer: "回复卡片按钮或带外链接完成审批（args_digest 已绑定）",
			}
			msgID, serr := b.Out.SendCard(ctx, st.chatID, card)
			if serr == nil && msgID != "" {
				b.mu.Lock()
				st.cardMsgs[approvalID] = msgID
				b.mu.Unlock()
			} else if serr != nil {
				if link, _ := data["out_of_band_url"].(string); link != "" {
					_, _ = b.Out.SendText(ctx, st.chatID, "Approval required: "+approvalID+"\n"+link)
				}
			}
		case northbound.TypeNoticeProactive:
			var data map[string]any
			_ = json.Unmarshal(env.Payload, &data)
			nid, _ := data["notice_id"].(string)
			b.mu.Lock()
			seen := st.notices[nid]
			st.notices[nid] = true
			b.mu.Unlock()
			if seen || nid == "" {
				continue
			}
			title, _ := data["title"].(string)
			body, _ := data["body"].(string)
			_, _ = b.Out.SendText(ctx, st.chatID, title+"\n"+body)
		}
	}
}

func (b *Bridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		b.writeErr(w, hub.NewError(hub.CodeNotFound, "im webhook requires POST"))
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	_ = r.Body.Close()
	if err != nil {
		b.writeErr(w, hub.NewError(hub.CodeUnsupportedType, "read webhook body: "+err.Error()))
		return
	}
	var ev WebhookEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		b.writeErr(w, hub.NewError(hub.CodeUnsupportedType, "invalid webhook JSON: "+err.Error()))
		return
	}
	if strings.TrimSpace(ev.ChatID) == "" {
		b.writeErr(w, hub.NewError(hub.CodeUnsupportedType, "chat_id is required"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	st, herr := b.ensureChat(ctx, ev)
	if herr != nil {
		b.writeErr(w, herr)
		return
	}
	switch ev.Type {
	case "connect", "ping":
		b.writeOK(w, http.StatusOK, map[string]any{"ok": true, "session_id": st.client.SessionID})
	case "intent":
		key := ev.IdempotencyKey
		if key == "" {
			key = "im-" + uuid.NewString()[:12]
		}
		res, herr := st.client.SubmitIntent(ctx, hub.IntentRequest{
			Text: ev.Text, IdempotencyKey: key, TaskHint: ev.TaskHint,
		})
		if herr != nil {
			b.writeErr(w, herr)
			return
		}
		b.writeOK(w, http.StatusOK, map[string]any{"ok": true, "task_id": res.TaskID, "status": res.Status})
	case "approval_decision":
		if ev.Decision == "" {
			if strings.EqualFold(ev.Type, "reject") {
				ev.Decision = "rejected"
			}
		}
		if ev.Decision == "" {
			ev.Decision = "approved"
		}
		key := ev.IdempotencyKey
		if key == "" {
			key = ev.ApprovalID + ":" + st.client.Welcome.Identity.Subject
		}
		res, herr := st.client.DecideApproval(ctx, hub.ApprovalDecisionRequest{
			ApprovalID: ev.ApprovalID, ArgsDigest: ev.ArgsDigest, Decision: ev.Decision,
			Comment: ev.Comment, Ticket: ev.Ticket, IdempotencyKey: key,
		})
		if herr != nil {
			b.writeErr(w, herr)
			return
		}
		b.mu.Lock()
		msgID := st.cardMsgs[ev.ApprovalID]
		b.mu.Unlock()
		if msgID != "" {
			text := fmt.Sprintf("Approval %s: %s (final=%v)", ev.ApprovalID, res.Status, res.Final)
			_ = b.Out.EditCardResult(ctx, st.chatID, msgID, text)
		}
		b.writeOK(w, http.StatusOK, map[string]any{"ok": true, "result": res})
	default:
		b.writeErr(w, hub.NewError(hub.CodeUnsupportedType, "unknown im webhook type "+ev.Type))
	}
}

type discardOutbound struct{}

func (d *discardOutbound) SendText(ctx context.Context, chatID, text string) (string, error) {
	return "", nil
}

func (d *discardOutbound) EditText(ctx context.Context, chatID, msgID, text string) error {
	return nil
}

func (d *discardOutbound) SendCard(ctx context.Context, chatID string, card Card) (string, error) {
	return "", nil
}

func (d *discardOutbound) EditCardResult(ctx context.Context, chatID, msgID, text string) error {
	return nil
}

func DiscardOutbound() Outbound { return &discardOutbound{} }

func (b *Bridge) writeOK(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (b *Bridge) writeErr(w http.ResponseWriter, herr *hub.HubError) {
	status := herr.Status
	if status == 0 {
		status = hub.ErrorStatus(herr.Code)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	corr := w.Header().Get("X-Correlation-Id")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": herr.Code, "code": herr.Code, "message": herr.Message,
		"http_status": status, "retryable": herr.Retryable, "correlation_id": corr,
	})
}

func (b *Bridge) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, st := range b.chats {
		if st.client != nil {
			_ = st.client.Close()
		}
		st.closed = true
	}
}
