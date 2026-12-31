package scaffold

const uiDesktopTypesGo = `package anchor

import (
	"errors"
	"image"
)

const (
	DesktopReasonDesktopUnavailable  = "desktop_unavailable"
	DesktopReasonProcessNotAllowed   = "process_not_allowed"
	DesktopReasonWindowUnowned       = "window_unowned"
	DesktopReasonWindowNotVisible    = "window_not_visible"
	DesktopReasonWindowChanged       = "window_changed"
	DesktopReasonTargetNotAllowed    = "target_not_allowed"
	DesktopReasonRegionViolation     = "region_violation"
	DesktopReasonSecureDesktopActive = "secure_desktop_active"
	DesktopReasonInvalidParams       = "invalid_params"
	DesktopReasonLocalEstop          = "local_estop"
	DesktopReasonLocalAuditFailed    = "local_audit_failed"
	DesktopReasonLocalRateLimited    = "local_rate_limited"
	DesktopReasonTargetElevated      = "target_elevated"
	DesktopReasonTargetIntegrity     = "target_integrity_mismatch"
	DesktopReasonTargetUserMismatch  = "target_user_mismatch"
	DesktopReasonInputDisabled       = "input_disabled"
	DesktopReasonApprovalRequired    = "approval_required"
	DesktopReasonSessionInvalid      = "session_invalid"
	DesktopReasonSessionExpired      = "session_expired"
	DesktopReasonSessionStepLimit    = "session_step_limit"
	DesktopReasonSessionCharLimit    = "session_char_limit"
	DesktopReasonSessionToolForbidden = "session_tool_forbidden"
	DesktopReasonSessionWindowDenied = "session_window_mismatch"
	DesktopReasonSessionStateFailed  = "session_state_failed"
	DesktopReasonLocalConfirmRequired = "local_confirmation_required"
	DesktopReasonLocalConfirmExpired = "local_confirmation_expired"
	DesktopReasonLocalConfirmInvalid = "local_confirmation_invalid"
	DesktopReasonWindowNotForeground = "window_not_foreground"
	DesktopReasonTextRejected        = "text_rejected"
	DesktopReasonKeyNotAllowed       = "key_not_allowed"
)

type DesktopToolError struct {
	Reason string
	Detail string
}

func (e *DesktopToolError) Error() string {
	if e == nil {
		return ""
	}
	if e.Detail == "" {
		return e.Reason
	}
	return e.Reason + ": " + e.Detail
}

func desktopErr(reason, detail string) error {
	return &DesktopToolError{Reason: reason, Detail: detail}
}

func desktopReasonCode(err error) string {
	if err == nil {
		return ""
	}
	var te *DesktopToolError
	if errors.As(err, &te) {
		return te.Reason
	}
	return "error"
}

type DesktopRect struct {
	X int
	Y int
	W int
	H int
}

func (r DesktopRect) Empty() bool {
	return r.W <= 0 || r.H <= 0
}

func (r DesktopRect) Intersect(o DesktopRect) DesktopRect {
	x1 := r.X
	if o.X > x1 {
		x1 = o.X
	}
	y1 := r.Y
	if o.Y > y1 {
		y1 = o.Y
	}
	x2 := r.X + r.W
	if o.X+o.W < x2 {
		x2 = o.X + o.W
	}
	y2 := r.Y + r.H
	if o.Y+o.H < y2 {
		y2 = o.Y + o.H
	}
	if x2 <= x1 || y2 <= y1 {
		return DesktopRect{}
	}
	return DesktopRect{X: x1, Y: y1, W: x2 - x1, H: y2 - y1}
}

func (r DesktopRect) Contains(x, y int) bool {
	if r.Empty() {
		return false
	}
	return x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
}

func (r DesktopRect) Center() (int, int) {
	return r.X + r.W/2, r.Y + r.H/2
}

func (r DesktopRect) Array() [4]int {
	return [4]int{r.X, r.Y, r.W, r.H}
}

type DesktopRawWindow struct {
	Handle     uint64
	PID        int
	Title      string
	Rect       DesktopRect
	ClientRect DesktopRect
	Visible    bool
	Minimized  bool
	Cloaked    bool
}

type DesktopProcessBasic struct {
	PID       int
	ParentPID int
	Name      string
}

type DesktopProcessSecurity struct {
	UserSID        string
	IntegrityLevel string
	Elevated       bool
}

type DesktopProcessDetail struct {
	ExePath        string
	StartTimeMs    int64
	SessionID      int
	UserSID        string
	IntegrityLevel string
	Elevated       bool
}

type DesktopProcessInfo struct {
	PID            int
	ParentPID      int
	Name           string
	ExePath        string
	StartTimeMs    int64
	SessionID      int
	UserSID        string
	IntegrityLevel string
	Elevated       bool
}

type DesktopPlatform interface {
	ListWindows() ([]DesktopRawWindow, error)
	Processes() ([]DesktopProcessBasic, error)
	ProcessDetail(pid int) (DesktopProcessDetail, error)
	ForegroundWindow() (uint64, error)
	CaptureScreen() (*image.RGBA, DesktopRect, error)
	SecureDesktop() bool
	Displays() []DesktopRect
	CurrentSessionID() (int, error)
	CurrentSecurity() (DesktopProcessSecurity, error)
	VirtualScreen() DesktopRect
	FocusWindow(handle uint64) error
	MouseClick(x, y int, button string, count int) error
	MouseDrag(x1, y1, x2, y2 int, button string, durationMs int) error
	MouseScroll(x, y int, deltaX, deltaY int) error
	KeyPress(keys []string) error
	TypeText(text string) error
}

type DesktopWindowInfo struct {
	WindowID           string {{BT}}json:"window_id"{{BT}}
	PID                int    {{BT}}json:"pid"{{BT}}
	ProcessName        string {{BT}}json:"process_name"{{BT}}
	ExeName            string {{BT}}json:"exe_name"{{BT}}
	ExePathDigest      string {{BT}}json:"exe_path_digest"{{BT}}
	ExeSHA256          string {{BT}}json:"exe_sha256"{{BT}}
	ProcessStartTimeMs int64  {{BT}}json:"process_start_time_ms"{{BT}}
	OwnerID            string {{BT}}json:"owner_id"{{BT}}
	TitleSummary       string {{BT}}json:"title_summary"{{BT}}
	TitleDigest        string {{BT}}json:"title_digest"{{BT}}
	Rect               [4]int {{BT}}json:"rect"{{BT}}
	ClientRect         [4]int {{BT}}json:"client_rect"{{BT}}
	Display            int    {{BT}}json:"display"{{BT}}
	Foreground         bool   {{BT}}json:"foreground"{{BT}}
	Minimized          bool   {{BT}}json:"minimized"{{BT}}
	SnapshotDigest     string {{BT}}json:"snapshot_digest"{{BT}}
}

type DesktopWindowListResult struct {
	Count     int                 {{BT}}json:"count"{{BT}}
	Truncated bool                {{BT}}json:"truncated,omitempty"{{BT}}
	Windows   []DesktopWindowInfo {{BT}}json:"windows"{{BT}}
}

type DesktopProcessEntry struct {
	PID                int    {{BT}}json:"pid"{{BT}}
	ParentPID          int    {{BT}}json:"ppid"{{BT}}
	ProcessName        string {{BT}}json:"process_name"{{BT}}
	ExeName            string {{BT}}json:"exe_name"{{BT}}
	ExePathDigest      string {{BT}}json:"exe_path_digest"{{BT}}
	ExeSHA256          string {{BT}}json:"exe_sha256"{{BT}}
	ProcessStartTimeMs int64  {{BT}}json:"process_start_time_ms"{{BT}}
	SessionID          int    {{BT}}json:"session_id"{{BT}}
	OwnerID            string {{BT}}json:"owner_id"{{BT}}
	Role               string {{BT}}json:"role"{{BT}}
}

type DesktopProcessListResult struct {
	Count     int                   {{BT}}json:"count"{{BT}}
	Truncated bool                  {{BT}}json:"truncated,omitempty"{{BT}}
	Processes []DesktopProcessEntry {{BT}}json:"processes"{{BT}}
}

type DesktopMaskedRegion struct {
	Rect [4]int {{BT}}json:"rect"{{BT}}
}

type DesktopScreenshotResult struct {
	ImageRef         string                {{BT}}json:"image_ref"{{BT}}
	SHA256           string                {{BT}}json:"sha256"{{BT}}
	Width            int                   {{BT}}json:"width"{{BT}}
	Height           int                   {{BT}}json:"height"{{BT}}
	Bytes            int                   {{BT}}json:"bytes"{{BT}}
	Format           string                {{BT}}json:"format"{{BT}}
	Policy           string                {{BT}}json:"policy"{{BT}}
	MaskStrength     int                   {{BT}}json:"mask_strength,omitempty"{{BT}}
	VisibleWindowIDs        []string              {{BT}}json:"visible_window_ids"{{BT}}
	MaskedRegions           []DesktopMaskedRegion {{BT}}json:"masked_regions"{{BT}}
	MaskedRegionsTruncated  bool                  {{BT}}json:"masked_regions_truncated,omitempty"{{BT}}
	MaskedRegionsOmitted    int                   {{BT}}json:"masked_regions_omitted,omitempty"{{BT}}
	MaskedRatio             float64               {{BT}}json:"masked_ratio"{{BT}}
	CapturedAtMs            int64                 {{BT}}json:"captured_at_ms"{{BT}}
}
`

const uiDesktopConfigGo = `package anchor

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	DesktopDefaultOutsidePolicy = "mosaic"
	DesktopDefaultMaskStrength  = 24
	DesktopDefaultTempTTLMs     = 5000
	DesktopDefaultMaxPixels     = 1920
	DesktopDefaultRatePerMinute = 30
	DesktopDefaultMaxConcurrent = 1
	DesktopMinMaskStrength      = 8
	DesktopMaxMaskStrength      = 64
	DesktopDefaultMaxInstances  = 1
	DesktopMaxInstancesLimit    = 16
)

var (
	desktopIDPattern   = regexp.MustCompile("^[a-z][a-z0-9_-]{1,63}$")
	desktopHashPattern = regexp.MustCompile("^sha256:[0-9a-f]{64}$")
)

type DesktopConfig struct {
	Enabled          bool                          {{BT}}json:"enabled"{{BT}}
	AllowedProcesses []DesktopAllowedProcess       {{BT}}json:"allowed_processes"{{BT}}
	RegionLock       DesktopRegionLockConfig       {{BT}}json:"region_lock"{{BT}}
	Screenshot       DesktopScreenshotConfig       {{BT}}json:"screenshot"{{BT}}
	LocalRateLimit   DesktopLocalRateLimitConfig   {{BT}}json:"local_rate_limit"{{BT}}
	DesktopEstop     DesktopEstopConfig            {{BT}}json:"desktop_estop"{{BT}}
	AuditFile        string                        {{BT}}json:"audit_file,omitempty"{{BT}}
	Input            DesktopInputConfig            {{BT}}json:"input"{{BT}}
	SessionApproval  DesktopSessionApprovalConfig  {{BT}}json:"session_approval"{{BT}}
	LocalConfirm     DesktopLocalConfirmConfig     {{BT}}json:"local_confirm"{{BT}}
}

type DesktopAllowedProcess struct {
	ID                string                {{BT}}json:"id"{{BT}}
	Name              string                {{BT}}json:"name"{{BT}}
	ExePath           string                {{BT}}json:"exe_path"{{BT}}
	SHA256            string                {{BT}}json:"sha256"{{BT}}
	Signature         *DesktopSignature     {{BT}}json:"signature"{{BT}}
	MatchChildren     bool                  {{BT}}json:"match_children,omitempty"{{BT}}
	ChildExeAllowlist []DesktopChildProcess {{BT}}json:"child_exe_allowlist,omitempty"{{BT}}
	MaxInstances      int                   {{BT}}json:"max_instances,omitempty"{{BT}}
}

type DesktopChildProcess struct {
	ExePath   string            {{BT}}json:"exe_path"{{BT}}
	SHA256    string            {{BT}}json:"sha256"{{BT}}
	Signature *DesktopSignature {{BT}}json:"signature"{{BT}}
}

type DesktopSignature struct {
	Required bool   {{BT}}json:"required"{{BT}}
	Type     string {{BT}}json:"type"{{BT}}
	Subject  string {{BT}}json:"subject,omitempty"{{BT}}
}

type DesktopRegionLockConfig struct {
	Mode          string {{BT}}json:"mode"{{BT}}
	AllowDisplays []int  {{BT}}json:"allow_displays,omitempty"{{BT}}
}

type DesktopScreenshotConfig struct {
	OutsidePolicy string {{BT}}json:"outside_policy"{{BT}}
	MaskStrength  int    {{BT}}json:"mask_strength"{{BT}}
	TempTTLMs     int64  {{BT}}json:"temp_ttl_ms"{{BT}}
	MaxPixels     int    {{BT}}json:"max_pixels"{{BT}}
	OutputDir     string {{BT}}json:"output_dir"{{BT}}
}

type DesktopLocalRateLimitConfig struct {
	PerMinute     int {{BT}}json:"per_minute"{{BT}}
	MaxConcurrent int {{BT}}json:"max_concurrent"{{BT}}
}

type DesktopEstopConfig struct {
	LatchFile string {{BT}}json:"latch_file"{{BT}}
}

type desktopTouchpointSection struct {
	Desktop DesktopConfig {{BT}}json:"desktop"{{BT}}
}

func DesktopLoadConfig(path string) (DesktopConfig, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return DesktopConfig{}, err
	}
	var sec desktopTouchpointSection
	if err := json.Unmarshal(raw, &sec); err != nil {
		return DesktopConfig{}, fmt.Errorf("parse desktop config: %w", err)
	}
	cfg, err := sec.Desktop.Normalize()
	if err != nil {
		return DesktopConfig{}, err
	}
	if !cfg.Enabled {
		return DesktopConfig{}, errors.New("desktop: desktop.enabled is false")
	}
	return cfg, nil
}

func DesktopPeekAuditFile(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var probe struct {
		Desktop struct {
			AuditFile string {{BT}}json:"audit_file"{{BT}}
		} {{BT}}json:"desktop"{{BT}}
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return ""
	}
	return strings.TrimSpace(probe.Desktop.AuditFile)
}

func (c DesktopConfig) Normalize() (DesktopConfig, error) {
	out := c
	if !out.Enabled {
		return out, nil
	}
	allowed, err := desktopNormalizeAllowed(out.AllowedProcesses)
	if err != nil {
		return DesktopConfig{}, err
	}
	out.AllowedProcesses = allowed
	out.RegionLock, err = desktopNormalizeRegionLock(out.RegionLock)
	if err != nil {
		return DesktopConfig{}, err
	}
	out.Screenshot, err = desktopNormalizeScreenshot(out.Screenshot)
	if err != nil {
		return DesktopConfig{}, err
	}
	out.LocalRateLimit, err = desktopNormalizeRateLimit(out.LocalRateLimit)
	if err != nil {
		return DesktopConfig{}, err
	}
	if strings.TrimSpace(out.DesktopEstop.LatchFile) == "" {
		return DesktopConfig{}, errors.New("desktop: desktop_estop.latch_file is required")
	}
	if strings.TrimSpace(out.AuditFile) == "" {
		return DesktopConfig{}, errors.New("desktop: audit_file is required")
	}
	out.Input, out.SessionApproval, out.LocalConfirm, err = desktopNormalizeInput(out.Input, out.SessionApproval, out.LocalConfirm)
	if err != nil {
		return DesktopConfig{}, err
	}
	return out, nil
}

func desktopNormalizeAllowed(in []DesktopAllowedProcess) ([]DesktopAllowedProcess, error) {
	if len(in) == 0 {
		return nil, errors.New("desktop: allowed_processes must not be empty")
	}
	if len(in) > 32 {
		return nil, errors.New("desktop: allowed_processes exceeds 32 entries")
	}
	seen := map[string]bool{}
	out := make([]DesktopAllowedProcess, 0, len(in))
	for i, ap := range in {
		norm, err := desktopNormalizeAllowedProcess(ap)
		if err != nil {
			return nil, fmt.Errorf("desktop: allowed_processes[%d]: %w", i, err)
		}
		if seen[norm.ID] {
			return nil, fmt.Errorf("desktop: duplicate allowed_processes id %q", norm.ID)
		}
		seen[norm.ID] = true
		out = append(out, norm)
	}
	return out, nil
}

func desktopNormalizeAllowedProcess(ap DesktopAllowedProcess) (DesktopAllowedProcess, error) {
	if !desktopIDPattern.MatchString(ap.ID) {
		return DesktopAllowedProcess{}, fmt.Errorf("invalid id %q", ap.ID)
	}
	if err := DesktopValidateExePath(ap.ExePath); err != nil {
		return DesktopAllowedProcess{}, err
	}
	hash, err := DesktopNormalizeHash(ap.SHA256)
	if err != nil {
		return DesktopAllowedProcess{}, err
	}
	sig, err := desktopNormalizeSignature(ap.Signature)
	if err != nil {
		return DesktopAllowedProcess{}, err
	}
	if ap.MaxInstances == 0 {
		ap.MaxInstances = DesktopDefaultMaxInstances
	}
	if ap.MaxInstances < 1 || ap.MaxInstances > DesktopMaxInstancesLimit {
		return DesktopAllowedProcess{}, fmt.Errorf("max_instances must be 1..%d", DesktopMaxInstancesLimit)
	}
	ap.ExePath = filepath.Clean(ap.ExePath)
	ap.SHA256 = hash
	ap.Signature = sig
	children := make([]DesktopChildProcess, 0, len(ap.ChildExeAllowlist))
	if len(ap.ChildExeAllowlist) > 16 {
		return DesktopAllowedProcess{}, errors.New("child_exe_allowlist exceeds 16 entries")
	}
	for j, ch := range ap.ChildExeAllowlist {
		if err := DesktopValidateExePath(ch.ExePath); err != nil {
			return DesktopAllowedProcess{}, fmt.Errorf("child_exe_allowlist[%d]: %w", j, err)
		}
		chHash, err := DesktopNormalizeHash(ch.SHA256)
		if err != nil {
			return DesktopAllowedProcess{}, fmt.Errorf("child_exe_allowlist[%d]: %w", j, err)
		}
		chSig, err := desktopNormalizeSignature(ch.Signature)
		if err != nil {
			return DesktopAllowedProcess{}, fmt.Errorf("child_exe_allowlist[%d]: %w", j, err)
		}
		ch.ExePath = filepath.Clean(ch.ExePath)
		ch.SHA256 = chHash
		ch.Signature = chSig
		children = append(children, ch)
	}
	ap.ChildExeAllowlist = children
	return ap, nil
}

func DesktopValidateExePath(p string) error {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return errors.New("exe_path is required")
	}
	if trimmed != p {
		return errors.New("exe_path must not contain surrounding whitespace")
	}
	if strings.ContainsAny(p, "*?\"'<>|") || strings.Contains(p, "%") {
		return errors.New("exe_path contains forbidden characters")
	}
	if strings.Contains(p, "..") {
		return errors.New("exe_path must not contain ..")
	}
	if !desktopIsAbsExePath(p) {
		return errors.New("exe_path must be absolute")
	}
	if strings.HasPrefix(p, "\\\\?\\") || strings.HasPrefix(p, "\\\\.\\") {
		return errors.New("exe_path must not use device prefix")
	}
	if !strings.HasSuffix(strings.ToLower(p), ".exe") {
		return errors.New("exe_path must end with .exe")
	}
	return nil
}

func desktopIsAbsExePath(p string) bool {
	if filepath.IsAbs(p) {
		return true
	}
	if len(p) >= 3 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		return true
	}
	return strings.HasPrefix(p, "\\\\")
}

func desktopNormalizeSignature(sig *DesktopSignature) (*DesktopSignature, error) {
	if sig == nil {
		return nil, errors.New("signature is required for windows target")
	}
	if !sig.Required {
		return nil, errors.New("signature.required must be true for windows target")
	}
	if sig.Type != "authenticode" {
		return nil, fmt.Errorf("signature.type %q must be authenticode", sig.Type)
	}
	subject := strings.TrimSpace(sig.Subject)
	if _, err := desktopParseSubjectRequirement(subject); err != nil {
		return nil, err
	}
	out := *sig
	out.Subject = subject
	return &out, nil
}

type desktopSubjectAttr struct {
	Key   string
	Value string
}

func desktopParseSubjectRequirement(subject string) ([]desktopSubjectAttr, error) {
	if strings.TrimSpace(subject) == "" {
		return nil, errors.New("signature.subject is required")
	}
	parts := desktopSplitSubjectParts(subject)
	if len(parts) > 2 {
		return nil, errors.New("signature.subject supports CN= and/or O= only")
	}
	seen := map[string]bool{}
	out := make([]desktopSubjectAttr, 0, len(parts))
	for _, raw := range parts {
		seg := strings.TrimSpace(raw)
		if strings.HasPrefix(seg, ",") || strings.HasSuffix(seg, ",") {
			return nil, errors.New("signature.subject must use CN=<value> or O=<value>")
		}
		eq := strings.Index(seg, "=")
		if eq <= 0 {
			return nil, errors.New("signature.subject must use CN=<value> or O=<value>")
		}
		key := strings.ToUpper(strings.TrimSpace(seg[:eq]))
		value := strings.TrimSpace(seg[eq+1:])
		if key != "CN" && key != "O" {
			return nil, errors.New("signature.subject supports CN= and/or O= only")
		}
		if value == "" {
			return nil, errors.New("signature.subject value is required")
		}
		if seen[key] {
			return nil, errors.New("signature.subject duplicate attribute " + key)
		}
		seen[key] = true
		out = append(out, desktopSubjectAttr{Key: key, Value: value})
	}
	return out, nil
}

func desktopSplitSubjectParts(subject string) []string {
	parts := []string{}
	start := 0
	for i := 0; i < len(subject); i++ {
		if subject[i] != ',' {
			continue
		}
		j := i + 1
		for j < len(subject) && subject[j] == ' ' {
			j++
		}
		isCN := j+2 < len(subject) && strings.EqualFold(subject[j:j+2], "CN") && subject[j+2] == '='
		isO := j+1 < len(subject) && (subject[j] == 'O' || subject[j] == 'o') && subject[j+1] == '='
		if isCN || isO {
			parts = append(parts, subject[start:i])
			start = i + 1
		}
	}
	parts = append(parts, subject[start:])
	return parts
}

func DesktopNormalizeHash(h string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(h))
	if !desktopHashPattern.MatchString(norm) {
		return "", fmt.Errorf("sha256 must be sha256:<64 hex>, got %q", h)
	}
	return norm, nil
}

func desktopNormalizeRegionLock(r DesktopRegionLockConfig) (DesktopRegionLockConfig, error) {
	if strings.TrimSpace(r.Mode) == "" {
		r.Mode = "window"
	}
	if r.Mode != "window" {
		return DesktopRegionLockConfig{}, fmt.Errorf("desktop: region_lock.mode %q is not supported (only window)", r.Mode)
	}
	if len(r.AllowDisplays) > 8 {
		return DesktopRegionLockConfig{}, errors.New("desktop: region_lock.allow_displays exceeds 8 entries")
	}
	for _, d := range r.AllowDisplays {
		if d < 1 || d > 16 {
			return DesktopRegionLockConfig{}, fmt.Errorf("desktop: region_lock.allow_displays invalid display %d", d)
		}
	}
	return r, nil
}

func desktopNormalizeScreenshot(s DesktopScreenshotConfig) (DesktopScreenshotConfig, error) {
	if strings.TrimSpace(s.OutsidePolicy) == "" {
		s.OutsidePolicy = DesktopDefaultOutsidePolicy
	}
	if s.OutsidePolicy != "mosaic" && s.OutsidePolicy != "crop" {
		return DesktopScreenshotConfig{}, fmt.Errorf("desktop: screenshot.outside_policy %q must be mosaic or crop", s.OutsidePolicy)
	}
	if s.MaskStrength == 0 {
		s.MaskStrength = DesktopDefaultMaskStrength
	}
	if s.MaskStrength < DesktopMinMaskStrength || s.MaskStrength > DesktopMaxMaskStrength {
		return DesktopScreenshotConfig{}, fmt.Errorf("desktop: screenshot.mask_strength must be %d..%d", DesktopMinMaskStrength, DesktopMaxMaskStrength)
	}
	if s.TempTTLMs < 0 {
		return DesktopScreenshotConfig{}, errors.New("desktop: screenshot.temp_ttl_ms must be >= 0")
	}
	if s.TempTTLMs == 0 {
		s.TempTTLMs = DesktopDefaultTempTTLMs
	}
	if s.MaxPixels == 0 {
		s.MaxPixels = DesktopDefaultMaxPixels
	}
	if s.MaxPixels < 64 || s.MaxPixels > 8192 {
		return DesktopScreenshotConfig{}, errors.New("desktop: screenshot.max_pixels must be 64..8192")
	}
	if strings.TrimSpace(s.OutputDir) == "" {
		return DesktopScreenshotConfig{}, errors.New("desktop: screenshot.output_dir is required")
	}
	return s, nil
}

func desktopNormalizeRateLimit(r DesktopLocalRateLimitConfig) (DesktopLocalRateLimitConfig, error) {
	if r.PerMinute == 0 {
		r.PerMinute = DesktopDefaultRatePerMinute
	}
	if r.MaxConcurrent == 0 {
		r.MaxConcurrent = DesktopDefaultMaxConcurrent
	}
	if r.PerMinute < 1 || r.PerMinute > 600 {
		return DesktopLocalRateLimitConfig{}, fmt.Errorf("desktop: local_rate_limit.per_minute must be 1..600, got %d", r.PerMinute)
	}
	if r.MaxConcurrent < 1 || r.MaxConcurrent > 8 {
		return DesktopLocalRateLimitConfig{}, fmt.Errorf("desktop: local_rate_limit.max_concurrent must be 1..8, got %d", r.MaxConcurrent)
	}
	return r, nil
}
`

const uiDesktopAuditGo = `package anchor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type DesktopAuditLog struct {
	mu   sync.Mutex
	path string
}

func NewDesktopAuditLog(path string) *DesktopAuditLog {
	return &DesktopAuditLog{path: path}
}

func (a *DesktopAuditLog) Append(rec map[string]any) error {
	if a == nil || a.path == "" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := rec["ts_ms"]; !ok {
		rec["ts_ms"] = time.Now().UnixMilli()
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(a.path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(a.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func desktopEstopLatched(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	if err == nil {
		return true
	}
	return !os.IsNotExist(err)
}
`
