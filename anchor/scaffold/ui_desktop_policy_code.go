package scaffold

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

type DesktopOwnerMatch struct {
	OwnerID     string
	RootPID     int
	RootStartMs int64
}

func desktopResolveOwnerChain(vs []DesktopVerifiedProcess, chain []DesktopProcessInfo, hashes map[string]string, expectedSession int, anchor DesktopProcessSecurity) (DesktopOwnerMatch, error) {
	if len(chain) == 0 || expectedSession <= 0 || anchor.UserSID == "" || anchor.IntegrityLevel == "" {
		return DesktopOwnerMatch{}, desktopErr(DesktopReasonProcessNotAllowed, "")
	}
	first := chain[0]
	if v := desktopMatchRoot(vs, first.ExePath); v != nil && desktopNodeAllowed(*v, first, hashes) {
		if !desktopRootInstanceValid(first, expectedSession) {
			return DesktopOwnerMatch{}, desktopErr(DesktopReasonProcessNotAllowed, "")
		}
		if err := desktopValidateProcessSecurity(first, anchor); err != nil {
			return DesktopOwnerMatch{}, err
		}
		return DesktopOwnerMatch{OwnerID: v.Allowed.ID, RootPID: first.PID, RootStartMs: first.StartTimeMs}, nil
	}
	for depth := 1; depth < len(chain); depth++ {
		v := desktopMatchRoot(vs, chain[depth].ExePath)
		if v == nil || !v.Allowed.MatchChildren || !desktopRootInstanceValid(chain[depth], expectedSession) {
			continue
		}
		if err := desktopValidateProcessSecurity(chain[depth], anchor); err != nil {
			return DesktopOwnerMatch{}, err
		}
		ok, err := desktopChainAllowed(*v, chain[:depth], chain[depth].SessionID, hashes, anchor)
		if err != nil {
			return DesktopOwnerMatch{}, err
		}
		if ok {
			return DesktopOwnerMatch{OwnerID: v.Allowed.ID, RootPID: chain[depth].PID, RootStartMs: chain[depth].StartTimeMs}, nil
		}
	}
	return DesktopOwnerMatch{}, desktopErr(DesktopReasonProcessNotAllowed, "")
}

func desktopAllowedMaxInstances(vs []DesktopVerifiedProcess, ownerID string) int {
	for _, v := range vs {
		if v.Allowed.ID == ownerID {
			if v.Allowed.MaxInstances <= 0 {
				return DesktopDefaultMaxInstances
			}
			return v.Allowed.MaxInstances
		}
	}
	return 0
}

func desktopValidateProcessSecurity(node DesktopProcessInfo, anchor DesktopProcessSecurity) error {
	if node.UserSID == "" || node.IntegrityLevel == "" {
		return desktopErr(DesktopReasonProcessNotAllowed, "")
	}
	if !strings.EqualFold(node.UserSID, anchor.UserSID) {
		return desktopErr(DesktopReasonTargetUserMismatch, "")
	}
	if node.Elevated && !anchor.Elevated {
		return desktopErr(DesktopReasonTargetElevated, "")
	}
	if !strings.EqualFold(node.IntegrityLevel, anchor.IntegrityLevel) {
		if desktopIntegrityRank(node.IntegrityLevel) > desktopIntegrityRank(anchor.IntegrityLevel) || node.Elevated {
			return desktopErr(DesktopReasonTargetElevated, "")
		}
		return desktopErr(DesktopReasonTargetIntegrity, "")
	}
	if node.Elevated != anchor.Elevated {
		return desktopErr(DesktopReasonTargetElevated, "")
	}
	return nil
}

func desktopIntegrityRank(level string) int {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "untrusted":
		return 0
	case "low":
		return 1
	case "medium":
		return 2
	case "high":
		return 3
	case "system":
		return 4
	default:
		return -1
	}
}

func desktopRootInstanceValid(node DesktopProcessInfo, expectedSession int) bool {
	if node.StartTimeMs <= 0 {
		return false
	}
	if node.SessionID <= 0 || node.SessionID != expectedSession {
		return false
	}
	return true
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

func desktopChainAllowed(v DesktopVerifiedProcess, descendants []DesktopProcessInfo, rootSession int, hashes map[string]string, anchor DesktopProcessSecurity) (bool, error) {
	for _, node := range descendants {
		if node.SessionID != rootSession || node.StartTimeMs <= 0 {
			return false, nil
		}
		if !desktopNodeAllowed(v, node, hashes) {
			return false, nil
		}
		if err := desktopValidateProcessSecurity(node, anchor); err != nil {
			return false, err
		}
	}
	return true, nil
}

func desktopVerifySignatures(cfg DesktopConfig, verifier func(path, subject string) error) error {
	for _, ap := range cfg.AllowedProcesses {
		if err := desktopVerifyOneSignature(ap.ExePath, ap.Signature, verifier); err != nil {
			return err
		}
		for _, ch := range ap.ChildExeAllowlist {
			if err := desktopVerifyOneSignature(ch.ExePath, ch.Signature, verifier); err != nil {
				return err
			}
		}
	}
	return nil
}

func desktopVerifyOneSignature(path string, sig *DesktopSignature, verifier func(path, subject string) error) error {
	if sig == nil || !sig.Required {
		return errors.New("desktop: signature verification required")
	}
	if verifier == nil {
		return errors.New("desktop: signature verifier unavailable")
	}
	if err := verifier(path, sig.Subject); err != nil {
		return fmt.Errorf("desktop: signature verification failed")
	}
	return nil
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

func DesktopPathDigest(path string) string {
	sum := sha256.Sum256([]byte(DesktopCanonicalPath(path)))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func DesktopBaseName(path string) string {
	idx := strings.LastIndexAny(path, "\\/")
	if idx < 0 {
		return path
	}
	return path[idx+1:]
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
