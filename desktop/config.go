package desktop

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
	DefaultOutsidePolicy = "mosaic"
	DefaultMaskStrength  = 24
	DefaultTempTTLMs     = 5000
	DefaultMaxPixels     = 1920
	DefaultRatePerMinute = 30
	DefaultMaxConcurrent = 1
	MinMaskStrength      = 8
	MaxMaskStrength      = 64
)

var (
	idPattern   = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,63}$`)
	hashPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

type Config struct {
	Enabled          bool                 `json:"enabled"`
	AllowedProcesses []AllowedProcess     `json:"allowed_processes"`
	RegionLock       RegionLockConfig     `json:"region_lock"`
	Screenshot       ScreenshotConfig     `json:"screenshot"`
	LocalRateLimit   LocalRateLimitConfig `json:"local_rate_limit"`
	DesktopEstop     DesktopEstopConfig   `json:"desktop_estop"`
	AuditFile        string               `json:"audit_file,omitempty"`
}

type AllowedProcess struct {
	ID                string         `json:"id"`
	Name              string         `json:"name"`
	ExePath           string         `json:"exe_path"`
	SHA256            string         `json:"sha256"`
	MatchChildren     bool           `json:"match_children,omitempty"`
	ChildExeAllowlist []ChildProcess `json:"child_exe_allowlist,omitempty"`
}

type ChildProcess struct {
	ExePath string `json:"exe_path"`
	SHA256  string `json:"sha256"`
}

type RegionLockConfig struct {
	Mode          string `json:"mode"`
	AllowDisplays []int  `json:"allow_displays,omitempty"`
}

type ScreenshotConfig struct {
	OutsidePolicy string `json:"outside_policy"`
	MaskStrength  int    `json:"mask_strength"`
	TempTTLMs     int64  `json:"temp_ttl_ms"`
	MaxPixels     int    `json:"max_pixels"`
	OutputDir     string `json:"output_dir"`
}

type LocalRateLimitConfig struct {
	PerMinute     int `json:"per_minute"`
	MaxConcurrent int `json:"max_concurrent"`
}

type DesktopEstopConfig struct {
	LatchFile string `json:"latch_file"`
}

type touchpointSection struct {
	Desktop Config `json:"desktop"`
}

func LoadFromTouchpointFile(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	var sec touchpointSection
	if err := json.Unmarshal(raw, &sec); err != nil {
		return Config{}, fmt.Errorf("parse desktop config: %w", err)
	}
	cfg, err := sec.Desktop.Normalize()
	if err != nil {
		return Config{}, err
	}
	if !cfg.Enabled {
		return Config{}, errors.New("desktop: desktop.enabled is false")
	}
	return cfg, nil
}

func (c Config) Normalize() (Config, error) {
	out := c
	if !out.Enabled {
		return out, nil
	}
	allowed, err := normalizeAllowed(out.AllowedProcesses)
	if err != nil {
		return Config{}, err
	}
	out.AllowedProcesses = allowed
	out.RegionLock, err = normalizeRegionLock(out.RegionLock)
	if err != nil {
		return Config{}, err
	}
	out.Screenshot, err = normalizeScreenshot(out.Screenshot)
	if err != nil {
		return Config{}, err
	}
	out.LocalRateLimit, err = normalizeRateLimit(out.LocalRateLimit)
	if err != nil {
		return Config{}, err
	}
	if strings.TrimSpace(out.DesktopEstop.LatchFile) == "" {
		return Config{}, errors.New("desktop: desktop_estop.latch_file is required")
	}
	if strings.TrimSpace(out.AuditFile) == "" {
		return Config{}, errors.New("desktop: audit_file is required")
	}
	return out, nil
}

func normalizeAllowed(in []AllowedProcess) ([]AllowedProcess, error) {
	if len(in) == 0 {
		return nil, errors.New("desktop: allowed_processes must not be empty")
	}
	if len(in) > 32 {
		return nil, errors.New("desktop: allowed_processes exceeds 32 entries")
	}
	seen := map[string]bool{}
	out := make([]AllowedProcess, 0, len(in))
	for i, ap := range in {
		norm, err := normalizeAllowedProcess(ap)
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

func normalizeAllowedProcess(ap AllowedProcess) (AllowedProcess, error) {
	if !idPattern.MatchString(ap.ID) {
		return AllowedProcess{}, fmt.Errorf("invalid id %q", ap.ID)
	}
	if err := ValidateExePath(ap.ExePath); err != nil {
		return AllowedProcess{}, err
	}
	hash, err := NormalizeHash(ap.SHA256)
	if err != nil {
		return AllowedProcess{}, err
	}
	ap.ExePath = filepath.Clean(ap.ExePath)
	ap.SHA256 = hash
	children := make([]ChildProcess, 0, len(ap.ChildExeAllowlist))
	if len(ap.ChildExeAllowlist) > 16 {
		return AllowedProcess{}, errors.New("child_exe_allowlist exceeds 16 entries")
	}
	for j, ch := range ap.ChildExeAllowlist {
		if err := ValidateExePath(ch.ExePath); err != nil {
			return AllowedProcess{}, fmt.Errorf("child_exe_allowlist[%d]: %w", j, err)
		}
		chHash, err := NormalizeHash(ch.SHA256)
		if err != nil {
			return AllowedProcess{}, fmt.Errorf("child_exe_allowlist[%d]: %w", j, err)
		}
		ch.ExePath = filepath.Clean(ch.ExePath)
		ch.SHA256 = chHash
		children = append(children, ch)
	}
	ap.ChildExeAllowlist = children
	return ap, nil
}

func ValidateExePath(p string) error {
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
	if strings.HasPrefix(p, `\\?\`) || strings.HasPrefix(p, `\\.\`) {
		return errors.New("exe_path must not use device prefix")
	}
	if !strings.EqualFold(filepath.Ext(p), ".exe") {
		return errors.New("exe_path must end with .exe")
	}
	return nil
}

func NormalizeHash(h string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(h))
	if !hashPattern.MatchString(norm) {
		return "", fmt.Errorf("sha256 must be sha256:<64 hex>, got %q", h)
	}
	return norm, nil
}

func normalizeRegionLock(r RegionLockConfig) (RegionLockConfig, error) {
	if strings.TrimSpace(r.Mode) == "" {
		r.Mode = "window"
	}
	if r.Mode != "window" {
		return RegionLockConfig{}, fmt.Errorf("desktop: region_lock.mode %q is not supported (only window)", r.Mode)
	}
	if len(r.AllowDisplays) > 8 {
		return RegionLockConfig{}, errors.New("desktop: region_lock.allow_displays exceeds 8 entries")
	}
	for _, d := range r.AllowDisplays {
		if d < 1 || d > 16 {
			return RegionLockConfig{}, fmt.Errorf("desktop: region_lock.allow_displays invalid display %d", d)
		}
	}
	return r, nil
}

func normalizeScreenshot(s ScreenshotConfig) (ScreenshotConfig, error) {
	if strings.TrimSpace(s.OutsidePolicy) == "" {
		s.OutsidePolicy = DefaultOutsidePolicy
	}
	if s.OutsidePolicy != "mosaic" && s.OutsidePolicy != "crop" {
		return ScreenshotConfig{}, fmt.Errorf("desktop: screenshot.outside_policy %q must be mosaic or crop", s.OutsidePolicy)
	}
	if s.MaskStrength == 0 {
		s.MaskStrength = DefaultMaskStrength
	}
	if s.MaskStrength < MinMaskStrength || s.MaskStrength > MaxMaskStrength {
		return ScreenshotConfig{}, fmt.Errorf("desktop: screenshot.mask_strength must be %d..%d", MinMaskStrength, MaxMaskStrength)
	}
	if s.TempTTLMs < 0 {
		return ScreenshotConfig{}, errors.New("desktop: screenshot.temp_ttl_ms must be >= 0")
	}
	if s.TempTTLMs == 0 {
		s.TempTTLMs = DefaultTempTTLMs
	}
	if s.MaxPixels == 0 {
		s.MaxPixels = DefaultMaxPixels
	}
	if s.MaxPixels < 64 || s.MaxPixels > 8192 {
		return ScreenshotConfig{}, errors.New("desktop: screenshot.max_pixels must be 64..8192")
	}
	if strings.TrimSpace(s.OutputDir) == "" {
		return ScreenshotConfig{}, errors.New("desktop: screenshot.output_dir is required")
	}
	return s, nil
}

func normalizeRateLimit(r LocalRateLimitConfig) (LocalRateLimitConfig, error) {
	if r.PerMinute == 0 {
		r.PerMinute = DefaultRatePerMinute
	}
	if r.MaxConcurrent == 0 {
		r.MaxConcurrent = DefaultMaxConcurrent
	}
	if r.PerMinute < 1 || r.PerMinute > 600 {
		return LocalRateLimitConfig{}, fmt.Errorf("desktop: local_rate_limit.per_minute must be 1..600, got %d", r.PerMinute)
	}
	if r.MaxConcurrent < 1 || r.MaxConcurrent > 8 {
		return LocalRateLimitConfig{}, fmt.Errorf("desktop: local_rate_limit.max_concurrent must be 1..8, got %d", r.MaxConcurrent)
	}
	return r, nil
}
