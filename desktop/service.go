package desktop

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	DefaultWindowListLimit  = 100
	MaxWindowListLimit      = 200
	DefaultProcessListLimit = 50
	MaxProcessListLimit     = 200
	MaxMaskedRegions        = 24
)

type Options struct {
	Platform Platform
	HashFile func(string) (string, error)
	Now      func() time.Time
	Audit    *AuditLog
}

type Service struct {
	cfg      Config
	plat     Platform
	hashFile func(string) (string, error)
	now      func() time.Time
	verified []VerifiedProcess
	limiter  *RateLimiter
	audit    *AuditLog
	mu       sync.Mutex
}

type WindowInfo struct {
	WindowID           string `json:"window_id"`
	PID                int    `json:"pid"`
	ProcessName        string `json:"process_name"`
	ExePath            string `json:"exe_path"`
	ExeSHA256          string `json:"exe_sha256"`
	ProcessStartTimeMs int64  `json:"process_start_time_ms"`
	OwnerID            string `json:"owner_id"`
	Title              string `json:"title"`
	TitleDigest        string `json:"title_digest"`
	Rect               [4]int `json:"rect"`
	ClientRect         [4]int `json:"client_rect"`
	Display            int    `json:"display"`
	Foreground         bool   `json:"foreground"`
	Minimized          bool   `json:"minimized"`
	SnapshotDigest     string `json:"snapshot_digest"`
}

type WindowListResult struct {
	Count     int          `json:"count"`
	Truncated bool         `json:"truncated,omitempty"`
	Windows   []WindowInfo `json:"windows"`
}

type ProcessEntry struct {
	PID                int    `json:"pid"`
	ParentPID          int    `json:"ppid"`
	ProcessName        string `json:"process_name"`
	ExePath            string `json:"exe_path"`
	ExeSHA256          string `json:"exe_sha256"`
	ProcessStartTimeMs int64  `json:"process_start_time_ms"`
	SessionID          int    `json:"session_id"`
	OwnerID            string `json:"owner_id"`
	Role               string `json:"role"`
}

type ProcessListResult struct {
	Count     int            `json:"count"`
	Truncated bool           `json:"truncated,omitempty"`
	Processes []ProcessEntry `json:"processes"`
}

type MaskedRegion struct {
	Rect [4]int `json:"rect"`
}

type ScreenshotResult struct {
	ImageRef         string         `json:"image_ref"`
	SHA256           string         `json:"sha256"`
	Width            int            `json:"width"`
	Height           int            `json:"height"`
	Bytes            int            `json:"bytes"`
	Format           string         `json:"format"`
	Policy           string         `json:"policy"`
	MaskStrength     int            `json:"mask_strength,omitempty"`
	VisibleWindowIDs []string       `json:"visible_window_ids"`
	MaskedRegions    []MaskedRegion `json:"masked_regions"`
	MaskedRatio      float64        `json:"masked_ratio"`
	CapturedAtMs     int64          `json:"captured_at_ms"`
}

type ClickResult struct {
	WindowID           string `json:"window_id"`
	PID                int    `json:"pid"`
	ScreenX            int    `json:"screen_x"`
	ScreenY            int    `json:"screen_y"`
	RelX               int    `json:"x"`
	RelY               int    `json:"y"`
	Button             string `json:"button"`
	Count              int    `json:"count"`
	ExeSHA256          string `json:"exe_sha256"`
	ProcessStartTimeMs int64  `json:"process_start_time_ms"`
	SnapshotDigest     string `json:"snapshot_digest"`
}

type TypeTextResult struct {
	WindowID           string `json:"window_id"`
	PID                int    `json:"pid"`
	Chars              int    `json:"chars"`
	TextSHA256         string `json:"text_sha256"`
	ExeSHA256          string `json:"exe_sha256"`
	ProcessStartTimeMs int64  `json:"process_start_time_ms"`
	SnapshotDigest     string `json:"snapshot_digest"`
}

type WindowTarget struct {
	WindowID     string
	Handle       uint64
	PID          int
	OwnerID      string
	ExePath      string
	ExeSHA256    string
	StartTimeMs  int64
	Raw          RawWindow
	ProcessName  string
	SnapshotHash string
}

type procResolver struct {
	plat   Platform
	basics map[int]ProcessBasic
	infos  map[int]ProcessInfo
}

func NewService(cfg Config, opts Options) (*Service, error) {
	norm, err := cfg.Normalize()
	if err != nil {
		return nil, err
	}
	if !norm.Enabled {
		return nil, errors.New("desktop: desktop.enabled is false")
	}
	plat := opts.Platform
	if plat == nil {
		plat = NewPlatform()
	}
	hashFile := opts.HashFile
	if hashFile == nil {
		hashFile = DefaultHashFile
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	verified, err := VerifyWhitelist(norm, hashFile)
	if err != nil {
		return nil, err
	}
	return &Service{
		cfg: norm, plat: plat, hashFile: hashFile, now: nowFn, verified: verified,
		limiter: NewRateLimiter(norm.LocalRateLimit.PerMinute), audit: opts.Audit,
	}, nil
}

func (s *Service) Config() Config {
	return s.cfg
}

func (s *Service) PresenceState() (string, int, []string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.CheckEstop(); err != nil {
		return "", 0, nil, err
	}
	hashes, err := s.currentHashes()
	if err != nil {
		return "", 0, nil, err
	}
	res, err := s.newResolver()
	if err != nil {
		return "", 0, nil, err
	}
	raws, err := s.rawWindows()
	if err != nil {
		return "", 0, nil, err
	}
	entries := make([]string, 0, 4)
	owners := map[string]bool{}
	for _, w := range raws {
		owner, _, ok := s.ownerOf(w.PID, res, hashes)
		if !ok {
			continue
		}
		owners[owner] = true
		entries = append(entries, fmt.Sprintf("%s|%d|%s|%v|%v", FormatWindowID(w.Handle), w.PID, owner, w.Minimized, w.Visible))
	}
	sort.Strings(entries)
	sum := sha256.Sum256([]byte(strings.Join(entries, "\n")))
	ownerIDs := make([]string, 0, len(owners))
	for id := range owners {
		ownerIDs = append(ownerIDs, id)
	}
	sort.Strings(ownerIDs)
	return "sha256:" + hex.EncodeToString(sum[:]), len(entries), ownerIDs, nil
}

func (s *Service) CheckEstop() error {
	if EstopLatched(s.cfg.DesktopEstop.LatchFile) {
		return Err(ReasonLocalEstop, "desktop emergency stop latch is engaged")
	}
	return nil
}

func (s *Service) auditRec(tool, decision, outcome, reason string, extra map[string]any) {
	if s.audit == nil {
		return
	}
	rec := map[string]any{
		"component": "desktop-mcp", "tool": tool, "decision": decision,
		"outcome": outcome, "reason": reason, "ts_ms": s.now().UnixMilli(),
	}
	for k, v := range extra {
		rec[k] = v
	}
	_ = s.audit.Append(rec)
}

func (s *Service) currentHashes() (map[string]string, error) {
	hashes := map[string]string{}
	for _, v := range s.verified {
		h, err := s.hashFile(v.Allowed.ExePath)
		if err != nil {
			return nil, Err(ReasonProcessNotAllowed, "whitelist exe unreadable")
		}
		if !strings.EqualFold(h, v.Allowed.SHA256) {
			return nil, Err(ReasonProcessNotAllowed, "whitelist exe hash mismatch")
		}
		hashes[v.CanonicalPath] = strings.ToLower(h)
		for _, ch := range v.CanonicalChildren {
			if _, ok := hashes[ch.CanonicalPath]; ok {
				continue
			}
			hc, cerr := s.hashFile(ch.Child.ExePath)
			if cerr == nil && strings.EqualFold(hc, ch.Child.SHA256) {
				hashes[ch.CanonicalPath] = strings.ToLower(hc)
			}
		}
	}
	return hashes, nil
}

func (s *Service) newResolver() (*procResolver, error) {
	procs, err := s.plat.Processes()
	if err != nil {
		return nil, Err(ReasonDesktopUnavailable, "process snapshot failed")
	}
	basics := make(map[int]ProcessBasic, len(procs))
	for _, p := range procs {
		basics[p.PID] = p
	}
	return &procResolver{plat: s.plat, basics: basics, infos: map[int]ProcessInfo{}}, nil
}

func (r *procResolver) info(pid int) (ProcessInfo, bool) {
	if pi, ok := r.infos[pid]; ok {
		return pi, pi.PID != 0
	}
	b, ok := r.basics[pid]
	if !ok {
		return ProcessInfo{}, false
	}
	pi := ProcessInfo{PID: b.PID, ParentPID: b.ParentPID, Name: b.Name}
	if d, err := r.plat.ProcessDetail(pid); err == nil {
		pi.ExePath = CanonicalPath(d.ExePath)
		pi.StartTimeMs = d.StartTimeMs
		pi.SessionID = d.SessionID
	}
	r.infos[pid] = pi
	return pi, true
}

func (r *procResolver) chain(pid int) []ProcessInfo {
	chain := make([]ProcessInfo, 0, 4)
	seen := map[int]bool{}
	cur := pid
	for len(chain) < MaxTreeDepth && !seen[cur] {
		pi, ok := r.info(cur)
		if !ok {
			break
		}
		seen[cur] = true
		chain = append(chain, pi)
		if pi.ParentPID <= 0 || pi.ParentPID == pi.PID {
			break
		}
		cur = pi.ParentPID
	}
	return chain
}

func (s *Service) ownerOf(pid int, res *procResolver, hashes map[string]string) (string, []ProcessInfo, bool) {
	chain := res.chain(pid)
	if len(chain) == 0 {
		return "", nil, false
	}
	owner, ok := ResolveOwnerChain(s.verified, chain, hashes)
	return owner, chain, ok
}

func (s *Service) rawWindows() ([]RawWindow, error) {
	raws, err := s.plat.ListWindows()
	if err != nil {
		return nil, Err(ReasonDesktopUnavailable, "window enumeration failed")
	}
	return raws, nil
}

func (s *Service) displayAllowed(rect Rect) bool {
	if len(s.cfg.RegionLock.AllowDisplays) == 0 {
		return true
	}
	idx := s.plat.DisplayIndex(rect)
	for _, d := range s.cfg.RegionLock.AllowDisplays {
		if d == idx {
			return true
		}
	}
	return false
}

func (s *Service) resolveWindow(windowID string, raw []RawWindow, res *procResolver, hashes map[string]string) (WindowTarget, error) {
	handle, err := ParseWindowID(windowID)
	if err != nil {
		return WindowTarget{}, Err(ReasonInvalidParams, err.Error())
	}
	var found *RawWindow
	for i := range raw {
		if raw[i].Handle == handle {
			found = &raw[i]
			break
		}
	}
	if found == nil {
		return WindowTarget{}, Err(ReasonWindowUnowned, "window not found")
	}
	owner, chain, ok := s.ownerOf(found.PID, res, hashes)
	if !ok {
		return WindowTarget{}, Err(ReasonProcessNotAllowed, "")
	}
	if found.Minimized || !found.Visible || found.Cloaked {
		return WindowTarget{}, Err(ReasonWindowNotVisible, "")
	}
	top := chain[0]
	exeHash := hashes[top.ExePath]
	return WindowTarget{
		WindowID: FormatWindowID(found.Handle), Handle: found.Handle, PID: found.PID, OwnerID: owner,
		ExePath: top.ExePath, ExeSHA256: exeHash, StartTimeMs: top.StartTimeMs, Raw: *found, ProcessName: top.Name,
		SnapshotHash: s.snapshotOf(found.Handle, found.PID, top.StartTimeMs, exeHash, *found),
	}, nil
}

func (s *Service) snapshotOf(handle uint64, pid int, startMs int64, exeHash string, w RawWindow) string {
	return WindowSnapshotDigest(FormatWindowID(handle), pid, startMs, exeHash, w.Title, w.Rect, w.ClientRect)
}

func (s *Service) WindowList(rawArgs map[string]any) (WindowListResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.CheckEstop(); err != nil {
		return WindowListResult{}, err
	}
	args, err := ParseWindowListArgs(rawArgs)
	if err != nil {
		return WindowListResult{}, err
	}
	hashes, err := s.currentHashes()
	if err != nil {
		return WindowListResult{}, err
	}
	limit := args.Limit
	if limit == 0 {
		limit = DefaultWindowListLimit
	}
	if limit > MaxWindowListLimit {
		limit = MaxWindowListLimit
	}
	res, err := s.newResolver()
	if err != nil {
		return WindowListResult{}, err
	}
	raws, err := s.rawWindows()
	if err != nil {
		return WindowListResult{}, err
	}
	fg, _ := s.plat.ForegroundWindow()
	out := WindowListResult{Windows: []WindowInfo{}}
	for _, w := range raws {
		if !w.Visible && !w.Minimized {
			continue
		}
		owner, chain, ok := s.ownerOf(w.PID, res, hashes)
		if !ok {
			continue
		}
		out.Count++
		if len(out.Windows) >= limit {
			out.Truncated = true
			continue
		}
		top := chain[0]
		exeHash := hashes[top.ExePath]
		title := TruncateTitle(w.Title, 120)
		info := WindowInfo{
			WindowID: FormatWindowID(w.Handle), PID: w.PID, ProcessName: top.Name, ExePath: top.ExePath,
			ExeSHA256: exeHash, ProcessStartTimeMs: top.StartTimeMs, OwnerID: owner,
			Title: title, TitleDigest: TitleDigest(w.Title), Rect: w.Rect.Array(), ClientRect: w.ClientRect.Array(),
			Display: s.plat.DisplayIndex(w.Rect), Foreground: w.Handle == fg, Minimized: w.Minimized,
			SnapshotDigest: s.snapshotOf(w.Handle, w.PID, top.StartTimeMs, exeHash, w),
		}
		out.Windows = append(out.Windows, info)
	}
	s.auditRec("desktop.window_list", "allowed", "succeeded", "", map[string]any{"count": out.Count})
	return out, nil
}

func (s *Service) ProcessList(rawArgs map[string]any) (ProcessListResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.CheckEstop(); err != nil {
		return ProcessListResult{}, err
	}
	args, err := ParseProcessListArgs(rawArgs)
	if err != nil {
		return ProcessListResult{}, err
	}
	hashes, err := s.currentHashes()
	if err != nil {
		return ProcessListResult{}, err
	}
	limit := args.Limit
	if limit == 0 {
		limit = DefaultProcessListLimit
	}
	if limit > MaxProcessListLimit {
		limit = MaxProcessListLimit
	}
	res, err := s.newResolver()
	if err != nil {
		return ProcessListResult{}, err
	}
	out := ProcessListResult{Processes: []ProcessEntry{}}
	basics := make([]ProcessBasic, 0, len(res.basics))
	for _, b := range res.basics {
		basics = append(basics, b)
	}
	sort.Slice(basics, func(i, j int) bool { return basics[i].PID < basics[j].PID })
	for _, b := range basics {
		owner, chain, ok := s.ownerOf(b.PID, res, hashes)
		if !ok {
			continue
		}
		out.Count++
		if len(out.Processes) >= limit {
			out.Truncated = true
			continue
		}
		top := chain[0]
		role := "child"
		for _, v := range s.verified {
			if v.CanonicalPath == top.ExePath {
				role = "root"
				break
			}
		}
		out.Processes = append(out.Processes, ProcessEntry{
			PID: b.PID, ParentPID: b.ParentPID, ProcessName: top.Name, ExePath: top.ExePath,
			ExeSHA256: hashes[top.ExePath], ProcessStartTimeMs: top.StartTimeMs, SessionID: top.SessionID,
			OwnerID: owner, Role: role,
		})
	}
	s.auditRec("desktop.process_list", "allowed", "succeeded", "", map[string]any{"count": out.Count})
	return out, nil
}

func (s *Service) Screenshot(rawArgs map[string]any) (ScreenshotResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.validateScreenshotRequest(rawArgs); err != nil {
		return ScreenshotResult{}, err
	}
	hashes, err := s.currentHashes()
	if err != nil {
		return ScreenshotResult{}, err
	}
	res, err := s.newResolver()
	if err != nil {
		return ScreenshotResult{}, err
	}
	raws, err := s.rawWindows()
	if err != nil {
		return ScreenshotResult{}, err
	}
	zw, visibleIDs, maskedRegions := s.classifyWindows(raws, res, hashes)
	img, origin, err := s.plat.CaptureScreen()
	if err != nil || img == nil {
		return ScreenshotResult{}, Err(ReasonDesktopUnavailable, "screen capture failed")
	}
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	allowed := AllowedMask(width, height, origin, zw)
	if countMask(allowed).AllowedPixels == 0 {
		return ScreenshotResult{}, Err(ReasonWindowNotVisible, "no allowed window visible")
	}
	policy := s.cfg.Screenshot.OutsidePolicy
	img, stats, err := s.applyScreenshotPolicy(img, allowed, width, height, policy)
	if err != nil {
		return ScreenshotResult{}, err
	}
	img = Downscale(img, s.cfg.Screenshot.MaxPixels)
	path, digest, size, err := s.encodeAndStorePNG(img)
	if err != nil {
		return ScreenshotResult{}, err
	}
	out := ScreenshotResult{
		ImageRef: path, SHA256: digest,
		Width: img.Bounds().Dx(), Height: img.Bounds().Dy(), Bytes: size, Format: "png",
		Policy: policy, MaskStrength: s.cfg.Screenshot.MaskStrength,
		VisibleWindowIDs: visibleIDs, MaskedRegions: maskedRegions,
		MaskedRatio: round4(stats.MaskedRatio()), CapturedAtMs: s.now().UnixMilli(),
	}
	s.auditRec("desktop.screenshot", "allowed", "succeeded", "", map[string]any{
		"sha256": out.SHA256, "width": out.Width, "height": out.Height, "masked_ratio": out.MaskedRatio,
		"policy": policy, "visible_windows": len(visibleIDs),
	})
	return out, nil
}

func (s *Service) validateScreenshotRequest(rawArgs map[string]any) error {
	if err := s.CheckEstop(); err != nil {
		return err
	}
	if _, err := ParseScreenshotArgs(rawArgs); err != nil {
		return err
	}
	if s.plat.SecureDesktop() {
		return Err(ReasonSecureDesktopActive, "")
	}
	return nil
}

func (s *Service) applyScreenshotPolicy(img *image.RGBA, allowed []bool, width, height int, policy string) (*image.RGBA, MaskStats, error) {
	stats := countMask(allowed)
	if policy == "crop" {
		bounds := AllowedBounds(width, height, allowed)
		if bounds.Empty() {
			return nil, stats, Err(ReasonWindowNotVisible, "no allowed window visible")
		}
		cropped, err := CropAllowed(img, allowed, bounds)
		if err != nil {
			return nil, stats, Err(ReasonWindowNotVisible, "no allowed window visible")
		}
		return cropped, stats, nil
	}
	masked, mstats := MaskMosaic(img, allowed, s.cfg.Screenshot.MaskStrength)
	return masked, mstats, nil
}

func (s *Service) encodeAndStorePNG(img *image.RGBA) (string, string, int, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", "", 0, Err(ReasonDesktopUnavailable, "png encode failed")
	}
	path, err := s.saveScreenshot(buf.Bytes())
	if err != nil {
		return "", "", 0, Err(ReasonDesktopUnavailable, "screenshot store failed")
	}
	sum := sha256.Sum256(buf.Bytes())
	return path, "sha256:" + hex.EncodeToString(sum[:]), buf.Len(), nil
}

func (s *Service) classifyWindows(raws []RawWindow, res *procResolver, hashes map[string]string) ([]ZWindow, []string, []MaskedRegion) {
	zw := make([]ZWindow, 0, len(raws))
	visibleIDs := []string{}
	masked := []MaskedRegion{}
	for _, w := range raws {
		if !w.Visible || w.Minimized || w.Cloaked || w.Rect.Empty() {
			continue
		}
		_, _, ok := s.ownerOf(w.PID, res, hashes)
		allowed := ok && s.displayAllowed(w.Rect)
		zw = append(zw, ZWindow{Handle: w.Handle, Allowed: allowed, Rect: w.Rect})
		if allowed {
			visibleIDs = append(visibleIDs, FormatWindowID(w.Handle))
		} else if len(masked) < MaxMaskedRegions {
			masked = append(masked, MaskedRegion{Rect: w.Rect.Array()})
		}
	}
	return zw, visibleIDs, masked
}

func countMask(allowed []bool) MaskStats {
	stats := MaskStats{TotalPixels: len(allowed)}
	for _, ok := range allowed {
		if ok {
			stats.AllowedPixels++
		} else {
			stats.MaskedPixels++
		}
	}
	return stats
}

func round4(v float64) float64 {
	return float64(int(v*10000+0.5)) / 10000
}

func (s *Service) saveScreenshot(data []byte) (string, error) {
	dir := s.cfg.Screenshot.OutputDir
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	s.cleanupScreenshots(dir)
	name := fmt.Sprintf("shot-%d-%s.png", s.now().UnixMilli(), randomSuffix())
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", err
	}
	return path, nil
}

func (s *Service) cleanupScreenshots(dir string) {
	ttl := time.Duration(s.cfg.Screenshot.TempTTLMs) * time.Millisecond
	if ttl <= 0 {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := s.now().Add(-ttl)
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "shot-") || !strings.HasSuffix(e.Name(), ".png") {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil || info.ModTime().After(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(dir, e.Name()))
	}
}

func (s *Service) MouseClick(rawArgs map[string]any) (ClickResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.CheckEstop(); err != nil {
		return ClickResult{}, err
	}
	args, err := ParseMouseClickArgs(rawArgs)
	if err != nil {
		return ClickResult{}, err
	}
	if !s.limiter.Allow(s.now()) {
		s.auditRec("desktop.mouse_click", "denied", "denied", ReasonLocalRateLimited, nil)
		return ClickResult{}, Err(ReasonLocalRateLimited, "")
	}
	target, sx, sy, err := s.precheckClick(args)
	if err != nil {
		s.auditRec("desktop.mouse_click", "denied", "denied", ReasonCode(err), map[string]any{"window_id": args.WindowID})
		return ClickResult{}, err
	}
	if err := s.plat.Click(sx, sy, args.Button, args.Count); err != nil {
		s.auditRec("desktop.mouse_click", "allowed", "failed", ReasonCode(err), map[string]any{"window_id": args.WindowID})
		return ClickResult{}, Err(ReasonDesktopUnavailable, "input injection failed")
	}
	out := ClickResult{
		WindowID: target.WindowID, PID: target.PID, ScreenX: sx, ScreenY: sy, RelX: args.X, RelY: args.Y,
		Button: args.Button, Count: args.Count, ExeSHA256: target.ExeSHA256,
		ProcessStartTimeMs: target.StartTimeMs, SnapshotDigest: target.SnapshotHash,
	}
	s.auditRec("desktop.mouse_click", "allowed", "succeeded", "", map[string]any{
		"window_id": target.WindowID, "pid": target.PID, "x": sx, "y": sy, "button": args.Button, "count": args.Count,
		"snapshot_digest": target.SnapshotHash,
	})
	return out, nil
}

func (s *Service) TypeText(rawArgs map[string]any) (TypeTextResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.CheckEstop(); err != nil {
		return TypeTextResult{}, err
	}
	args, err := ParseTypeTextArgs(rawArgs)
	if err != nil {
		s.auditRec("desktop.type_text", "denied", "denied", ReasonCode(err), nil)
		return TypeTextResult{}, err
	}
	if !s.limiter.Allow(s.now()) {
		s.auditRec("desktop.type_text", "denied", "denied", ReasonLocalRateLimited, nil)
		return TypeTextResult{}, Err(ReasonLocalRateLimited, "")
	}
	target, err := s.precheckTypeText(args)
	if err != nil {
		s.auditRec("desktop.type_text", "denied", "denied", ReasonCode(err), map[string]any{"window_id": args.WindowID})
		return TypeTextResult{}, err
	}
	if err := s.plat.TypeText(args.Text); err != nil {
		s.auditRec("desktop.type_text", "allowed", "failed", ReasonCode(err), map[string]any{"window_id": args.WindowID})
		return TypeTextResult{}, Err(ReasonDesktopUnavailable, "input injection failed")
	}
	textSum := sha256.Sum256([]byte(args.Text))
	out := TypeTextResult{
		WindowID: target.WindowID, PID: target.PID, Chars: len([]rune(args.Text)),
		TextSHA256: "sha256:" + hex.EncodeToString(textSum[:]), ExeSHA256: target.ExeSHA256,
		ProcessStartTimeMs: target.StartTimeMs, SnapshotDigest: target.SnapshotHash,
	}
	s.auditRec("desktop.type_text", "allowed", "succeeded", "", map[string]any{
		"window_id": target.WindowID, "pid": target.PID, "chars": out.Chars,
		"text_sha256": out.TextSHA256, "snapshot_digest": target.SnapshotHash,
	})
	return out, nil
}

func (s *Service) Precheck(tool string, rawArgs map[string]any) error {
	switch tool {
	case "desktop.mouse_click":
		args, err := ParseMouseClickArgs(rawArgs)
		if err != nil {
			return err
		}
		_, _, _, err = s.precheckClick(args)
		return err
	case "desktop.type_text":
		args, err := ParseTypeTextArgs(rawArgs)
		if err != nil {
			return err
		}
		_, err = s.precheckTypeText(args)
		return err
	case "desktop.window_list", "desktop.process_list", "desktop.screenshot":
		return nil
	default:
		return Err(ReasonInvalidParams, "unsupported desktop tool")
	}
}

func (s *Service) precheckClick(args MouseClickArgs) (WindowTarget, int, int, error) {
	hashes, err := s.currentHashes()
	if err != nil {
		return WindowTarget{}, 0, 0, err
	}
	res, err := s.newResolver()
	if err != nil {
		return WindowTarget{}, 0, 0, err
	}
	raws, err := s.rawWindows()
	if err != nil {
		return WindowTarget{}, 0, 0, err
	}
	target, err := s.resolveWindow(args.WindowID, raws, res, hashes)
	if err != nil {
		return WindowTarget{}, 0, 0, err
	}
	client := target.Raw.ClientRect
	if args.X >= client.W || args.Y >= client.H {
		return WindowTarget{}, 0, 0, Err(ReasonRegionViolation, "click outside target client area")
	}
	if !s.displayAllowed(target.Raw.Rect) {
		return WindowTarget{}, 0, 0, Err(ReasonRegionViolation, "display not allowed")
	}
	if err := s.checkSnapshot(args.SnapshotDigest, target); err != nil {
		return WindowTarget{}, 0, 0, err
	}
	if s.plat.SecureDesktop() {
		return WindowTarget{}, 0, 0, Err(ReasonSecureDesktopActive, "")
	}
	sx, sy := client.X+args.X, client.Y+args.Y
	top, err := s.plat.WindowAtRoot(sx, sy)
	if err != nil || top != target.Handle {
		return WindowTarget{}, 0, 0, Err(ReasonTargetNotAllowed, "target point is not topmost allowed window")
	}
	return target, sx, sy, nil
}

func (s *Service) precheckTypeText(args TypeTextArgs) (WindowTarget, error) {
	hashes, err := s.currentHashes()
	if err != nil {
		return WindowTarget{}, err
	}
	res, err := s.newResolver()
	if err != nil {
		return WindowTarget{}, err
	}
	raws, err := s.rawWindows()
	if err != nil {
		return WindowTarget{}, err
	}
	target, err := s.resolveWindow(args.WindowID, raws, res, hashes)
	if err != nil {
		return WindowTarget{}, err
	}
	if !s.displayAllowed(target.Raw.Rect) {
		return WindowTarget{}, Err(ReasonRegionViolation, "display not allowed")
	}
	if err := s.checkSnapshot(args.SnapshotDigest, target); err != nil {
		return WindowTarget{}, err
	}
	if s.plat.SecureDesktop() {
		return WindowTarget{}, Err(ReasonSecureDesktopActive, "")
	}
	fg, err := s.plat.ForegroundWindow()
	if err != nil || fg != target.Handle {
		return WindowTarget{}, Err(ReasonWindowNotForeground, "target window is not foreground")
	}
	return target, nil
}

func (s *Service) checkSnapshot(expected string, target WindowTarget) error {
	if expected == "" {
		return nil
	}
	if !strings.EqualFold(strings.TrimSpace(expected), target.SnapshotHash) {
		return Err(ReasonWindowChanged, "")
	}
	return nil
}

func randomSuffix() string {
	raw := make([]byte, 4)
	_, _ = rand.Read(raw)
	return hex.EncodeToString(raw)
}
