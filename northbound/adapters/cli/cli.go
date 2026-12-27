package cli

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"

	"agentos/core/hub"
	"agentos/northbound"
)

type ApprovalPrompt struct {
	ApprovalID        string `json:"approval_id"`
	TaskID            string `json:"task_id"`
	ToolName          string `json:"tool_name"`
	Risk              string `json:"risk"`
	Summary           string `json:"summary"`
	Impact            string `json:"impact"`
	Rollback          string `json:"rollback"`
	ArgsDigest        string `json:"args_digest"`
	Ticket            string `json:"ticket"`
	OutOfBandURL      string `json:"out_of_band_url,omitempty"`
	RequiredApprovals int    `json:"required_approvals"`
	ExpiresAtMs       int64  `json:"expires_at_ms"`
}

type Confirmer interface {
	Confirm(ctx context.Context, prompt ApprovalPrompt) (decision string, comment string, err error)
}

type AutoConfirmer struct {
	Decision string
	Comment  string
}

func (a AutoConfirmer) Confirm(ctx context.Context, prompt ApprovalPrompt) (string, string, error) {
	d := a.Decision
	if d == "" {
		d = "approved"
	}
	return d, a.Comment, nil
}

type StdinConfirmer struct {
	In  io.Reader
	Out io.Writer
}

func (s StdinConfirmer) Confirm(ctx context.Context, prompt ApprovalPrompt) (string, string, error) {
	if s.Out != nil {
		_, _ = fmt.Fprintf(s.Out, "Approve %s (%s)? [y/N]: ", prompt.ApprovalID, prompt.ToolName)
	}
	r := bufio.NewReader(s.In)
	line, err := r.ReadString('\n')
	if err != nil && len(strings.TrimSpace(line)) == 0 {
		return "", "", err
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	if ans == "y" || ans == "yes" {
		return "approved", "confirmed via tty", nil
	}
	return "rejected", "rejected via tty", nil
}

type Options struct {
	BaseURL         string
	Token           string
	ClientID        string
	ClientType      string
	Locale          string
	Streaming       bool
	ApprovalUI      bool
	TLSConfig       *tls.Config
	Confirmer       Confirmer
	Out             io.Writer
	OnOutOfBandLink func(url string)
}

type RunResult struct {
	TaskID          string
	Status          string
	Summary         string
	ManifestID      string
	Error           string
	Artifacts       []map[string]any
	OutOfBandLinks  []string
	ApprovalResults []hub.ApprovalDecisionResult
}

type lineWriter struct {
	mu  sync.Mutex
	out io.Writer
}

func (l *lineWriter) Line(text string) {
	if l.out == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = io.WriteString(l.out, strings.TrimRight(text, "\n")+"\n")
}

func stateLine(data map[string]any) string {
	taskID, _ := data["task_id"].(string)
	state, _ := data["state"].(string)
	var parts []string
	if steps, ok := data["steps"].([]any); ok {
		for _, st := range steps {
			sm, _ := st.(map[string]any)
			if sm == nil {
				continue
			}
			sid, _ := sm["step_id"].(string)
			status, _ := sm["status"].(string)
			parts = append(parts, sid+"="+status)
		}
	}
	line := fmt.Sprintf("[task %s] %s", taskID, state)
	if len(parts) > 0 {
		line += " | " + strings.Join(parts, " ")
	}
	return line
}

func decodeMap(env northbound.Envelope) map[string]any {
	out := map[string]any{}
	_ = json.Unmarshal(env.Payload, &out)
	return out
}

func RunApproverOnce(ctx context.Context, opts Options) (*hub.ApprovalDecisionResult, ApprovalPrompt, error) {
	w := &lineWriter{out: opts.Out}
	streaming := opts.Streaming
	approvalUI := opts.ApprovalUI
	rich := false
	push := true
	async := true
	clientType := opts.ClientType
	if clientType == "" {
		clientType = "cli"
	}
	if opts.Confirmer == nil {
		return nil, ApprovalPrompt{}, fmt.Errorf("confirmer is required")
	}
	client, err := northbound.Dial(ctx, opts.BaseURL, northbound.ClientOptions{
		Token: opts.Token, ClientID: opts.ClientID, ClientType: clientType, Locale: opts.Locale,
		TLSConfig: opts.TLSConfig,
		Capabilities: &northbound.HelloCapabilities{
			Streaming: &streaming, ApprovalUI: &approvalUI, RichMedia: &rich, Push: &push, Async: &async,
		},
	})
	if err != nil {
		return nil, ApprovalPrompt{}, err
	}
	defer client.Close()
	for {
		env, nerr := client.Next(ctx)
		if nerr != nil {
			return nil, ApprovalPrompt{}, nerr
		}
		if env.Type != northbound.TypeApprovalRequest {
			continue
		}
		data := decodeMap(env)
		var prompt ApprovalPrompt
		raw, _ := json.Marshal(data)
		_ = json.Unmarshal(raw, &prompt)
		if prompt.OutOfBandURL == "" {
			prompt.OutOfBandURL, _ = data["approval_url"].(string)
		}
		if !opts.ApprovalUI {
			if prompt.OutOfBandURL != "" && opts.OnOutOfBandLink != nil {
				opts.OnOutOfBandLink(prompt.OutOfBandURL)
			}
			w.Line(fmt.Sprintf("[approval] %s out-of-band approval: %s", prompt.ApprovalID, prompt.OutOfBandURL))
			continue
		}
		w.Line(fmt.Sprintf("[approval] %s tool=%s risk=%s required=%d", prompt.ApprovalID, prompt.ToolName, prompt.Risk, prompt.RequiredApprovals))
		decision, comment, cerr := opts.Confirmer.Confirm(ctx, prompt)
		if cerr != nil {
			return nil, prompt, cerr
		}
		if decision != "approved" && decision != "rejected" {
			decision = "rejected"
		}
		dec, derr := client.DecideApproval(ctx, hub.ApprovalDecisionRequest{
			ApprovalID: prompt.ApprovalID, ArgsDigest: prompt.ArgsDigest, Decision: decision,
			Comment: comment, Ticket: prompt.Ticket, IdempotencyKey: prompt.ApprovalID + ":" + client.Welcome.Identity.Subject,
		})
		if derr != nil {
			return nil, prompt, derr
		}
		w.Line(fmt.Sprintf("[approval] %s decision=%s final=%v status=%s", prompt.ApprovalID, decision, dec.Final, dec.Status))
		return &dec, prompt, nil
	}
}

func RunIntent(ctx context.Context, opts Options, text, idemKey string, hint *hub.TaskHint) (*RunResult, error) {
	w := &lineWriter{out: opts.Out}
	streaming := opts.Streaming
	approvalUI := opts.ApprovalUI
	rich := false
	push := true
	async := true
	clientType := opts.ClientType
	if clientType == "" {
		clientType = "cli"
	}
	client, err := northbound.Dial(ctx, opts.BaseURL, northbound.ClientOptions{
		Token: opts.Token, ClientID: opts.ClientID, ClientType: clientType, Locale: opts.Locale,
		TLSConfig: opts.TLSConfig,
		Capabilities: &northbound.HelloCapabilities{
			Streaming: &streaming, ApprovalUI: &approvalUI, RichMedia: &rich, Push: &push, Async: &async,
		},
	})
	if err != nil {
		return nil, err
	}
	defer client.Close()
	if idemKey == "" {
		idemKey = "cli-" + text
		if len(idemKey) > 64 {
			idemKey = idemKey[:64]
		}
	}
	res, herr := client.SubmitIntent(ctx, hub.IntentRequest{Text: text, IdempotencyKey: idemKey, TaskHint: hint})
	if herr != nil {
		return nil, herr
	}
	w.Line(fmt.Sprintf("[accepted] task=%s status=%s", res.TaskID, res.Status))
	result := &RunResult{TaskID: res.TaskID, Status: res.Status}
	for {
		env, nerr := client.Next(ctx)
		if nerr != nil {
			return nil, nerr
		}
		switch env.Type {
		case northbound.TypeTaskProgress:
			data := decodeMap(env)
			if tid, _ := data["task_id"].(string); res.TaskID == "" || tid == res.TaskID {
				w.Line(stateLine(data))
			}
		case northbound.TypeTaskTerminal:
			data := decodeMap(env)
			tid, _ := data["task_id"].(string)
			if res.TaskID != "" && tid != res.TaskID {
				continue
			}
			w.Line(stateLine(data))
			result.TaskID = tid
			result.Status, _ = data["status"].(string)
			result.Summary, _ = data["summary"].(string)
			result.ManifestID, _ = data["manifest_id"].(string)
			result.Error, _ = data["reason"].(string)
			if arts, ok := data["artifacts"].([]any); ok {
				for _, a := range arts {
					if am, ok := a.(map[string]any); ok {
						result.Artifacts = append(result.Artifacts, am)
					}
				}
			}
			w.Line(fmt.Sprintf("[terminal] task=%s status=%s manifest=%s", result.TaskID, result.Status, result.ManifestID))
			return result, nil
		case northbound.TypeApprovalRequest:
			data := decodeMap(env)
			var prompt ApprovalPrompt
			raw, _ := json.Marshal(data)
			_ = json.Unmarshal(raw, &prompt)
			if prompt.OutOfBandURL == "" {
				prompt.OutOfBandURL, _ = data["approval_url"].(string)
			}
			if !opts.ApprovalUI || opts.Confirmer == nil {
				if prompt.OutOfBandURL != "" {
					result.OutOfBandLinks = append(result.OutOfBandLinks, prompt.OutOfBandURL)
					w.Line(fmt.Sprintf("[approval] %s requires out-of-band approval: %s", prompt.ApprovalID, prompt.OutOfBandURL))
					if opts.OnOutOfBandLink != nil {
						opts.OnOutOfBandLink(prompt.OutOfBandURL)
					}
				} else {
					w.Line(fmt.Sprintf("[approval] %s pending but approval UI is unavailable", prompt.ApprovalID))
				}
				continue
			}
			w.Line(fmt.Sprintf("[approval] %s tool=%s risk=%s required=%d", prompt.ApprovalID, prompt.ToolName, prompt.Risk, prompt.RequiredApprovals))
			if prompt.Summary != "" {
				w.Line("  summary: " + prompt.Summary)
			}
			if prompt.Impact != "" {
				w.Line("  impact: " + prompt.Impact)
			}
			if prompt.Rollback != "" {
				w.Line("  rollback: " + prompt.Rollback)
			}
			if prompt.ArgsDigest != "" {
				w.Line("  args_digest: " + prompt.ArgsDigest)
			}
			decision, comment, cerr := opts.Confirmer.Confirm(ctx, prompt)
			if cerr != nil {
				return nil, cerr
			}
			if decision != "approved" && decision != "rejected" {
				decision = "rejected"
			}
			dec, derr := client.DecideApproval(ctx, hub.ApprovalDecisionRequest{
				ApprovalID: prompt.ApprovalID, ArgsDigest: prompt.ArgsDigest, Decision: decision,
				Comment: comment, Ticket: prompt.Ticket, IdempotencyKey: prompt.ApprovalID + ":" + client.Welcome.Identity.Subject,
			})
			if derr != nil {
				w.Line(fmt.Sprintf("[approval] rejected by server: %s %s", derr.Code, derr.Message))
				return nil, derr
			}
			result.ApprovalResults = append(result.ApprovalResults, dec)
			w.Line(fmt.Sprintf("[approval] %s decision=%s final=%v status=%s", prompt.ApprovalID, decision, dec.Final, dec.Status))
		case northbound.TypeNoticeProactive:
			data := decodeMap(env)
			title, _ := data["title"].(string)
			body, _ := data["body"].(string)
			if title != "" {
				w.Line("[notice] " + title + " " + body)
			}
		}
	}
}
