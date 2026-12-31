package scaffold

const uiDesktopServiceGo = `package anchor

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
	DesktopDefaultWindowListLimit  = 100
	DesktopMaxWindowListLimit      = 200
	DesktopDefaultProcessListLimit = 50
	DesktopMaxProcessListLimit     = 200
	DesktopMaxMaskedRegions        = 24
)

type DesktopOptions struct {
	Platform DesktopPlatform
	HashFile func(string) (string, error)
	Now      func() time.Time
	Audit    *DesktopAuditLog
}

type DesktopService struct {
	cfg      DesktopConfig
	plat     DesktopPlatform
	hashFile func(string) (string, error)
	now      func() time.Time
	verified []DesktopVerifiedProcess
	audit    *DesktopAuditLog
	mu       sync.Mutex
}

type desktopProcResolver struct {
	plat   DesktopPlatform
	basics map[int]DesktopProcessBasic
	infos  map[int]DesktopProcessInfo
}

func NewDesktopService(cfg DesktopConfig, opts DesktopOptions) (*DesktopService, error) {
	norm, err := cfg.Normalize()
	if err != nil {
		return nil, err
	}
	if !norm.Enabled {
		return nil, errors.New("desktop: desktop.enabled is false")
	}
	plat := opts.Platform
	if plat == nil {
		plat = desktopNewPlatform()
	}
	hashFile := opts.HashFile
	if hashFile == nil {
		hashFile = DesktopHashFile
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	verified, err := desktopVerifyWhitelist(norm, hashFile)
	if err != nil {
		return nil, err
	}
	return &DesktopService{
		cfg: norm, plat: plat, hashFile: hashFile, now: nowFn, verified: verified, audit: opts.Audit,
	}, nil
}

func (s *DesktopService) Config() DesktopConfig {
	return s.cfg
}

func (s *DesktopService) CheckEstop() error {
	if desktopEstopLatched(s.cfg.DesktopEstop.LatchFile) {
		return desktopErr(DesktopReasonLocalEstop, "desktop emergency stop latch is engaged")
	}
	return nil
}

func (s *DesktopService) auditRec(tool, decision, outcome, reason string, extra map[string]any) {
	if s.audit == nil {
		return
	}
	rec := map[string]any{
		"component": "anchor-mcp", "tool": tool, "decision": decision,
		"outcome": outcome, "reason": reason, "ts_ms": s.now().UnixMilli(),
	}
	for k, v := range extra {
		rec[k] = v
	}
	_ = s.audit.Append(rec)
}

func (s *DesktopService) currentHashes() (map[string]string, error) {
	hashes := map[string]string{}
	for _, v := range s.verified {
		h, err := s.hashFile(v.Allowed.ExePath)
		if err != nil {
			return nil, desktopErr(DesktopReasonProcessNotAllowed, "whitelist exe unreadable")
		}
		if !strings.EqualFold(h, v.Allowed.SHA256) {
			return nil, desktopErr(DesktopReasonProcessNotAllowed, "whitelist exe hash mismatch")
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

func (s *DesktopService) newResolver() (*desktopProcResolver, error) {
	procs, err := s.plat.Processes()
	if err != nil {
		return nil, desktopErr(DesktopReasonDesktopUnavailable, "process snapshot failed")
	}
	basics := make(map[int]DesktopProcessBasic, len(procs))
	for _, p := range procs {
		basics[p.PID] = p
	}
	return &desktopProcResolver{plat: s.plat, basics: basics, infos: map[int]DesktopProcessInfo{}}, nil
}

func (r *desktopProcResolver) info(pid int) (DesktopProcessInfo, bool) {
	if pi, ok := r.infos[pid]; ok {
		return pi, pi.PID != 0
	}
	b, ok := r.basics[pid]
	if !ok {
		return DesktopProcessInfo{}, false
	}
	pi := DesktopProcessInfo{PID: b.PID, ParentPID: b.ParentPID, Name: b.Name}
	if d, err := r.plat.ProcessDetail(pid); err == nil {
		pi.ExePath = DesktopCanonicalPath(d.ExePath)
		pi.StartTimeMs = d.StartTimeMs
		pi.SessionID = d.SessionID
	}
	r.infos[pid] = pi
	return pi, true
}

func (r *desktopProcResolver) chain(pid int) []DesktopProcessInfo {
	chain := make([]DesktopProcessInfo, 0, 4)
	seen := map[int]bool{}
	cur := pid
	for len(chain) < desktopMaxTreeDepth && !seen[cur] {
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

func (s *DesktopService) ownerOf(pid int, res *desktopProcResolver, hashes map[string]string) (string, []DesktopProcessInfo, bool) {
	chain := res.chain(pid)
	if len(chain) == 0 {
		return "", nil, false
	}
	owner, ok := desktopResolveOwnerChain(s.verified, chain, hashes)
	return owner, chain, ok
}

func (s *DesktopService) rawWindows() ([]DesktopRawWindow, error) {
	raws, err := s.plat.ListWindows()
	if err != nil {
		return nil, desktopErr(DesktopReasonDesktopUnavailable, "window enumeration failed")
	}
	return raws, nil
}

func (s *DesktopService) displayAllowed(rect DesktopRect) bool {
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

func (s *DesktopService) resolveWindow(windowID string, raw []DesktopRawWindow, res *desktopProcResolver, hashes map[string]string) (DesktopRawWindow, string, string, int64, string, error) {
	handle, err := DesktopParseWindowID(windowID)
	if err != nil {
		return DesktopRawWindow{}, "", "", 0, "", desktopErr(DesktopReasonInvalidParams, err.Error())
	}
	var found *DesktopRawWindow
	for i := range raw {
		if raw[i].Handle == handle {
			found = &raw[i]
			break
		}
	}
	if found == nil {
		return DesktopRawWindow{}, "", "", 0, "", desktopErr(DesktopReasonWindowUnowned, "window not found")
	}
	owner, chain, ok := s.ownerOf(found.PID, res, hashes)
	if !ok {
		return DesktopRawWindow{}, "", "", 0, "", desktopErr(DesktopReasonProcessNotAllowed, "")
	}
	if found.Minimized || !found.Visible || found.Cloaked {
		return DesktopRawWindow{}, "", "", 0, "", desktopErr(DesktopReasonWindowNotVisible, "")
	}
	top := chain[0]
	return *found, owner, hashes[top.ExePath], top.StartTimeMs, top.Name, nil
}

func (s *DesktopService) snapshotOf(handle uint64, pid int, startMs int64, exeHash string, w DesktopRawWindow) string {
	return DesktopWindowSnapshotDigest(DesktopFormatWindowID(handle), pid, startMs, exeHash, w.Title, w.Rect, w.ClientRect)
}

func (s *DesktopService) WindowList(rawArgs map[string]any) (DesktopWindowListResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.CheckEstop(); err != nil {
		return DesktopWindowListResult{}, err
	}
	args, err := desktopParseWindowListArgs(rawArgs)
	if err != nil {
		return DesktopWindowListResult{}, err
	}
	hashes, err := s.currentHashes()
	if err != nil {
		return DesktopWindowListResult{}, err
	}
	limit := args.Limit
	if limit == 0 {
		limit = DesktopDefaultWindowListLimit
	}
	if limit > DesktopMaxWindowListLimit {
		limit = DesktopMaxWindowListLimit
	}
	res, err := s.newResolver()
	if err != nil {
		return DesktopWindowListResult{}, err
	}
	raws, err := s.rawWindows()
	if err != nil {
		return DesktopWindowListResult{}, err
	}
	fg, _ := s.plat.ForegroundWindow()
	out := DesktopWindowListResult{Windows: []DesktopWindowInfo{}}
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
		title := DesktopTruncateTitle(w.Title, 120)
		out.Windows = append(out.Windows, DesktopWindowInfo{
			WindowID: DesktopFormatWindowID(w.Handle), PID: w.PID, ProcessName: top.Name, ExePath: top.ExePath,
			ExeSHA256: exeHash, ProcessStartTimeMs: top.StartTimeMs, OwnerID: owner,
			Title: title, TitleDigest: DesktopTitleDigest(w.Title), Rect: w.Rect.Array(), ClientRect: w.ClientRect.Array(),
			Display: s.plat.DisplayIndex(w.Rect), Foreground: w.Handle == fg, Minimized: w.Minimized,
			SnapshotDigest: s.snapshotOf(w.Handle, w.PID, top.StartTimeMs, exeHash, w),
		})
	}
	s.auditRec("desktop.window_list", "allowed", "succeeded", "", map[string]any{"count": out.Count})
	return out, nil
}

func (s *DesktopService) ProcessList(rawArgs map[string]any) (DesktopProcessListResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.CheckEstop(); err != nil {
		return DesktopProcessListResult{}, err
	}
	args, err := desktopParseProcessListArgs(rawArgs)
	if err != nil {
		return DesktopProcessListResult{}, err
	}
	hashes, err := s.currentHashes()
	if err != nil {
		return DesktopProcessListResult{}, err
	}
	limit := args.Limit
	if limit == 0 {
		limit = DesktopDefaultProcessListLimit
	}
	if limit > DesktopMaxProcessListLimit {
		limit = DesktopMaxProcessListLimit
	}
	res, err := s.newResolver()
	if err != nil {
		return DesktopProcessListResult{}, err
	}
	out := DesktopProcessListResult{Processes: []DesktopProcessEntry{}}
	basics := make([]DesktopProcessBasic, 0, len(res.basics))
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
		out.Processes = append(out.Processes, DesktopProcessEntry{
			PID: b.PID, ParentPID: b.ParentPID, ProcessName: top.Name, ExePath: top.ExePath,
			ExeSHA256: hashes[top.ExePath], ProcessStartTimeMs: top.StartTimeMs, SessionID: top.SessionID,
			OwnerID: owner, Role: role,
		})
	}
	s.auditRec("desktop.process_list", "allowed", "succeeded", "", map[string]any{"count": out.Count})
	return out, nil
}

func (s *DesktopService) Screenshot(rawArgs map[string]any) (DesktopScreenshotResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.validateScreenshotRequest(rawArgs); err != nil {
		return DesktopScreenshotResult{}, err
	}
	args, err := desktopParseScreenshotArgs(rawArgs)
	if err != nil {
		return DesktopScreenshotResult{}, err
	}
	hashes, err := s.currentHashes()
	if err != nil {
		return DesktopScreenshotResult{}, err
	}
	res, err := s.newResolver()
	if err != nil {
		return DesktopScreenshotResult{}, err
	}
	raws, err := s.rawWindows()
	if err != nil {
		return DesktopScreenshotResult{}, err
	}
	var targetHandle uint64
	targetSet := false
	if args.WindowID != "" {
		if _, _, _, _, _, err := s.resolveWindow(args.WindowID, raws, res, hashes); err != nil {
			s.auditRec("desktop.screenshot", "denied", "denied", desktopReasonCode(err), map[string]any{"window_id": args.WindowID})
			return DesktopScreenshotResult{}, err
		}
		targetHandle, _ = DesktopParseWindowID(args.WindowID)
		targetSet = true
	}
	zw, visibleIDs, maskedRegions := s.classifyWindows(raws, res, hashes, targetHandle, targetSet)
	img, origin, err := s.plat.CaptureScreen()
	if err != nil || img == nil {
		return DesktopScreenshotResult{}, desktopErr(DesktopReasonDesktopUnavailable, "screen capture failed")
	}
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	allowed := desktopAllowedMask(width, height, origin, zw)
	if desktopCountMask(allowed).AllowedPixels == 0 {
		return DesktopScreenshotResult{}, desktopErr(DesktopReasonWindowNotVisible, "no allowed window visible")
	}
	policy := s.cfg.Screenshot.OutsidePolicy
	img, stats, err := s.applyScreenshotPolicy(img, allowed, width, height, policy)
	if err != nil {
		return DesktopScreenshotResult{}, err
	}
	img = desktopDownscale(img, s.cfg.Screenshot.MaxPixels)
	path, digest, size, err := s.encodeAndStorePNG(img)
	if err != nil {
		return DesktopScreenshotResult{}, err
	}
	out := DesktopScreenshotResult{
		ImageRef: path, SHA256: digest,
		Width: img.Bounds().Dx(), Height: img.Bounds().Dy(), Bytes: size, Format: "png",
		Policy: policy, MaskStrength: s.cfg.Screenshot.MaskStrength,
		VisibleWindowIDs: visibleIDs, MaskedRegions: maskedRegions,
		MaskedRatio: desktopRound4(stats.MaskedRatio()), CapturedAtMs: s.now().UnixMilli(),
	}
	s.auditRec("desktop.screenshot", "allowed", "succeeded", "", map[string]any{
		"sha256": out.SHA256, "width": out.Width, "height": out.Height, "masked_ratio": out.MaskedRatio,
		"policy": policy, "visible_windows": len(visibleIDs),
	})
	return out, nil
}

func (s *DesktopService) validateScreenshotRequest(rawArgs map[string]any) error {
	if err := s.CheckEstop(); err != nil {
		return err
	}
	if _, err := desktopParseScreenshotArgs(rawArgs); err != nil {
		return err
	}
	if s.plat.SecureDesktop() {
		return desktopErr(DesktopReasonSecureDesktopActive, "")
	}
	return nil
}

func (s *DesktopService) applyScreenshotPolicy(img *image.RGBA, allowed []bool, width, height int, policy string) (*image.RGBA, DesktopMaskStats, error) {
	stats := desktopCountMask(allowed)
	if policy == "crop" {
		bounds := desktopAllowedBounds(width, height, allowed)
		if bounds.Empty() {
			return nil, stats, desktopErr(DesktopReasonWindowNotVisible, "no allowed window visible")
		}
		cropped, err := desktopCropAllowed(img, allowed, bounds)
		if err != nil {
			return nil, stats, desktopErr(DesktopReasonWindowNotVisible, "no allowed window visible")
		}
		return cropped, stats, nil
	}
	masked, mstats := desktopMaskMosaic(img, allowed, s.cfg.Screenshot.MaskStrength)
	return masked, mstats, nil
}

func (s *DesktopService) encodeAndStorePNG(img *image.RGBA) (string, string, int, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", "", 0, desktopErr(DesktopReasonDesktopUnavailable, "png encode failed")
	}
	path, err := s.saveScreenshot(buf.Bytes())
	if err != nil {
		return "", "", 0, desktopErr(DesktopReasonDesktopUnavailable, "screenshot store failed")
	}
	sum := sha256.Sum256(buf.Bytes())
	return path, "sha256:" + hex.EncodeToString(sum[:]), buf.Len(), nil
}

func (s *DesktopService) classifyWindows(raws []DesktopRawWindow, res *desktopProcResolver, hashes map[string]string, targetHandle uint64, targetSet bool) ([]DesktopZWindow, []string, []DesktopMaskedRegion) {
	zw := make([]DesktopZWindow, 0, len(raws))
	visibleIDs := []string{}
	masked := []DesktopMaskedRegion{}
	for _, w := range raws {
		if !w.Visible || w.Minimized || w.Cloaked || w.Rect.Empty() {
			continue
		}
		_, _, ok := s.ownerOf(w.PID, res, hashes)
		allowed := ok && s.displayAllowed(w.Rect) && (!targetSet || w.Handle == targetHandle)
		zw = append(zw, DesktopZWindow{Handle: w.Handle, Allowed: allowed, Rect: w.Rect})
		if allowed {
			visibleIDs = append(visibleIDs, DesktopFormatWindowID(w.Handle))
		} else if len(masked) < DesktopMaxMaskedRegions {
			masked = append(masked, DesktopMaskedRegion{Rect: w.Rect.Array()})
		}
	}
	return zw, visibleIDs, masked
}

func (s *DesktopService) saveScreenshot(data []byte) (string, error) {
	dir := s.cfg.Screenshot.OutputDir
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	s.cleanupScreenshots(dir)
	name := fmt.Sprintf("shot-%d-%s.png", s.now().UnixMilli(), desktopRandomSuffix())
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", err
	}
	return path, nil
}

func (s *DesktopService) cleanupScreenshots(dir string) {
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

func desktopRound4(v float64) float64 {
	return float64(int(v*10000+0.5)) / 10000
}

func desktopRandomSuffix() string {
	raw := make([]byte, 4)
	_, _ = rand.Read(raw)
	return hex.EncodeToString(raw)
}
`
