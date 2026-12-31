package scaffold

const uiDesktopInputGo = `package anchor

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	DesktopSessionPolicyVersion    = "desktop-session.v1"
	DesktopSessionDefaultMaxSteps  = 8
	DesktopSessionHardMaxSteps     = 30
	DesktopSessionDefaultTTLMs     = 300000
	DesktopSessionMinTTLMs         = 1000
	DesktopSessionMaxTTLMs         = 600000
	DesktopSessionMaxClockSkewMs   = 300000
	DesktopSessionDefaultMaxChars  = 4000
	DesktopSessionHardMaxChars     = 4000
	DesktopLocalConfirmDefaultTTL  = 60000
	DesktopLocalConfirmMinTTL      = 1000
	DesktopLocalConfirmMaxTTL      = 600000
	DesktopSessionStateVersion     = "desktop-session-state.v1"
	DesktopMaxTypeTextRunes        = 2000
	DesktopMaxDragDurationMs       = 2000
	DesktopDefaultDragDurationMs   = 200
	DesktopMaxScrollDelta          = 10
	DesktopMaxKeyCombo             = 4
	DesktopDragPathSamples         = 16
)

type DesktopInputConfig struct {
	Enabled bool {{BT}}json:"enabled"{{BT}}
}

type DesktopSessionApprovalConfig struct {
	Enabled       bool     {{BT}}json:"enabled"{{BT}}
	CorePublicKey string   {{BT}}json:"core_public_key"{{BT}}
	MaxSteps      int      {{BT}}json:"max_steps"{{BT}}
	TTLMs         int64    {{BT}}json:"ttl_ms"{{BT}}
	MaxChars      int      {{BT}}json:"max_chars"{{BT}}
	AllowedTools  []string {{BT}}json:"allowed_tools"{{BT}}
	StateFile     string   {{BT}}json:"state_file"{{BT}}
}

type DesktopLocalConfirmConfig struct {
	Enabled    bool     {{BT}}json:"enabled"{{BT}}
	Tools      []string {{BT}}json:"tools"{{BT}}
	ConfirmDir string   {{BT}}json:"confirm_dir"{{BT}}
	TTLMs      int64    {{BT}}json:"ttl_ms"{{BT}}
}

type DesktopInputResult struct {
	Tool               string   {{BT}}json:"tool"{{BT}}
	Action             string   {{BT}}json:"action"{{BT}}
	WindowID           string   {{BT}}json:"window_id"{{BT}}
	PID                int      {{BT}}json:"pid"{{BT}}
	OwnerID            string   {{BT}}json:"owner_id"{{BT}}
	ExeSHA256          string   {{BT}}json:"exe_sha256"{{BT}}
	ProcessStartTimeMs int64    {{BT}}json:"process_start_time_ms"{{BT}}
	SnapshotDigest     string   {{BT}}json:"snapshot_digest"{{BT}}
	SessionRef         string   {{BT}}json:"session_ref,omitempty"{{BT}}
	ApprovalRef        string   {{BT}}json:"approval_ref,omitempty"{{BT}}
	StepsUsed          int      {{BT}}json:"steps_used"{{BT}}
	StepsMax           int      {{BT}}json:"steps_max"{{BT}}
	CharsUsed          int      {{BT}}json:"chars_used,omitempty"{{BT}}
	CharsMax           int      {{BT}}json:"chars_max,omitempty"{{BT}}
	X                  int      {{BT}}json:"x,omitempty"{{BT}}
	Y                  int      {{BT}}json:"y,omitempty"{{BT}}
	X2                 int      {{BT}}json:"x2,omitempty"{{BT}}
	Y2                 int      {{BT}}json:"y2,omitempty"{{BT}}
	ScreenX            int      {{BT}}json:"screen_x,omitempty"{{BT}}
	ScreenY            int      {{BT}}json:"screen_y,omitempty"{{BT}}
	EndScreenX         int      {{BT}}json:"end_screen_x,omitempty"{{BT}}
	EndScreenY         int      {{BT}}json:"end_screen_y,omitempty"{{BT}}
	Button             string   {{BT}}json:"button,omitempty"{{BT}}
	Count              int      {{BT}}json:"count,omitempty"{{BT}}
	DurationMs         int      {{BT}}json:"duration_ms,omitempty"{{BT}}
	DeltaX             int      {{BT}}json:"delta_x,omitempty"{{BT}}
	DeltaY             int      {{BT}}json:"delta_y,omitempty"{{BT}}
	Keys               []string {{BT}}json:"keys,omitempty"{{BT}}
	TextLen            int      {{BT}}json:"text_len,omitempty"{{BT}}
	TextSHA256         string   {{BT}}json:"text_sha256,omitempty"{{BT}}
}

type DesktopWindowScope struct {
	WindowID           string {{BT}}json:"window_id"{{BT}}
	PID                int    {{BT}}json:"pid"{{BT}}
	ProcessStartTimeMs int64  {{BT}}json:"process_start_time_ms"{{BT}}
	SnapshotDigest     string {{BT}}json:"snapshot_digest"{{BT}}
}

type DesktopSessionGrant struct {
	SessionID        string               {{BT}}json:"session_id"{{BT}}
	AnchorID         string               {{BT}}json:"anchor_id"{{BT}}
	TaskID           string               {{BT}}json:"task_id,omitempty"{{BT}}
	SkillRef         string               {{BT}}json:"skill_ref,omitempty"{{BT}}
	ApprovalID       string               {{BT}}json:"approval_id"{{BT}}
	AllowedTools     []string             {{BT}}json:"allowed_tools"{{BT}}
	WindowScope      []DesktopWindowScope {{BT}}json:"window_scope,omitempty"{{BT}}
	AllowedProcesses []string             {{BT}}json:"allowed_processes,omitempty"{{BT}}
	MaxSteps         int                  {{BT}}json:"max_steps"{{BT}}
	MaxChars         int                  {{BT}}json:"max_chars"{{BT}}
	IssuedAtMs       int64                {{BT}}json:"issued_at_ms"{{BT}}
	ExpiresAtMs      int64                {{BT}}json:"expires_at_ms"{{BT}}
	Nonce            string               {{BT}}json:"nonce"{{BT}}
	PolicyVersion    string               {{BT}}json:"policy_version"{{BT}}
	Signature        string               {{BT}}json:"signature,omitempty"{{BT}}
}

type desktopSessionState struct {
	Version  string                          {{BT}}json:"version"{{BT}}
	Sessions map[string]desktopSessionRecord {{BT}}json:"sessions"{{BT}}
	Nonces   map[string]string               {{BT}}json:"nonces,omitempty"{{BT}}
}

type desktopSessionRecord struct {
	SessionID   string {{BT}}json:"session_id"{{BT}}
	ApprovalID  string {{BT}}json:"approval_id"{{BT}}
	GrantDigest string {{BT}}json:"grant_digest"{{BT}}
	StepsUsed   int    {{BT}}json:"steps_used"{{BT}}
	CharsUsed   int    {{BT}}json:"chars_used"{{BT}}
	ExpiresAtMs int64  {{BT}}json:"expires_at_ms"{{BT}}
	UpdatedAtMs int64  {{BT}}json:"updated_at_ms"{{BT}}
}

type desktopPreparedSession struct {
	grant    DesktopSessionGrant
	digest   string
	state    desktopSessionState
	record   desktopSessionRecord
	maxSteps int
	maxChars int
}

type desktopInputRequest struct {
	Tool            string
	Action          string
	WindowID        string
	SnapshotDigest  string
	RelX            int
	RelY            int
	RelX2           int
	RelY2           int
	HasPoint        bool
	HasSecondPoint  bool
	Button          string
	Count           int
	DurationMs      int
	DeltaX          int
	DeltaY          int
	Keys            []string
	Text            string
	NeedsForeground bool
	NeedsTopmost    bool
}

type desktopInputTarget struct {
	WindowID    string
	Handle      uint64
	Raw         DesktopRawWindow
	OwnerID     string
	PID         int
	RootPID     int
	RootStartMs int64
	ExeHash     string
	StartTimeMs int64
	ProcessName string
	Snapshot    string
	Chain       []DesktopProcessInfo
}

type desktopWindowFocusArgs struct {
	WindowID       string {{BT}}json:"window_id"{{BT}}
	SnapshotDigest string {{BT}}json:"snapshot_digest,omitempty"{{BT}}
}

type desktopMouseClickArgs struct {
	WindowID       string {{BT}}json:"window_id"{{BT}}
	X              int    {{BT}}json:"x"{{BT}}
	Y              int    {{BT}}json:"y"{{BT}}
	Button         string {{BT}}json:"button,omitempty"{{BT}}
	Count          int    {{BT}}json:"count,omitempty"{{BT}}
	SnapshotDigest string {{BT}}json:"snapshot_digest,omitempty"{{BT}}
}

type desktopMouseDragArgs struct {
	WindowID       string {{BT}}json:"window_id"{{BT}}
	X1             int    {{BT}}json:"x1"{{BT}}
	Y1             int    {{BT}}json:"y1"{{BT}}
	X2             int    {{BT}}json:"x2"{{BT}}
	Y2             int    {{BT}}json:"y2"{{BT}}
	Button         string {{BT}}json:"button,omitempty"{{BT}}
	DurationMs     int    {{BT}}json:"duration_ms,omitempty"{{BT}}
	SnapshotDigest string {{BT}}json:"snapshot_digest,omitempty"{{BT}}
}

type desktopMouseScrollArgs struct {
	WindowID       string {{BT}}json:"window_id"{{BT}}
	X              int    {{BT}}json:"x"{{BT}}
	Y              int    {{BT}}json:"y"{{BT}}
	DeltaX         int    {{BT}}json:"delta_x,omitempty"{{BT}}
	DeltaY         int    {{BT}}json:"delta_y,omitempty"{{BT}}
	SnapshotDigest string {{BT}}json:"snapshot_digest,omitempty"{{BT}}
}

type desktopKeyPressArgs struct {
	WindowID       string   {{BT}}json:"window_id"{{BT}}
	Keys           []string {{BT}}json:"keys"{{BT}}
	SnapshotDigest string   {{BT}}json:"snapshot_digest,omitempty"{{BT}}
}

type desktopTypeTextArgs struct {
	WindowID       string {{BT}}json:"window_id"{{BT}}
	Text           string {{BT}}json:"text"{{BT}}
	SnapshotDigest string {{BT}}json:"snapshot_digest,omitempty"{{BT}}
}

var desktopInputToolNames = []string{
	"desktop.window_focus", "desktop.mouse_click", "desktop.mouse_drag",
	"desktop.mouse_scroll", "desktop.key_press", "desktop.type_text",
}

var desktopDefaultSessionTools = []string{
	"desktop.window_focus", "desktop.mouse_click", "desktop.key_press", "desktop.type_text",
}

var desktopRefPattern = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._:-]{2,127}$")

var desktopLstat = os.Lstat

var desktopCredentialPatterns = []*regexp.Regexp{
	regexp.MustCompile("(?i)\\b(password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key)\\s*[:=]"),
	regexp.MustCompile("(?i)\\bauthorization\\s*:"),
	regexp.MustCompile("(?i)\\bbearer\\s+[A-Za-z0-9._-]{12,}"),
	regexp.MustCompile("sk-[A-Za-z0-9_-]{16,}"),
	regexp.MustCompile("AKIA[0-9A-Z]{16}"),
	regexp.MustCompile("ghp_[A-Za-z0-9]{20,}"),
	regexp.MustCompile("-----BEGIN [A-Z ]*PRIVATE KEY-----"),
}

func desktopToolAllowed(tool string) bool {
	for _, name := range desktopInputToolNames {
		if name == tool {
			return true
		}
	}
	return false
}

func desktopNormalizeToolList(in []string, def []string) ([]string, error) {
	if len(in) == 0 {
		return append([]string(nil), def...), nil
	}
	if len(in) > len(desktopInputToolNames) {
		return nil, errors.New("desktop: tool list exceeds input tool count")
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		name := strings.TrimSpace(raw)
		if !desktopToolAllowed(name) {
			return nil, errors.New("desktop: unknown input tool " + name)
		}
		if seen[name] {
			return nil, errors.New("desktop: duplicate input tool " + name)
		}
		seen[name] = true
		out = append(out, name)
	}
	return out, nil
}

func desktopNormalizeInput(in DesktopInputConfig, sess DesktopSessionApprovalConfig, lc DesktopLocalConfirmConfig) (DesktopInputConfig, DesktopSessionApprovalConfig, DesktopLocalConfirmConfig, error) {
	if !in.Enabled {
		return in, DesktopSessionApprovalConfig{}, DesktopLocalConfirmConfig{}, nil
	}
	if !sess.Enabled {
		return DesktopInputConfig{}, DesktopSessionApprovalConfig{}, DesktopLocalConfirmConfig{}, errors.New("desktop: session_approval.enabled is required when input.enabled is true")
	}
	sess.CorePublicKey = strings.TrimSpace(sess.CorePublicKey)
	if _, err := desktopParseCorePublicKey(sess.CorePublicKey); err != nil {
		return DesktopInputConfig{}, DesktopSessionApprovalConfig{}, DesktopLocalConfirmConfig{}, err
	}
	if sess.MaxSteps == 0 {
		sess.MaxSteps = DesktopSessionDefaultMaxSteps
	}
	if sess.MaxSteps < 1 || sess.MaxSteps > DesktopSessionHardMaxSteps {
		return DesktopInputConfig{}, DesktopSessionApprovalConfig{}, DesktopLocalConfirmConfig{}, errors.New("desktop: session_approval.max_steps out of range")
	}
	if sess.TTLMs == 0 {
		sess.TTLMs = DesktopSessionDefaultTTLMs
	}
	if sess.TTLMs < DesktopSessionMinTTLMs || sess.TTLMs > DesktopSessionMaxTTLMs {
		return DesktopInputConfig{}, DesktopSessionApprovalConfig{}, DesktopLocalConfirmConfig{}, errors.New("desktop: session_approval.ttl_ms out of range")
	}
	if sess.MaxChars == 0 {
		sess.MaxChars = DesktopSessionDefaultMaxChars
	}
	if sess.MaxChars < 1 || sess.MaxChars > DesktopSessionHardMaxChars {
		return DesktopInputConfig{}, DesktopSessionApprovalConfig{}, DesktopLocalConfirmConfig{}, errors.New("desktop: session_approval.max_chars out of range")
	}
	tools, err := desktopNormalizeToolList(sess.AllowedTools, desktopDefaultSessionTools)
	if err != nil {
		return DesktopInputConfig{}, DesktopSessionApprovalConfig{}, DesktopLocalConfirmConfig{}, err
	}
	sess.AllowedTools = tools
	if strings.TrimSpace(sess.StateFile) == "" {
		return DesktopInputConfig{}, DesktopSessionApprovalConfig{}, DesktopLocalConfirmConfig{}, errors.New("desktop: session_approval.state_file is required")
	}
	sess.StateFile = filepath.Clean(sess.StateFile)
	if lc.Enabled {
		if strings.TrimSpace(lc.ConfirmDir) == "" {
			return DesktopInputConfig{}, DesktopSessionApprovalConfig{}, DesktopLocalConfirmConfig{}, errors.New("desktop: local_confirm.confirm_dir is required")
		}
		ltools, lerr := desktopNormalizeToolList(lc.Tools, desktopInputToolNames)
		if lerr != nil {
			return DesktopInputConfig{}, DesktopSessionApprovalConfig{}, DesktopLocalConfirmConfig{}, lerr
		}
		lc.Tools = ltools
		if lc.TTLMs == 0 {
			lc.TTLMs = DesktopLocalConfirmDefaultTTL
		}
		if lc.TTLMs < DesktopLocalConfirmMinTTL || lc.TTLMs > DesktopLocalConfirmMaxTTL {
			return DesktopInputConfig{}, DesktopSessionApprovalConfig{}, DesktopLocalConfirmConfig{}, errors.New("desktop: local_confirm.ttl_ms out of range")
		}
		lc.ConfirmDir = filepath.Clean(lc.ConfirmDir)
	} else {
		lc = DesktopLocalConfirmConfig{}
	}
	return in, sess, lc, nil
}

func desktopParseCorePublicKey(raw string) (ed25519.PublicKey, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("desktop: session_approval.core_public_key is required")
	}
	decoded, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(trimmed)
	}
	if err != nil || len(decoded) != ed25519.PublicKeySize {
		return nil, errors.New("desktop: session_approval.core_public_key must be base64 encoded ed25519 public key")
	}
	return ed25519.PublicKey(decoded), nil
}

func desktopValidateSnapshotDigest(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	norm := strings.ToLower(strings.TrimSpace(s))
	if !desktopHashPattern.MatchString(norm) {
		return "", desktopErr(DesktopReasonInvalidParams, "snapshot_digest must be sha256:<64 hex>")
	}
	return norm, nil
}

func desktopValidateInputText(text string) error {
	if text == "" {
		return errors.New("text is required")
	}
	if !utf8.ValidString(text) {
		return errors.New("text is not valid UTF-8")
	}
	if utf8.RuneCountInString(text) > DesktopMaxTypeTextRunes {
		return errors.New("text exceeds length limit")
	}
	for _, r := range text {
		if r == '\n' || r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f || unicode.Is(unicode.Cf, r) {
			return errors.New("text contains forbidden control or format characters")
		}
	}
	for _, re := range desktopCredentialPatterns {
		if re.MatchString(text) {
			return errors.New("text rejected by credential pattern guard")
		}
	}
	return nil
}

func desktopNormalizeKeyName(k string) (string, bool) {
	t := strings.ToLower(strings.TrimSpace(k))
	switch t {
	case "ctrl", "control":
		return "ctrl", true
	case "alt":
		return "alt", true
	case "shift":
		return "shift", true
	case "enter", "return":
		return "enter", true
	case "esc", "escape":
		return "escape", true
	case "tab", "backspace", "delete", "del", "insert", "ins", "home", "end", "pageup", "pagedown", "space", "up", "down", "left", "right":
		if t == "del" {
			return "delete", true
		}
		if t == "ins" {
			return "insert", true
		}
		return t, true
	}
	if len(t) == 1 {
		if (t[0] >= 'a' && t[0] <= 'z') || (t[0] >= '0' && t[0] <= '9') {
			return t, true
		}
		return "", false
	}
	if len(t) >= 2 && t[0] == 'f' {
		n := 0
		for _, c := range t[1:] {
			if c < '0' || c > '9' {
				return "", false
			}
			n = n*10 + int(c-'0')
		}
		if n >= 1 && n <= 12 {
			return t, true
		}
	}
	return "", false
}

func desktopValidateKeys(keys []string) ([]string, error) {
	if len(keys) == 0 || len(keys) > DesktopMaxKeyCombo {
		return nil, desktopErr(DesktopReasonInvalidParams, "keys must contain 1..4 entries")
	}
	mods := map[string]bool{}
	mainKey := ""
	for _, raw := range keys {
		if len(raw) > 16 {
			return nil, desktopErr(DesktopReasonKeyNotAllowed, "key name too long")
		}
		norm, ok := desktopNormalizeKeyName(raw)
		if !ok {
			return nil, desktopErr(DesktopReasonKeyNotAllowed, "key name not allowed")
		}
		if norm == "ctrl" || norm == "alt" || norm == "shift" {
			mods[norm] = true
			continue
		}
		if mainKey != "" {
			return nil, desktopErr(DesktopReasonKeyNotAllowed, "only one non-modifier key is allowed")
		}
		mainKey = norm
	}
	if mainKey == "" {
		return nil, desktopErr(DesktopReasonKeyNotAllowed, "missing non-modifier key")
	}
	if mods["ctrl"] && mods["alt"] && mainKey == "delete" {
		return nil, desktopErr(DesktopReasonKeyNotAllowed, "secure attention combination forbidden")
	}
	if mods["ctrl"] && mods["shift"] && mainKey == "escape" {
		return nil, desktopErr(DesktopReasonKeyNotAllowed, "task manager combination forbidden")
	}
	if mods["alt"] && mainKey == "f4" {
		return nil, desktopErr(DesktopReasonKeyNotAllowed, "close window combination forbidden")
	}
	if mods["ctrl"] && mods["alt"] && mainKey == "end" {
		return nil, desktopErr(DesktopReasonKeyNotAllowed, "secure attention combination forbidden")
	}
	out := make([]string, 0, len(mods)+1)
	for _, mod := range []string{"ctrl", "alt", "shift"} {
		if mods[mod] {
			out = append(out, mod)
		}
	}
	out = append(out, mainKey)
	return out, nil
}

func desktopNormalizeButton(button string) (string, error) {
	if button == "" {
		return "left", nil
	}
	switch button {
	case "left", "right", "middle":
		return button, nil
	default:
		return "", desktopErr(DesktopReasonInvalidParams, "button must be left, right or middle")
	}
}

func desktopRequireArgs(raw map[string]any, keys ...string) error {
	for _, key := range keys {
		if raw == nil {
			return desktopErr(DesktopReasonInvalidParams, "missing required argument "+key)
		}
		if _, ok := raw[key]; !ok {
			return desktopErr(DesktopReasonInvalidParams, "missing required argument "+key)
		}
	}
	return nil
}

func desktopParseWindowFocusInput(raw map[string]any) (*desktopInputRequest, error) {
	if err := desktopRequireArgs(raw, "window_id"); err != nil {
		return nil, err
	}
	var a desktopWindowFocusArgs
	if err := desktopDecodeStrictArgs(raw, &a); err != nil {
		return nil, err
	}
	if _, err := DesktopParseWindowID(a.WindowID); err != nil {
		return nil, desktopErr(DesktopReasonInvalidParams, err.Error())
	}
	snap, err := desktopValidateSnapshotDigest(a.SnapshotDigest)
	if err != nil {
		return nil, err
	}
	return &desktopInputRequest{Action: "focus", WindowID: a.WindowID, SnapshotDigest: snap}, nil
}

func desktopParseMouseClickInput(raw map[string]any) (*desktopInputRequest, error) {
	if err := desktopRequireArgs(raw, "window_id", "x", "y"); err != nil {
		return nil, err
	}
	var a desktopMouseClickArgs
	if err := desktopDecodeStrictArgs(raw, &a); err != nil {
		return nil, err
	}
	if _, err := DesktopParseWindowID(a.WindowID); err != nil {
		return nil, desktopErr(DesktopReasonInvalidParams, err.Error())
	}
	if a.X < 0 || a.Y < 0 {
		return nil, desktopErr(DesktopReasonInvalidParams, "x and y must be >= 0")
	}
	button, err := desktopNormalizeButton(a.Button)
	if err != nil {
		return nil, err
	}
	if a.Count == 0 {
		a.Count = 1
	}
	if a.Count < 1 || a.Count > 2 {
		return nil, desktopErr(DesktopReasonInvalidParams, "count must be 1 or 2")
	}
	snap, err := desktopValidateSnapshotDigest(a.SnapshotDigest)
	if err != nil {
		return nil, err
	}
	return &desktopInputRequest{
		Action: "click", WindowID: a.WindowID, SnapshotDigest: snap,
		RelX: a.X, RelY: a.Y, HasPoint: true, Button: button, Count: a.Count, NeedsTopmost: true,
	}, nil
}

func desktopParseMouseDragInput(raw map[string]any) (*desktopInputRequest, error) {
	if err := desktopRequireArgs(raw, "window_id", "x1", "y1", "x2", "y2"); err != nil {
		return nil, err
	}
	var a desktopMouseDragArgs
	if err := desktopDecodeStrictArgs(raw, &a); err != nil {
		return nil, err
	}
	if _, err := DesktopParseWindowID(a.WindowID); err != nil {
		return nil, desktopErr(DesktopReasonInvalidParams, err.Error())
	}
	if a.X1 < 0 || a.Y1 < 0 || a.X2 < 0 || a.Y2 < 0 {
		return nil, desktopErr(DesktopReasonInvalidParams, "x1, y1, x2 and y2 must be >= 0")
	}
	button, err := desktopNormalizeButton(a.Button)
	if err != nil {
		return nil, err
	}
	if a.DurationMs == 0 {
		a.DurationMs = DesktopDefaultDragDurationMs
	}
	if a.DurationMs < 1 || a.DurationMs > DesktopMaxDragDurationMs {
		return nil, desktopErr(DesktopReasonInvalidParams, "duration_ms out of range")
	}
	snap, err := desktopValidateSnapshotDigest(a.SnapshotDigest)
	if err != nil {
		return nil, err
	}
	return &desktopInputRequest{
		Action: "drag", WindowID: a.WindowID, SnapshotDigest: snap,
		RelX: a.X1, RelY: a.Y1, RelX2: a.X2, RelY2: a.Y2,
		HasPoint: true, HasSecondPoint: true, Button: button, DurationMs: a.DurationMs, NeedsTopmost: true,
	}, nil
}

func desktopParseMouseScrollInput(raw map[string]any) (*desktopInputRequest, error) {
	if err := desktopRequireArgs(raw, "window_id", "x", "y"); err != nil {
		return nil, err
	}
	var a desktopMouseScrollArgs
	if err := desktopDecodeStrictArgs(raw, &a); err != nil {
		return nil, err
	}
	if _, err := DesktopParseWindowID(a.WindowID); err != nil {
		return nil, desktopErr(DesktopReasonInvalidParams, err.Error())
	}
	if a.X < 0 || a.Y < 0 {
		return nil, desktopErr(DesktopReasonInvalidParams, "x and y must be >= 0")
	}
	if a.DeltaX < -DesktopMaxScrollDelta || a.DeltaX > DesktopMaxScrollDelta || a.DeltaY < -DesktopMaxScrollDelta || a.DeltaY > DesktopMaxScrollDelta {
		return nil, desktopErr(DesktopReasonInvalidParams, "delta_x and delta_y out of range")
	}
	if a.DeltaX == 0 && a.DeltaY == 0 {
		return nil, desktopErr(DesktopReasonInvalidParams, "delta_x or delta_y must be non-zero")
	}
	snap, err := desktopValidateSnapshotDigest(a.SnapshotDigest)
	if err != nil {
		return nil, err
	}
	return &desktopInputRequest{
		Action: "scroll", WindowID: a.WindowID, SnapshotDigest: snap,
		RelX: a.X, RelY: a.Y, HasPoint: true, DeltaX: a.DeltaX, DeltaY: a.DeltaY, NeedsTopmost: true,
	}, nil
}

func desktopParseKeyPressInput(raw map[string]any) (*desktopInputRequest, error) {
	if err := desktopRequireArgs(raw, "window_id", "keys"); err != nil {
		return nil, err
	}
	var a desktopKeyPressArgs
	if err := desktopDecodeStrictArgs(raw, &a); err != nil {
		return nil, err
	}
	if _, err := DesktopParseWindowID(a.WindowID); err != nil {
		return nil, desktopErr(DesktopReasonInvalidParams, err.Error())
	}
	keys, err := desktopValidateKeys(a.Keys)
	if err != nil {
		return nil, err
	}
	snap, err := desktopValidateSnapshotDigest(a.SnapshotDigest)
	if err != nil {
		return nil, err
	}
	return &desktopInputRequest{
		Action: "key", WindowID: a.WindowID, SnapshotDigest: snap, Keys: keys, NeedsForeground: true,
	}, nil
}

func desktopParseTypeTextInput(raw map[string]any) (*desktopInputRequest, error) {
	if err := desktopRequireArgs(raw, "window_id", "text"); err != nil {
		return nil, err
	}
	var a desktopTypeTextArgs
	if err := desktopDecodeStrictArgs(raw, &a); err != nil {
		return nil, err
	}
	if _, err := DesktopParseWindowID(a.WindowID); err != nil {
		return nil, desktopErr(DesktopReasonInvalidParams, err.Error())
	}
	if err := desktopValidateInputText(a.Text); err != nil {
		return nil, desktopErr(DesktopReasonTextRejected, err.Error())
	}
	snap, err := desktopValidateSnapshotDigest(a.SnapshotDigest)
	if err != nil {
		return nil, err
	}
	return &desktopInputRequest{
		Action: "type", WindowID: a.WindowID, SnapshotDigest: snap, Text: a.Text, NeedsForeground: true,
	}, nil
}

func DesktopSessionGrantPayload(g DesktopSessionGrant) ([]byte, error) {
	g.Signature = ""
	raw, err := json.Marshal(g)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(raw)+32)
	out = append(out, []byte("agentos-desktop-session-v1\n")...)
	out = append(out, raw...)
	return out, nil
}

func desktopDecodeSessionGrant(token string) (DesktopSessionGrant, error) {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" || len(trimmed) > 8192 {
		return DesktopSessionGrant{}, errors.New("empty or oversized grant")
	}
	raw, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(trimmed)
	}
	if err != nil || len(raw) == 0 || len(raw) > 16384 {
		return DesktopSessionGrant{}, errors.New("invalid grant encoding")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var g DesktopSessionGrant
	if err := dec.Decode(&g); err != nil {
		return DesktopSessionGrant{}, err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return DesktopSessionGrant{}, errors.New("trailing grant data")
	}
	return g, nil
}

func desktopValidateGrantStructure(g DesktopSessionGrant, cfg DesktopSessionApprovalConfig, nowMs int64) error {
	if g.PolicyVersion != DesktopSessionPolicyVersion {
		return errors.New("policy version mismatch")
	}
	if !desktopRefPattern.MatchString(g.SessionID) || !desktopRefPattern.MatchString(g.ApprovalID) || !desktopRefPattern.MatchString(g.Nonce) {
		return errors.New("grant identifiers invalid")
	}
	if g.AnchorID == "" || g.AnchorID != AnchorID {
		return errors.New("grant anchor binding invalid")
	}
	if len(g.AllowedTools) == 0 || len(g.AllowedTools) > len(desktopInputToolNames) {
		return errors.New("grant allowed tools invalid")
	}
	seen := map[string]bool{}
	for _, tool := range g.AllowedTools {
		if !desktopToolAllowed(tool) || seen[tool] {
			return errors.New("grant allowed tools invalid")
		}
		seen[tool] = true
	}
	if len(g.WindowScope) > 16 {
		return errors.New("grant window scope invalid")
	}
	seenWindow := map[string]bool{}
	for _, scope := range g.WindowScope {
		if _, err := DesktopParseWindowID(scope.WindowID); err != nil {
			return errors.New("grant window scope invalid")
		}
		if scope.PID <= 0 || scope.ProcessStartTimeMs <= 0 || !desktopHashPattern.MatchString(strings.ToLower(strings.TrimSpace(scope.SnapshotDigest))) {
			return errors.New("grant window scope invalid")
		}
		if seenWindow[scope.WindowID] {
			return errors.New("grant window scope duplicate")
		}
		seenWindow[scope.WindowID] = true
	}
	for _, owner := range g.AllowedProcesses {
		if !desktopIDPattern.MatchString(owner) {
			return errors.New("grant allowed processes invalid")
		}
	}
	if g.MaxSteps < 1 || g.MaxSteps > DesktopSessionHardMaxSteps || g.MaxChars < 1 || g.MaxChars > DesktopSessionHardMaxChars {
		return errors.New("grant bounds invalid")
	}
	if g.IssuedAtMs <= 0 || g.ExpiresAtMs <= g.IssuedAtMs {
		return errors.New("grant time range invalid")
	}
	if g.IssuedAtMs > nowMs+DesktopSessionMaxClockSkewMs {
		return errors.New("grant issued in the future")
	}
	if g.ExpiresAtMs-g.IssuedAtMs > cfg.TTLMs+1000 {
		return errors.New("grant ttl exceeds anchor policy")
	}
	return nil
}

func (s *DesktopService) prepareInputSession(tool string, meta AuditMeta, chars int) (*desktopPreparedSession, error) {
	if strings.TrimSpace(meta.ApprovalRef) == "" || strings.TrimSpace(meta.SessionGrant) == "" {
		return nil, desktopErr(DesktopReasonApprovalRequired, "")
	}
	grant, err := desktopDecodeSessionGrant(meta.SessionGrant)
	if err != nil {
		return nil, desktopErr(DesktopReasonSessionInvalid, "")
	}
	pub, err := desktopParseCorePublicKey(s.cfg.SessionApproval.CorePublicKey)
	if err != nil {
		return nil, desktopErr(DesktopReasonSessionInvalid, "")
	}
	payload, err := DesktopSessionGrantPayload(grant)
	if err != nil {
		return nil, desktopErr(DesktopReasonSessionInvalid, "")
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(grant.Signature))
	if err != nil {
		sig, err = base64.RawStdEncoding.DecodeString(strings.TrimSpace(grant.Signature))
	}
	if err != nil || len(sig) != ed25519.SignatureSize || !ed25519.Verify(pub, payload, sig) {
		return nil, desktopErr(DesktopReasonSessionInvalid, "")
	}
	nowMs := s.now().UnixMilli()
	if err := desktopValidateGrantStructure(grant, s.cfg.SessionApproval, nowMs); err != nil {
		return nil, desktopErr(DesktopReasonSessionInvalid, "")
	}
	if grant.ApprovalID != strings.TrimSpace(meta.ApprovalRef) {
		return nil, desktopErr(DesktopReasonSessionInvalid, "")
	}
	if ref := strings.TrimSpace(meta.SessionRef); ref != "" && ref != grant.SessionID {
		return nil, desktopErr(DesktopReasonSessionInvalid, "")
	}
	if grant.ExpiresAtMs <= nowMs {
		return nil, desktopErr(DesktopReasonSessionExpired, "")
	}
	allowedByPolicy := false
	for _, name := range s.cfg.SessionApproval.AllowedTools {
		if name == tool {
			allowedByPolicy = true
			break
		}
	}
	allowedByGrant := false
	for _, name := range grant.AllowedTools {
		if name == tool {
			allowedByGrant = true
			break
		}
	}
	if !allowedByPolicy || !allowedByGrant {
		return nil, desktopErr(DesktopReasonSessionToolForbidden, "")
	}
	sum := sha256.Sum256(payload)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	state, err := desktopLoadSessionState(s.cfg.SessionApproval.StateFile)
	if err != nil {
		return nil, desktopErr(DesktopReasonSessionStateFailed, "")
	}
	if assigned, ok := state.Nonces[grant.Nonce]; ok && assigned != grant.SessionID {
		return nil, desktopErr(DesktopReasonSessionInvalid, "")
	}
	record, found := state.Sessions[grant.SessionID]
	if found {
		if record.ApprovalID != grant.ApprovalID || record.GrantDigest != digest || record.ExpiresAtMs != grant.ExpiresAtMs {
			return nil, desktopErr(DesktopReasonSessionInvalid, "")
		}
	} else {
		record = desktopSessionRecord{
			SessionID: grant.SessionID, ApprovalID: grant.ApprovalID, GrantDigest: digest, ExpiresAtMs: grant.ExpiresAtMs,
		}
	}
	maxSteps := grant.MaxSteps
	if s.cfg.SessionApproval.MaxSteps < maxSteps {
		maxSteps = s.cfg.SessionApproval.MaxSteps
	}
	maxChars := grant.MaxChars
	if s.cfg.SessionApproval.MaxChars < maxChars {
		maxChars = s.cfg.SessionApproval.MaxChars
	}
	if record.StepsUsed >= maxSteps {
		return nil, desktopErr(DesktopReasonSessionStepLimit, "")
	}
	if chars > 0 && record.CharsUsed+chars > maxChars {
		return nil, desktopErr(DesktopReasonSessionCharLimit, "")
	}
	return &desktopPreparedSession{
		grant: grant, digest: digest, state: state, record: record, maxSteps: maxSteps, maxChars: maxChars,
	}, nil
}

func (s *DesktopService) consumeInputSession(sess *desktopPreparedSession, chars int) error {
	if sess.record.StepsUsed >= sess.maxSteps {
		return desktopErr(DesktopReasonSessionStepLimit, "")
	}
	if chars > 0 && sess.record.CharsUsed+chars > sess.maxChars {
		return desktopErr(DesktopReasonSessionCharLimit, "")
	}
	sess.record.StepsUsed++
	if chars > 0 {
		sess.record.CharsUsed += chars
	}
	sess.record.UpdatedAtMs = s.now().UnixMilli()
	if sess.state.Sessions == nil {
		sess.state.Sessions = map[string]desktopSessionRecord{}
	}
	if sess.state.Nonces == nil {
		sess.state.Nonces = map[string]string{}
	}
	sess.state.Sessions[sess.record.SessionID] = sess.record
	sess.state.Nonces[sess.grant.Nonce] = sess.grant.SessionID
	if err := desktopSaveSessionState(s.cfg.SessionApproval.StateFile, sess.state); err != nil {
		return desktopErr(DesktopReasonSessionStateFailed, "")
	}
	return nil
}

func desktopLoadSessionState(path string) (desktopSessionState, error) {
	state := desktopSessionState{Version: DesktopSessionStateVersion, Sessions: map[string]desktopSessionRecord{}, Nonces: map[string]string{}}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return state, nil
		}
		return state, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return state, errors.New("session state file is empty or truncated")
	}
	var parsed desktopSessionState
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return state, err
	}
	if parsed.Version != DesktopSessionStateVersion || parsed.Sessions == nil {
		return state, errors.New("session state file invalid")
	}
	if parsed.Nonces == nil {
		parsed.Nonces = map[string]string{}
	}
	return parsed, nil
}

func desktopSaveSessionState(path string, state desktopSessionState) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	state.Version = DesktopSessionStateVersion
	if state.Sessions == nil {
		state.Sessions = map[string]desktopSessionRecord{}
	}
	if state.Nonces == nil {
		state.Nonces = map[string]string{}
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *DesktopService) inputNeedsLocalConfirm(tool string) bool {
	if !s.cfg.LocalConfirm.Enabled {
		return false
	}
	for _, name := range s.cfg.LocalConfirm.Tools {
		if name == tool {
			return true
		}
	}
	return false
}

func (s *DesktopService) localConfirmPath(tool string, rawArgs map[string]any) (string, error) {
	args := desktopAuditArgs(rawArgs)
	args["tool"] = tool
	raw, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	base := strings.ReplaceAll(tool, ".", "_")
	return filepath.Join(s.cfg.LocalConfirm.ConfirmDir, base+"-"+hex.EncodeToString(sum[:])+".confirm"), nil
}

func (s *DesktopService) consumeLocalConfirm(tool string, rawArgs map[string]any) error {
	path, err := s.localConfirmPath(tool, rawArgs)
	if err != nil {
		return desktopErr(DesktopReasonLocalConfirmInvalid, "")
	}
	info, lerr := desktopLstat(path)
	if lerr != nil {
		if os.IsNotExist(lerr) {
			return desktopErr(DesktopReasonLocalConfirmRequired, "")
		}
		return desktopErr(DesktopReasonLocalConfirmInvalid, "")
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return desktopErr(DesktopReasonLocalConfirmInvalid, "")
	}
	ttl := time.Duration(s.cfg.LocalConfirm.TTLMs) * time.Millisecond
	age := s.now().Sub(info.ModTime())
	if age > ttl || age < -5*time.Second {
		return desktopErr(DesktopReasonLocalConfirmExpired, "")
	}
	if err := os.Remove(path); err != nil {
		return desktopErr(DesktopReasonLocalConfirmInvalid, "")
	}
	return nil
}

func (s *DesktopService) pointOnAllowedDisplay(x, y int) bool {
	for _, r := range s.allowedDisplayRects() {
		if r.Contains(x, y) {
			return true
		}
	}
	return false
}

func desktopTopWindowAt(raws []DesktopRawWindow, x, y int) (DesktopRawWindow, bool) {
	for _, w := range raws {
		if !w.Visible || w.Minimized || w.Cloaked || w.Rect.Empty() {
			continue
		}
		if w.Rect.Contains(x, y) {
			return w, true
		}
	}
	return DesktopRawWindow{}, false
}

func desktopContainsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

func desktopSameTargetIdentity(a, b desktopInputTarget) bool {
	return a.Handle == b.Handle && a.PID == b.PID && a.OwnerID == b.OwnerID &&
		a.RootPID == b.RootPID && a.RootStartMs == b.RootStartMs &&
		a.ExeHash == b.ExeHash && a.StartTimeMs == b.StartTimeMs
}

func (s *DesktopService) resolveInputTarget(windowID string, hashes map[string]string, res *desktopProcResolver, raws []DesktopRawWindow) (desktopInputTarget, error) {
	handle, err := DesktopParseWindowID(windowID)
	if err != nil {
		return desktopInputTarget{}, desktopErr(DesktopReasonInvalidParams, err.Error())
	}
	var found *DesktopRawWindow
	for i := range raws {
		if raws[i].Handle == handle {
			found = &raws[i]
			break
		}
	}
	if found == nil {
		return desktopInputTarget{}, desktopErr(DesktopReasonWindowUnowned, "window not found")
	}
	if found.Minimized || !found.Visible || found.Cloaked {
		return desktopInputTarget{}, desktopErr(DesktopReasonWindowNotVisible, "")
	}
	if !s.displayAllowed(found.Rect) {
		return desktopInputTarget{}, desktopErr(DesktopReasonRegionViolation, "window outside allowed displays")
	}
	match, chain, oerr := s.ownerOfMatch(found.PID, res, hashes)
	if oerr != nil {
		return desktopInputTarget{}, oerr
	}
	top := chain[0]
	exeHash := hashes[top.ExePath]
	return desktopInputTarget{
		WindowID: DesktopFormatWindowID(found.Handle), Handle: found.Handle, Raw: *found,
		OwnerID: match.OwnerID, PID: found.PID, RootPID: match.RootPID, RootStartMs: match.RootStartMs,
		ExeHash: exeHash, StartTimeMs: top.StartTimeMs, ProcessName: top.Name,
		Snapshot: s.snapshotOf(found.Handle, found.PID, top.StartTimeMs, exeHash, *found), Chain: chain,
	}, nil
}

func (s *DesktopService) validateInputPoint(raws []DesktopRawWindow, target desktopInputTarget, relX, relY int) (int, int, error) {
	client := target.Raw.ClientRect
	if client.Empty() || relX < 0 || relY < 0 || relX >= client.W || relY >= client.H {
		return 0, 0, desktopErr(DesktopReasonRegionViolation, "point outside target client area")
	}
	sx, sy := client.X+relX, client.Y+relY
	if !s.pointOnAllowedDisplay(sx, sy) {
		return 0, 0, desktopErr(DesktopReasonRegionViolation, "point outside allowed displays")
	}
	top, ok := desktopTopWindowAt(raws, sx, sy)
	if !ok || top.Handle != target.Raw.Handle {
		return 0, 0, desktopErr(DesktopReasonTargetNotAllowed, "target point is not covered by target window")
	}
	return sx, sy, nil
}

func (s *DesktopService) validateFocusPoint(raws []DesktopRawWindow, res *desktopProcResolver, hashes map[string]string, target desktopInputTarget) error {
	client := target.Raw.ClientRect
	if client.Empty() {
		return desktopErr(DesktopReasonRegionViolation, "target client area empty")
	}
	cx, cy := client.Center()
	if !s.pointOnAllowedDisplay(cx, cy) {
		return desktopErr(DesktopReasonRegionViolation, "point outside allowed displays")
	}
	top, ok := desktopTopWindowAt(raws, cx, cy)
	if !ok {
		return desktopErr(DesktopReasonTargetNotAllowed, "no window at target center")
	}
	if top.Handle == target.Raw.Handle {
		return nil
	}
	if _, _, err := s.ownerOf(top.PID, res, hashes); err != nil {
		return desktopErr(DesktopReasonTargetNotAllowed, "target covered by non-whitelist window")
	}
	return nil
}

func (s *DesktopService) validateInputRequest(req *desktopInputRequest, target desktopInputTarget, res *desktopProcResolver, hashes map[string]string, raws []DesktopRawWindow) error {
	switch req.Action {
	case "focus":
		return s.validateFocusPoint(raws, res, hashes, target)
	case "click", "scroll":
		_, _, err := s.validateInputPoint(raws, target, req.RelX, req.RelY)
		return err
	case "drag":
		for i := 0; i <= DesktopDragPathSamples; i++ {
			rx := req.RelX + (req.RelX2-req.RelX)*i/DesktopDragPathSamples
			ry := req.RelY + (req.RelY2-req.RelY)*i/DesktopDragPathSamples
			if _, _, err := s.validateInputPoint(raws, target, rx, ry); err != nil {
				return err
			}
		}
		return nil
	case "key", "type":
		fg, err := s.plat.ForegroundWindow()
		if err != nil || fg != target.Raw.Handle {
			return desktopErr(DesktopReasonWindowNotForeground, "")
		}
		return nil
	}
	return desktopErr(DesktopReasonInvalidParams, "unsupported input action")
}

func (s *DesktopService) inputSnapshotAndValidate(req *desktopInputRequest, sess *desktopPreparedSession) (desktopInputTarget, error) {
	hashes, err := s.currentHashes()
	if err != nil {
		return desktopInputTarget{}, err
	}
	res, err := s.newResolver()
	if err != nil {
		return desktopInputTarget{}, err
	}
	raws, err := s.rawWindows()
	if err != nil {
		return desktopInputTarget{}, err
	}
	target, err := s.resolveInputTarget(req.WindowID, hashes, res, raws)
	if err != nil {
		return desktopInputTarget{}, err
	}
	if req.SnapshotDigest != "" && !strings.EqualFold(req.SnapshotDigest, target.Snapshot) {
		return desktopInputTarget{}, desktopErr(DesktopReasonWindowChanged, "snapshot digest mismatch")
	}
	if len(sess.grant.WindowScope) > 0 {
		matched := false
		for _, scope := range sess.grant.WindowScope {
			if scope.WindowID == target.WindowID && scope.PID == target.PID &&
				scope.ProcessStartTimeMs == target.StartTimeMs &&
				strings.EqualFold(strings.TrimSpace(scope.SnapshotDigest), target.Snapshot) {
				matched = true
				break
			}
		}
		if !matched {
			return desktopInputTarget{}, desktopErr(DesktopReasonSessionWindowDenied, "")
		}
	}
	if len(sess.grant.AllowedProcesses) > 0 && !desktopContainsString(sess.grant.AllowedProcesses, target.OwnerID) {
		return desktopInputTarget{}, desktopErr(DesktopReasonProcessNotAllowed, "")
	}
	if err := s.validateInputRequest(req, target, res, hashes, raws); err != nil {
		return desktopInputTarget{}, err
	}
	if s.plat.SecureDesktop() {
		return desktopInputTarget{}, desktopErr(DesktopReasonSecureDesktopActive, "")
	}
	return target, nil
}

func (s *DesktopService) injectInput(req *desktopInputRequest, target desktopInputTarget) (DesktopInputResult, error) {
	out := DesktopInputResult{
		Tool: req.Tool, Action: req.Action, WindowID: target.WindowID, PID: target.PID, OwnerID: target.OwnerID,
		ExeSHA256: target.ExeHash, ProcessStartTimeMs: target.StartTimeMs, SnapshotDigest: target.Snapshot,
	}
	client := target.Raw.ClientRect
	switch req.Action {
	case "focus":
		if err := s.plat.FocusWindow(target.Raw.Handle); err != nil {
			return out, desktopErr(DesktopReasonWindowNotForeground, "focus failed")
		}
		fg, ferr := s.plat.ForegroundWindow()
		if ferr != nil || fg != target.Raw.Handle {
			return out, desktopErr(DesktopReasonWindowNotForeground, "focus not applied")
		}
	case "click":
		sx, sy := client.X+req.RelX, client.Y+req.RelY
		if err := s.plat.MouseClick(sx, sy, req.Button, req.Count); err != nil {
			return out, desktopErr(DesktopReasonDesktopUnavailable, "input injection failed")
		}
		out.X, out.Y, out.ScreenX, out.ScreenY, out.Button, out.Count = req.RelX, req.RelY, sx, sy, req.Button, req.Count
	case "drag":
		sx1, sy1 := client.X+req.RelX, client.Y+req.RelY
		sx2, sy2 := client.X+req.RelX2, client.Y+req.RelY2
		if err := s.plat.MouseDrag(sx1, sy1, sx2, sy2, req.Button, req.DurationMs); err != nil {
			return out, desktopErr(DesktopReasonDesktopUnavailable, "input injection failed")
		}
		out.X, out.Y, out.X2, out.Y2 = req.RelX, req.RelY, req.RelX2, req.RelY2
		out.ScreenX, out.ScreenY, out.EndScreenX, out.EndScreenY = sx1, sy1, sx2, sy2
		out.Button, out.DurationMs = req.Button, req.DurationMs
	case "scroll":
		sx, sy := client.X+req.RelX, client.Y+req.RelY
		if err := s.plat.MouseScroll(sx, sy, req.DeltaX, req.DeltaY); err != nil {
			return out, desktopErr(DesktopReasonDesktopUnavailable, "input injection failed")
		}
		out.X, out.Y, out.ScreenX, out.ScreenY, out.DeltaX, out.DeltaY = req.RelX, req.RelY, sx, sy, req.DeltaX, req.DeltaY
	case "key":
		if err := s.plat.KeyPress(req.Keys); err != nil {
			return out, desktopErr(DesktopReasonDesktopUnavailable, "input injection failed")
		}
		out.Keys = append([]string(nil), req.Keys...)
	case "type":
		if err := s.plat.TypeText(req.Text); err != nil {
			return out, desktopErr(DesktopReasonDesktopUnavailable, "input injection failed")
		}
		sum := sha256.Sum256([]byte(req.Text))
		out.TextLen = utf8.RuneCountInString(req.Text)
		out.TextSHA256 = "sha256:" + hex.EncodeToString(sum[:])
	}
	return out, nil
}

func (s *DesktopService) postcheckInput(target desktopInputTarget) error {
	if err := s.CheckEstop(); err != nil {
		return err
	}
	if s.plat.SecureDesktop() {
		return desktopErr(DesktopReasonSecureDesktopActive, "")
	}
	hashes, err := s.currentHashes()
	if err != nil {
		return desktopErr(DesktopReasonWindowChanged, "process changed after action")
	}
	res, err := s.newResolver()
	if err != nil {
		return desktopErr(DesktopReasonWindowChanged, "process snapshot changed after action")
	}
	raws, err := s.rawWindows()
	if err != nil {
		return desktopErr(DesktopReasonWindowChanged, "window snapshot changed after action")
	}
	current, err := s.resolveInputTarget(target.WindowID, hashes, res, raws)
	if err != nil {
		return desktopErr(DesktopReasonWindowChanged, "target changed after action")
	}
	if !desktopSameTargetIdentity(target, current) {
		return desktopErr(DesktopReasonWindowChanged, "target identity changed after action")
	}
	return nil
}

func (s *DesktopService) runInput(tool string, rawArgs map[string]any, meta AuditMeta, parse func(map[string]any) (*desktopInputRequest, error)) (out DesktopInputResult, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	extra := desktopAuditArgs(rawArgs)
	if ref := desktopAuditSafeString(strings.TrimSpace(meta.ApprovalRef), 128); ref != "" {
		extra["approval_ref"] = ref
	}
	if ref := desktopAuditSafeString(strings.TrimSpace(meta.SessionRef), 128); ref != "" {
		extra["session_ref"] = ref
	}
	executed := false
	defer func() {
		if executed {
			extra["action_executed"] = true
		}
		if aerr := s.auditResult(tool, err, extra); aerr != nil {
			out = DesktopInputResult{}
			err = aerr
		}
	}()
	if err = s.CheckEstop(); err != nil {
		return out, err
	}
	if !s.cfg.Input.Enabled {
		return out, desktopErr(DesktopReasonInputDisabled, "")
	}
	req, perr := parse(rawArgs)
	if perr != nil {
		return out, perr
	}
	req.Tool = tool
	if !s.rateAllow(s.now()) {
		return out, desktopErr(DesktopReasonLocalRateLimited, "")
	}
	if s.plat.SecureDesktop() {
		return out, desktopErr(DesktopReasonSecureDesktopActive, "")
	}
	chars := 0
	if req.Action == "type" {
		chars = utf8.RuneCountInString(req.Text)
	}
	sess, serr := s.prepareInputSession(tool, meta, chars)
	if serr != nil {
		return out, serr
	}
	extra["session_ref"] = sess.grant.SessionID
	extra["approval_ref"] = sess.grant.ApprovalID
	first, ferr := s.inputSnapshotAndValidate(req, sess)
	if ferr != nil {
		return out, ferr
	}
	second, serr2 := s.inputSnapshotAndValidate(req, sess)
	if serr2 != nil {
		return out, serr2
	}
	if first.Snapshot != second.Snapshot || !desktopSameTargetIdentity(first, second) {
		return out, desktopErr(DesktopReasonWindowChanged, "window changed before action")
	}
	if s.inputNeedsLocalConfirm(tool) {
		if cerr := s.consumeLocalConfirm(tool, rawArgs); cerr != nil {
			return out, cerr
		}
	}
	final, lerr := s.inputSnapshotAndValidate(req, sess)
	if lerr != nil {
		return out, lerr
	}
	if second.Snapshot != final.Snapshot || !desktopSameTargetIdentity(second, final) {
		return out, desktopErr(DesktopReasonWindowChanged, "window changed before action")
	}
	if cuerr := s.consumeInputSession(sess, chars); cuerr != nil {
		return out, cuerr
	}
	executed = true
	out, err = s.injectInput(req, final)
	if err != nil {
		return out, err
	}
	if perr2 := s.postcheckInput(final); perr2 != nil {
		out.SessionRef = sess.grant.SessionID
		out.ApprovalRef = sess.grant.ApprovalID
		out.StepsUsed = sess.record.StepsUsed
		out.StepsMax = sess.maxSteps
		extra["steps_used"] = sess.record.StepsUsed
		extra["steps_max"] = sess.maxSteps
		return out, perr2
	}
	out.SessionRef = sess.grant.SessionID
	out.ApprovalRef = sess.grant.ApprovalID
	out.StepsUsed = sess.record.StepsUsed
	out.StepsMax = sess.maxSteps
	extra["steps_used"] = sess.record.StepsUsed
	extra["steps_max"] = sess.maxSteps
	if req.Action == "type" {
		out.CharsUsed = sess.record.CharsUsed
		out.CharsMax = sess.maxChars
		extra["chars_used"] = sess.record.CharsUsed
		extra["chars_max"] = sess.maxChars
	}
	return out, nil
}

func (s *DesktopService) WindowFocus(rawArgs map[string]any, meta AuditMeta) (DesktopInputResult, error) {
	return s.runInput("desktop.window_focus", rawArgs, meta, desktopParseWindowFocusInput)
}

func (s *DesktopService) MouseClick(rawArgs map[string]any, meta AuditMeta) (DesktopInputResult, error) {
	return s.runInput("desktop.mouse_click", rawArgs, meta, desktopParseMouseClickInput)
}

func (s *DesktopService) MouseDrag(rawArgs map[string]any, meta AuditMeta) (DesktopInputResult, error) {
	return s.runInput("desktop.mouse_drag", rawArgs, meta, desktopParseMouseDragInput)
}

func (s *DesktopService) MouseScroll(rawArgs map[string]any, meta AuditMeta) (DesktopInputResult, error) {
	return s.runInput("desktop.mouse_scroll", rawArgs, meta, desktopParseMouseScrollInput)
}

func (s *DesktopService) KeyPress(rawArgs map[string]any, meta AuditMeta) (DesktopInputResult, error) {
	return s.runInput("desktop.key_press", rawArgs, meta, desktopParseKeyPressInput)
}

func (s *DesktopService) TypeText(rawArgs map[string]any, meta AuditMeta) (DesktopInputResult, error) {
	return s.runInput("desktop.type_text", rawArgs, meta, desktopParseTypeTextInput)
}

`
