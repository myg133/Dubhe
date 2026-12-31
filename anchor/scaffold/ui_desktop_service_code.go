package scaffold

const uiDesktopServiceGo = `package anchor

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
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
	desktopScreenshotMaxAttempts   = 2
)

type DesktopOptions struct {
	Platform        DesktopPlatform
	HashFile        func(string) (string, error)
	Now             func() time.Time
	Audit           *DesktopAuditLog
	VerifySignature func(path, subject string) error
}

type DesktopService struct {
	cfg             DesktopConfig
	plat            DesktopPlatform
	hashFile        func(string) (string, error)
	verifySignature func(path, subject string) error
	now             func() time.Time
	verified        []DesktopVerifiedProcess
	audit           *DesktopAuditLog
	rateHits        []time.Time
	rootPinned      map[string]map[int]int64
	mu              sync.Mutex
}

type desktopProcResolver struct {
	plat           DesktopPlatform
	basics         map[int]DesktopProcessBasic
	infos          map[int]DesktopProcessInfo
	anchorSession  int
	anchorSecurity DesktopProcessSecurity
}

func desktopAuditInit(audit *DesktopAuditLog, now time.Time, reason string) error {
	if audit == nil {
		return nil
	}
	rec := map[string]any{
		"component": "anchor-mcp", "tool": "desktop.init", "decision": "denied",
		"outcome": "denied", "reason": reason, "ts_ms": now.UnixMilli(),
	}
	if err := audit.Append(rec); err != nil {
		return desktopErr(DesktopReasonLocalAuditFailed, "")
	}
	return nil
}

func NewDesktopService(cfg DesktopConfig, opts DesktopOptions) (*DesktopService, error) {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	auditLog := opts.Audit
	if auditLog == nil && strings.TrimSpace(cfg.AuditFile) != "" {
		auditLog = NewDesktopAuditLog(cfg.AuditFile)
	}
	failInit := func(reason string) (*DesktopService, error) {
		if err := desktopAuditInit(auditLog, nowFn(), reason); err != nil {
			return nil, err
		}
		return nil, desktopErr(reason, "")
	}
	norm, err := cfg.Normalize()
	if err != nil {
		return failInit(DesktopReasonDesktopUnavailable)
	}
	if !norm.Enabled {
		return failInit(DesktopReasonDesktopUnavailable)
	}
	if auditLog == nil && strings.TrimSpace(norm.AuditFile) != "" {
		auditLog = NewDesktopAuditLog(norm.AuditFile)
	}
	plat := opts.Platform
	if plat == nil {
		plat = desktopNewPlatform()
	}
	hashFile := opts.HashFile
	if hashFile == nil {
		hashFile = DesktopHashFile
	}
	verify := opts.VerifySignature
	if verify == nil {
		verify = desktopDefaultSignatureVerifier
	}
	verified, err := desktopVerifyWhitelist(norm, hashFile)
	if err != nil {
		return failInit(DesktopReasonProcessNotAllowed)
	}
	svc := &DesktopService{
		cfg: norm, plat: plat, hashFile: hashFile, verifySignature: verify,
		now: nowFn, verified: verified, audit: auditLog, rootPinned: map[string]map[int]int64{},
	}
	if _, err := svc.currentHashes(); err != nil {
		reason := desktopReasonCode(err)
		if reason == "" || reason == "error" {
			reason = DesktopReasonProcessNotAllowed
		}
		return failInit(reason)
	}
	return svc, nil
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

func (s *DesktopService) rateAllow(now time.Time) bool {
	limit := s.cfg.LocalRateLimit.PerMinute
	if limit <= 0 {
		limit = DesktopDefaultRatePerMinute
	}
	cutoff := now.Add(-time.Minute)
	kept := s.rateHits[:0]
	for _, t := range s.rateHits {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	s.rateHits = kept
	if len(s.rateHits) >= limit {
		return false
	}
	s.rateHits = append(s.rateHits, now)
	return true
}

func (s *DesktopService) appendAudit(rec map[string]any) error {
	if s.audit == nil {
		return nil
	}
	if err := s.audit.Append(rec); err != nil {
		return desktopErr(DesktopReasonLocalAuditFailed, "")
	}
	return nil
}

func (s *DesktopService) auditResult(tool string, err error, extra map[string]any) error {
	rec := map[string]any{
		"component": "anchor-mcp", "tool": tool, "ts_ms": s.now().UnixMilli(),
	}
	for k, v := range extra {
		rec[k] = v
	}
	if err != nil {
		reason := desktopReasonCode(err)
		if reason == "" {
			reason = "error"
		}
		rec["decision"] = "denied"
		rec["outcome"] = "denied"
		rec["reason"] = reason
		if aerr := s.appendAudit(rec); aerr != nil {
			return aerr
		}
		return err
	}
	rec["decision"] = "allowed"
	rec["outcome"] = "succeeded"
	rec["reason"] = ""
	return s.appendAudit(rec)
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
		if err := desktopVerifyOneSignature(v.Allowed.ExePath, v.Allowed.Signature, s.verifySignature); err != nil {
			return nil, desktopErr(DesktopReasonProcessNotAllowed, "")
		}
		hashes[v.CanonicalPath] = strings.ToLower(h)
		for _, ch := range v.CanonicalChildren {
			hc, cerr := s.hashFile(ch.Child.ExePath)
			if cerr != nil || !strings.EqualFold(hc, ch.Child.SHA256) {
				return nil, desktopErr(DesktopReasonProcessNotAllowed, "")
			}
			if err := desktopVerifyOneSignature(ch.Child.ExePath, ch.Child.Signature, s.verifySignature); err != nil {
				return nil, desktopErr(DesktopReasonProcessNotAllowed, "")
			}
			hashes[ch.CanonicalPath] = strings.ToLower(hc)
		}
	}
	return hashes, nil
}

func (s *DesktopService) newResolver() (*desktopProcResolver, error) {
	procs, err := s.plat.Processes()
	if err != nil {
		return nil, desktopErr(DesktopReasonDesktopUnavailable, "process snapshot failed")
	}
	session, err := s.plat.CurrentSessionID()
	if err != nil || session <= 0 {
		return nil, desktopErr(DesktopReasonDesktopUnavailable, "session query failed")
	}
	sec, err := s.plat.CurrentSecurity()
	if err != nil || sec.UserSID == "" || sec.IntegrityLevel == "" {
		return nil, desktopErr(DesktopReasonDesktopUnavailable, "security query failed")
	}
	basics := make(map[int]DesktopProcessBasic, len(procs))
	for _, p := range procs {
		basics[p.PID] = p
	}
	return &desktopProcResolver{plat: s.plat, basics: basics, infos: map[int]DesktopProcessInfo{}, anchorSession: session, anchorSecurity: sec}, nil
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
		pi.UserSID = d.UserSID
		pi.IntegrityLevel = d.IntegrityLevel
		pi.Elevated = d.Elevated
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

func (s *DesktopService) ownerOfMatch(pid int, res *desktopProcResolver, hashes map[string]string) (DesktopOwnerMatch, []DesktopProcessInfo, error) {
	chain := res.chain(pid)
	if len(chain) == 0 {
		return DesktopOwnerMatch{}, nil, desktopErr(DesktopReasonProcessNotAllowed, "")
	}
	match, err := desktopResolveOwnerChain(s.verified, chain, hashes, res.anchorSession, res.anchorSecurity)
	if err != nil {
		return DesktopOwnerMatch{}, chain, err
	}
	if !s.pinRootInstance(match, res) {
		return DesktopOwnerMatch{}, chain, desktopErr(DesktopReasonProcessNotAllowed, "")
	}
	return match, chain, nil
}

func (s *DesktopService) ownerOf(pid int, res *desktopProcResolver, hashes map[string]string) (string, []DesktopProcessInfo, error) {
	match, chain, err := s.ownerOfMatch(pid, res, hashes)
	if err != nil {
		return "", chain, err
	}
	return match.OwnerID, chain, nil
}

func (s *DesktopService) pinnedRootAlive(res *desktopProcResolver, pid int, start int64) bool {
	if _, ok := res.basics[pid]; !ok {
		return false
	}
	info, ok := res.info(pid)
	if !ok || info.PID == 0 {
		return false
	}
	return info.StartTimeMs > 0 && info.StartTimeMs == start
}

func (s *DesktopService) pruneRootInstances(res *desktopProcResolver) {
	for owner, instances := range s.rootPinned {
		for pid, start := range instances {
			if !s.pinnedRootAlive(res, pid, start) {
				delete(instances, pid)
			}
		}
		if len(instances) == 0 {
			delete(s.rootPinned, owner)
		}
	}
}

func (s *DesktopService) pinRootInstance(match DesktopOwnerMatch, res *desktopProcResolver) bool {
	if match.OwnerID == "" || match.RootPID <= 0 || match.RootStartMs <= 0 {
		return false
	}
	s.pruneRootInstances(res)
	for owner, instances := range s.rootPinned {
		if owner == match.OwnerID {
			continue
		}
		if _, taken := instances[match.RootPID]; taken {
			return false
		}
	}
	pinned := s.rootPinned[match.OwnerID]
	if pinned == nil {
		pinned = map[int]int64{}
	}
	if start, ok := pinned[match.RootPID]; ok {
		return start == match.RootStartMs
	}
	maxInstances := desktopAllowedMaxInstances(s.verified, match.OwnerID)
	if maxInstances > 0 && len(pinned) >= maxInstances {
		return false
	}
	total := 0
	for _, instances := range s.rootPinned {
		total += len(instances)
	}
	if total >= 256 {
		return false
	}
	pinned[match.RootPID] = match.RootStartMs
	s.rootPinned[match.OwnerID] = pinned
	return true
}

func (s *DesktopService) rawWindows() ([]DesktopRawWindow, error) {
	raws, err := s.plat.ListWindows()
	if err != nil {
		return nil, desktopErr(DesktopReasonDesktopUnavailable, "window enumeration failed")
	}
	return raws, nil
}

func (s *DesktopService) effectiveAllowedDisplays() []int {
	if len(s.cfg.RegionLock.AllowDisplays) == 0 {
		return []int{1}
	}
	return append([]int(nil), s.cfg.RegionLock.AllowDisplays...)
}

func (s *DesktopService) allowedDisplayRects() []DesktopRect {
	all := s.plat.Displays()
	allowed := s.effectiveAllowedDisplays()
	out := make([]DesktopRect, 0, len(allowed))
	for _, id := range allowed {
		if id >= 1 && id <= len(all) && !all[id-1].Empty() {
			out = append(out, all[id-1])
		}
	}
	return out
}

func (s *DesktopService) displayAllowed(rect DesktopRect) bool {
	if rect.Empty() {
		return false
	}
	return desktopRectIntersectsAny(rect, s.allowedDisplayRects())
}

func desktopDisplayIndex(displays []DesktopRect, r DesktopRect) int {
	if r.Empty() {
		return 0
	}
	cx, cy := r.Center()
	for i, d := range displays {
		if d.Contains(cx, cy) {
			return i + 1
		}
	}
	if len(displays) > 0 {
		return 1
	}
	return 0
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
	owner, chain, oerr := s.ownerOf(found.PID, res, hashes)
	if oerr != nil {
		return DesktopRawWindow{}, "", "", 0, "", oerr
	}
	if found.Minimized || !found.Visible || found.Cloaked {
		return DesktopRawWindow{}, "", "", 0, "", desktopErr(DesktopReasonWindowNotVisible, "")
	}
	if !s.displayAllowed(found.Rect) {
		return DesktopRawWindow{}, "", "", 0, "", desktopErr(DesktopReasonRegionViolation, "window outside allowed displays")
	}
	top := chain[0]
	return *found, owner, hashes[top.ExePath], top.StartTimeMs, top.Name, nil
}

func (s *DesktopService) snapshotOf(handle uint64, pid int, startMs int64, exeHash string, w DesktopRawWindow) string {
	return DesktopWindowSnapshotDigest(DesktopFormatWindowID(handle), pid, startMs, exeHash, w.Title, w.Rect, w.ClientRect)
}

func (s *DesktopService) WindowList(rawArgs map[string]any) (out DesktopWindowListResult, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	extra := desktopAuditArgs(rawArgs)
	defer func() {
		if aerr := s.auditResult("desktop.window_list", err, extra); aerr != nil {
			out = DesktopWindowListResult{}
			err = aerr
		}
	}()
	if err = s.CheckEstop(); err != nil {
		return out, err
	}
	args, err := desktopParseWindowListArgs(rawArgs)
	if err != nil {
		return out, err
	}
	if !s.rateAllow(s.now()) {
		return out, desktopErr(DesktopReasonLocalRateLimited, "")
	}
	if s.plat.SecureDesktop() {
		return out, desktopErr(DesktopReasonSecureDesktopActive, "")
	}
	hashes, err := s.currentHashes()
	if err != nil {
		return out, err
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
		return out, err
	}
	raws, err := s.rawWindows()
	if err != nil {
		return out, err
	}
	displays := s.plat.Displays()
	fg, _ := s.plat.ForegroundWindow()
	out = DesktopWindowListResult{Windows: []DesktopWindowInfo{}}
	for _, w := range raws {
		if w.Cloaked || (!w.Visible && !w.Minimized) {
			continue
		}
		owner, chain, oerr := s.ownerOf(w.PID, res, hashes)
		if oerr != nil {
			continue
		}
		if !s.displayAllowed(w.Rect) {
			continue
		}
		out.Count++
		if len(out.Windows) >= limit {
			out.Truncated = true
			continue
		}
		top := chain[0]
		exeHash := hashes[top.ExePath]
		out.Windows = append(out.Windows, DesktopWindowInfo{
			WindowID: DesktopFormatWindowID(w.Handle), PID: w.PID, ProcessName: top.Name,
			ExeName: DesktopBaseName(top.ExePath), ExePathDigest: DesktopPathDigest(top.ExePath),
			ExeSHA256: exeHash, ProcessStartTimeMs: top.StartTimeMs, OwnerID: owner,
			TitleSummary: DesktopTruncateTitle(w.Title, 48), TitleDigest: DesktopTitleDigest(w.Title),
			Rect: w.Rect.Array(), ClientRect: w.ClientRect.Array(),
			Display: desktopDisplayIndex(displays, w.Rect), Foreground: w.Handle == fg, Minimized: w.Minimized,
			SnapshotDigest: s.snapshotOf(w.Handle, w.PID, top.StartTimeMs, exeHash, w),
		})
	}
	extra["count"] = out.Count
	return out, nil
}

func (s *DesktopService) ProcessList(rawArgs map[string]any) (out DesktopProcessListResult, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	extra := desktopAuditArgs(rawArgs)
	defer func() {
		if aerr := s.auditResult("desktop.process_list", err, extra); aerr != nil {
			out = DesktopProcessListResult{}
			err = aerr
		}
	}()
	if err = s.CheckEstop(); err != nil {
		return out, err
	}
	args, err := desktopParseProcessListArgs(rawArgs)
	if err != nil {
		return out, err
	}
	if !s.rateAllow(s.now()) {
		return out, desktopErr(DesktopReasonLocalRateLimited, "")
	}
	if s.plat.SecureDesktop() {
		return out, desktopErr(DesktopReasonSecureDesktopActive, "")
	}
	hashes, err := s.currentHashes()
	if err != nil {
		return out, err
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
		return out, err
	}
	out = DesktopProcessListResult{Processes: []DesktopProcessEntry{}}
	basics := make([]DesktopProcessBasic, 0, len(res.basics))
	for _, b := range res.basics {
		basics = append(basics, b)
	}
	sort.Slice(basics, func(i, j int) bool { return basics[i].PID < basics[j].PID })
	for _, b := range basics {
		owner, chain, oerr := s.ownerOf(b.PID, res, hashes)
		if oerr != nil {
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
			PID: b.PID, ParentPID: b.ParentPID, ProcessName: top.Name,
			ExeName: DesktopBaseName(top.ExePath), ExePathDigest: DesktopPathDigest(top.ExePath),
			ExeSHA256: hashes[top.ExePath], ProcessStartTimeMs: top.StartTimeMs, SessionID: top.SessionID,
			OwnerID: owner, Role: role,
		})
	}
	extra["count"] = out.Count
	return out, nil
}

func desktopWindowLayoutSignature(raws []DesktopRawWindow) string {
	var b strings.Builder
	for _, w := range raws {
		fmt.Fprintf(&b, "%d|%d|%d,%d,%d,%d|%d,%d,%d,%d|%t|%t|%t\n",
			w.Handle, w.PID, w.Rect.X, w.Rect.Y, w.Rect.W, w.Rect.H,
			w.ClientRect.X, w.ClientRect.Y, w.ClientRect.W, w.ClientRect.H,
			w.Visible, w.Minimized, w.Cloaked)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func desktopDisplaysSignature(displays []DesktopRect) string {
	var b strings.Builder
	for _, d := range displays {
		fmt.Fprintf(&b, "%d,%d,%d,%d\n", d.X, d.Y, d.W, d.H)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func desktopProcessesSignature(basics map[int]DesktopProcessBasic) string {
	pids := make([]int, 0, len(basics))
	for pid := range basics {
		pids = append(pids, pid)
	}
	sort.Ints(pids)
	var b strings.Builder
	for _, pid := range pids {
		p := basics[pid]
		fmt.Fprintf(&b, "%d|%d|%s\n", p.PID, p.ParentPID, p.Name)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func desktopZWindowsSignature(zw []DesktopZWindow) string {
	var b strings.Builder
	for _, z := range zw {
		fmt.Fprintf(&b, "%d|%t|%d,%d,%d,%d\n", z.Handle, z.Allowed, z.Rect.X, z.Rect.Y, z.Rect.W, z.Rect.H)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (s *DesktopService) screenshotAllowedDisplays(displays []DesktopRect, display int) ([]DesktopRect, error) {
	allowed := s.effectiveAllowedDisplays()
	if display != 0 {
		found := false
		for _, id := range allowed {
			if id == display {
				found = true
				break
			}
		}
		if !found || display > len(displays) || displays[display-1].Empty() {
			return nil, desktopErr(DesktopReasonRegionViolation, "display not allowed")
		}
		return []DesktopRect{displays[display-1]}, nil
	}
	out := make([]DesktopRect, 0, len(allowed))
	for _, id := range allowed {
		if id >= 1 && id <= len(displays) && !displays[id-1].Empty() {
			out = append(out, displays[id-1])
		}
	}
	return out, nil
}

func (s *DesktopService) Screenshot(rawArgs map[string]any) (out DesktopScreenshotResult, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	extra := desktopAuditArgs(rawArgs)
	savedPath := ""
	defer func() {
		aerr := s.auditResult("desktop.screenshot", err, extra)
		if aerr != nil {
			if savedPath != "" {
				_ = os.Remove(savedPath)
			}
			out = DesktopScreenshotResult{}
			err = aerr
		} else {
			err = nil
		}
	}()
	if err = s.CheckEstop(); err != nil {
		return out, err
	}
	args, err := desktopParseScreenshotArgs(rawArgs)
	if err != nil {
		return out, err
	}
	if !s.rateAllow(s.now()) {
		return out, desktopErr(DesktopReasonLocalRateLimited, "")
	}
	if s.plat.SecureDesktop() {
		return out, desktopErr(DesktopReasonSecureDesktopActive, "")
	}
	var (
		img           *image.RGBA
		origin        DesktopRect
		zw            []DesktopZWindow
		visibleIDs    []string
		maskedRegions []DesktopMaskedRegion
		maskedTotal   int
		allowedPixels []bool
		stable        bool
		targetHandle  uint64
		targetSet     bool
	)
	for attempt := 0; attempt < desktopScreenshotMaxAttempts; attempt++ {
		hashes, herr := s.currentHashes()
		if herr != nil {
			return out, herr
		}
		res, rerr := s.newResolver()
		if rerr != nil {
			return out, rerr
		}
		displays := s.plat.Displays()
		allowedDisplays, derr := s.screenshotAllowedDisplays(displays, args.Display)
		if derr != nil {
			return out, derr
		}
		raws, werr := s.rawWindows()
		if werr != nil {
			return out, werr
		}
		if args.WindowID != "" {
			target, _, _, _, _, terr := s.resolveWindow(args.WindowID, raws, res, hashes)
			if terr != nil {
				return out, terr
			}
			if !desktopRectIntersectsAny(target.Rect, allowedDisplays) {
				return out, desktopErr(DesktopReasonRegionViolation, "window outside allowed displays")
			}
			targetHandle, _ = DesktopParseWindowID(args.WindowID)
			targetSet = true
		}
		zw, visibleIDs, maskedRegions, maskedTotal = s.classifyWindows(raws, res, hashes, allowedDisplays, targetHandle, targetSet)
		maskedRegions, maskedTotal = s.appendDisplayMaskedRegions(maskedRegions, maskedTotal, displays, allowedDisplays)
		img, origin, err = s.plat.CaptureScreen()
		if err != nil || img == nil {
			return out, desktopErr(DesktopReasonDesktopUnavailable, "screen capture failed")
		}
		rawsAfter, aerr := s.rawWindows()
		if aerr != nil {
			return out, aerr
		}
		if desktopWindowLayoutSignature(raws) != desktopWindowLayoutSignature(rawsAfter) {
			continue
		}
		displaysAfter := s.plat.Displays()
		if desktopDisplaysSignature(displays) != desktopDisplaysSignature(displaysAfter) {
			continue
		}
		allowedAfter, daerr := s.screenshotAllowedDisplays(displaysAfter, args.Display)
		if daerr != nil {
			return out, daerr
		}
		hashesAfter, hberr := s.currentHashes()
		if hberr != nil {
			return out, hberr
		}
		resAfter, nsErr := s.newResolver()
		if nsErr != nil {
			return out, nsErr
		}
		if desktopProcessesSignature(res.basics) != desktopProcessesSignature(resAfter.basics) {
			continue
		}
		if args.WindowID != "" {
			targetAfter, _, _, _, _, tErr := s.resolveWindow(args.WindowID, rawsAfter, resAfter, hashesAfter)
			if tErr != nil {
				return out, tErr
			}
			if !desktopRectIntersectsAny(targetAfter.Rect, allowedAfter) {
				return out, desktopErr(DesktopReasonRegionViolation, "window outside allowed displays")
			}
		}
		zwAfter, _, _, _ := s.classifyWindows(rawsAfter, resAfter, hashesAfter, allowedAfter, targetHandle, targetSet)
		if desktopZWindowsSignature(zw) != desktopZWindowsSignature(zwAfter) {
			continue
		}
		if s.plat.SecureDesktop() {
			return out, desktopErr(DesktopReasonSecureDesktopActive, "")
		}
		width, height := img.Bounds().Dx(), img.Bounds().Dy()
		allowedPixels = desktopAndMask(desktopAllowedMask(width, height, origin, zw), desktopDisplayMask(width, height, origin, allowedDisplays))
		if desktopCountMask(allowedPixels).AllowedPixels == 0 {
			return out, desktopErr(DesktopReasonWindowNotVisible, "no allowed window visible")
		}
		stable = true
		break
	}
	if !stable {
		return out, desktopErr(DesktopReasonWindowChanged, "")
	}
	policy := s.cfg.Screenshot.OutsidePolicy
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	img, stats, perr := s.applyScreenshotPolicy(img, allowedPixels, width, height, policy)
	if perr != nil {
		return out, perr
	}
	maxDim := s.cfg.Screenshot.MaxPixels / args.Scale
	if maxDim < 64 {
		maxDim = 64
	}
	img = desktopDownscale(img, maxDim)
	path, digest, size, serr := s.encodeAndStorePNG(img)
	if serr != nil {
		return out, serr
	}
	savedPath = path
	omitted := 0
	if maskedTotal > len(maskedRegions) {
		omitted = maskedTotal - len(maskedRegions)
	}
	out = DesktopScreenshotResult{
		ImageRef: path, SHA256: digest,
		Width: img.Bounds().Dx(), Height: img.Bounds().Dy(), Bytes: size, Format: "png",
		Policy: policy, MaskStrength: s.cfg.Screenshot.MaskStrength,
		VisibleWindowIDs: visibleIDs, MaskedRegions: maskedRegions,
		MaskedRegionsTruncated: omitted > 0, MaskedRegionsOmitted: omitted,
		MaskedRatio: desktopRound4(stats.MaskedRatio()), CapturedAtMs: s.now().UnixMilli(),
	}
	ttl := time.Duration(s.cfg.Screenshot.TempTTLMs) * time.Millisecond
	if ttl > 0 {
		pathCopy := path
		time.AfterFunc(ttl, func() { _ = os.Remove(pathCopy) })
	}
	extra["sha256"] = out.SHA256
	extra["bytes"] = out.Bytes
	extra["width"] = out.Width
	extra["height"] = out.Height
	extra["region"] = origin.Array()
	extra["masked_ratio"] = out.MaskedRatio
	extra["policy"] = policy
	extra["visible_windows"] = len(visibleIDs)
	extra["visible_window_ids"] = append([]string(nil), visibleIDs...)
	extra["masked_regions"] = maskedRegions
	if omitted > 0 {
		extra["masked_regions_truncated"] = true
		extra["masked_regions_omitted"] = omitted
	}
	return out, nil
}

func (s *DesktopService) appendDisplayMaskedRegions(masked []DesktopMaskedRegion, total int, displays, allowed []DesktopRect) ([]DesktopMaskedRegion, int) {
	allowedSet := map[int]bool{}
	for _, a := range allowed {
		for i, d := range displays {
			if d == a {
				allowedSet[i] = true
			}
		}
	}
	for i, d := range displays {
		if allowedSet[i] {
			continue
		}
		total++
		if len(masked) >= DesktopMaxMaskedRegions {
			continue
		}
		masked = append(masked, DesktopMaskedRegion{Rect: d.Array()})
	}
	return masked, total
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

func (s *DesktopService) classifyWindows(raws []DesktopRawWindow, res *desktopProcResolver, hashes map[string]string, allowedDisplays []DesktopRect, targetHandle uint64, targetSet bool) ([]DesktopZWindow, []string, []DesktopMaskedRegion, int) {
	zw := make([]DesktopZWindow, 0, len(raws))
	visibleIDs := []string{}
	masked := []DesktopMaskedRegion{}
	total := 0
	for _, w := range raws {
		if !w.Visible || w.Minimized || w.Cloaked || w.Rect.Empty() {
			continue
		}
		_, _, oerr := s.ownerOf(w.PID, res, hashes)
		inAllowedDisplay := desktopRectIntersectsAny(w.Rect, allowedDisplays)
		allowed := oerr == nil && inAllowedDisplay && (!targetSet || w.Handle == targetHandle)
		zw = append(zw, DesktopZWindow{Handle: w.Handle, Allowed: allowed, Rect: w.Rect})
		if allowed {
			visibleIDs = append(visibleIDs, DesktopFormatWindowID(w.Handle))
		} else {
			total++
			if len(masked) < DesktopMaxMaskedRegions {
				masked = append(masked, DesktopMaskedRegion{Rect: w.Rect.Array()})
			}
		}
	}
	return zw, visibleIDs, masked, total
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
