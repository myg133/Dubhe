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

type DesktopProcessDetail struct {
	ExePath     string
	StartTimeMs int64
	SessionID   int
}

type DesktopProcessInfo struct {
	PID         int
	ParentPID   int
	Name        string
	ExePath     string
	StartTimeMs int64
	SessionID   int
}

type DesktopPlatform interface {
	ListWindows() ([]DesktopRawWindow, error)
	Processes() ([]DesktopProcessBasic, error)
	ProcessDetail(pid int) (DesktopProcessDetail, error)
	ForegroundWindow() (uint64, error)
	CaptureScreen() (*image.RGBA, DesktopRect, error)
	SecureDesktop() bool
	DisplayIndex(r DesktopRect) int
	VirtualScreen() DesktopRect
}

type DesktopWindowInfo struct {
	WindowID           string {{BT}}json:"window_id"{{BT}}
	PID                int    {{BT}}json:"pid"{{BT}}
	ProcessName        string {{BT}}json:"process_name"{{BT}}
	ExePath            string {{BT}}json:"exe_path"{{BT}}
	ExeSHA256          string {{BT}}json:"exe_sha256"{{BT}}
	ProcessStartTimeMs int64  {{BT}}json:"process_start_time_ms"{{BT}}
	OwnerID            string {{BT}}json:"owner_id"{{BT}}
	Title              string {{BT}}json:"title"{{BT}}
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
	ExePath            string {{BT}}json:"exe_path"{{BT}}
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
	VisibleWindowIDs []string              {{BT}}json:"visible_window_ids"{{BT}}
	MaskedRegions    []DesktopMaskedRegion {{BT}}json:"masked_regions"{{BT}}
	MaskedRatio      float64               {{BT}}json:"masked_ratio"{{BT}}
	CapturedAtMs     int64                 {{BT}}json:"captured_at_ms"{{BT}}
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
}

type DesktopAllowedProcess struct {
	ID                string                  {{BT}}json:"id"{{BT}}
	Name              string                  {{BT}}json:"name"{{BT}}
	ExePath           string                  {{BT}}json:"exe_path"{{BT}}
	SHA256            string                  {{BT}}json:"sha256"{{BT}}
	MatchChildren     bool                    {{BT}}json:"match_children,omitempty"{{BT}}
	ChildExeAllowlist []DesktopChildProcess   {{BT}}json:"child_exe_allowlist,omitempty"{{BT}}
}

type DesktopChildProcess struct {
	ExePath string {{BT}}json:"exe_path"{{BT}}
	SHA256  string {{BT}}json:"sha256"{{BT}}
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
	ap.ExePath = filepath.Clean(ap.ExePath)
	ap.SHA256 = hash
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
		ch.ExePath = filepath.Clean(ch.ExePath)
		ch.SHA256 = chHash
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
	if !filepath.IsAbs(p) {
		return errors.New("exe_path must be absolute")
	}
	if strings.HasPrefix(p, "\\\\?\\") || strings.HasPrefix(p, "\\\\.\\") {
		return errors.New("exe_path must not use device prefix")
	}
	if !strings.EqualFold(filepath.Ext(p), ".exe") {
		return errors.New("exe_path must end with .exe")
	}
	return nil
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

const uiDesktopPolicyGo = `package anchor

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const desktopMaxTreeDepth = 12

type DesktopVerifiedProcess struct {
	Allowed           DesktopAllowedProcess
	CanonicalPath     string
	CanonicalChildren []DesktopVerifiedChild
}

type DesktopVerifiedChild struct {
	Child         DesktopChildProcess
	CanonicalPath string
}

func DesktopCanonicalPath(p string) string {
	c := filepath.Clean(strings.TrimSpace(p))
	if resolved, err := filepath.EvalSymlinks(c); err == nil {
		c = resolved
	}
	return strings.ToLower(c)
}

func DesktopHashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

func desktopVerifyWhitelist(cfg DesktopConfig, hashFile func(string) (string, error)) ([]DesktopVerifiedProcess, error) {
	out := make([]DesktopVerifiedProcess, 0, len(cfg.AllowedProcesses))
	for _, ap := range cfg.AllowedProcesses {
		computed, err := hashFile(ap.ExePath)
		if err != nil {
			return nil, fmt.Errorf("desktop: whitelist %s exe %s unreadable: %w", ap.ID, ap.ExePath, err)
		}
		if strings.ToLower(computed) != ap.SHA256 {
			return nil, fmt.Errorf("desktop: whitelist %s exe hash mismatch", ap.ID)
		}
		children := make([]DesktopVerifiedChild, 0, len(ap.ChildExeAllowlist))
		for _, ch := range ap.ChildExeAllowlist {
			children = append(children, DesktopVerifiedChild{Child: ch, CanonicalPath: DesktopCanonicalPath(ch.ExePath)})
		}
		out = append(out, DesktopVerifiedProcess{
			Allowed:           ap,
			CanonicalPath:     DesktopCanonicalPath(ap.ExePath),
			CanonicalChildren: children,
		})
	}
	return out, nil
}

func desktopBuildChain(table map[int]DesktopProcessInfo, pid int) []DesktopProcessInfo {
	chain := make([]DesktopProcessInfo, 0, 4)
	seen := map[int]bool{}
	cur := pid
	for len(chain) < desktopMaxTreeDepth {
		if seen[cur] {
			break
		}
		info, ok := table[cur]
		if !ok {
			break
		}
		seen[cur] = true
		chain = append(chain, info)
		if info.ParentPID <= 0 || info.ParentPID == info.PID {
			break
		}
		cur = info.ParentPID
	}
	return chain
}

func desktopResolveOwnerChain(vs []DesktopVerifiedProcess, chain []DesktopProcessInfo, hashes map[string]string) (string, bool) {
	if len(chain) == 0 {
		return "", false
	}
	if v := desktopMatchRoot(vs, chain[0].ExePath); v != nil && desktopNodeAllowed(*v, chain[0], hashes) {
		return v.Allowed.ID, true
	}
	for depth := 1; depth < len(chain); depth++ {
		v := desktopMatchRoot(vs, chain[depth].ExePath)
		if v == nil || !v.Allowed.MatchChildren {
			continue
		}
		if desktopChainAllowed(*v, chain[:depth], chain[depth].SessionID, hashes) {
			return v.Allowed.ID, true
		}
	}
	return "", false
}

func desktopMatchRoot(vs []DesktopVerifiedProcess, exe string) *DesktopVerifiedProcess {
	for i := range vs {
		if vs[i].CanonicalPath == exe {
			return &vs[i]
		}
	}
	return nil
}

func desktopNodeAllowed(v DesktopVerifiedProcess, node DesktopProcessInfo, hashes map[string]string) bool {
	if node.ExePath == v.CanonicalPath {
		return hashes[node.ExePath] == v.Allowed.SHA256
	}
	for _, ch := range v.CanonicalChildren {
		if node.ExePath == ch.CanonicalPath {
			return hashes[node.ExePath] == ch.Child.SHA256
		}
	}
	return false
}

func desktopChainAllowed(v DesktopVerifiedProcess, descendants []DesktopProcessInfo, rootSession int, hashes map[string]string) bool {
	for _, node := range descendants {
		if node.SessionID != rootSession {
			return false
		}
		if !desktopNodeAllowed(v, node, hashes) {
			return false
		}
	}
	return true
}

func DesktopWindowSnapshotDigest(windowID string, pid int, startMs int64, exeHash, title string, rect, client DesktopRect) string {
	payload := fmt.Sprintf("%s|%d|%d|%s|%d,%d,%d,%d|%d,%d,%d,%d|%s",
		windowID, pid, startMs, exeHash, rect.X, rect.Y, rect.W, rect.H, client.X, client.Y, client.W, client.H, title)
	sum := sha256.Sum256([]byte(payload))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func DesktopTitleDigest(title string) string {
	sum := sha256.Sum256([]byte(title))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func DesktopTruncateTitle(title string, maxRunes int) string {
	runes := []rune(title)
	if len(runes) <= maxRunes {
		return title
	}
	return string(runes[:maxRunes])
}

func DesktopFormatWindowID(handle uint64) string {
	return fmt.Sprintf("win-%016x", handle)
}

func DesktopParseWindowID(windowID string) (uint64, error) {
	if len(windowID) != 20 || !strings.HasPrefix(windowID, "win-") {
		return 0, errors.New("window_id must be win-<16 hex>")
	}
	var value uint64
	if _, err := fmt.Sscanf(windowID[4:], "%016x", &value); err != nil {
		return 0, errors.New("window_id must be win-<16 hex>")
	}
	for _, c := range windowID[4:] {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return 0, errors.New("window_id must be lowercase hex")
		}
	}
	return value, nil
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
