package desktop

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxTypeTextRunes = 2000
	MaxTreeDepth     = 12
)

type VerifiedProcess struct {
	Allowed           AllowedProcess
	CanonicalPath     string
	CanonicalChildren []VerifiedChild
}

type VerifiedChild struct {
	Child         ChildProcess
	CanonicalPath string
}

var credentialPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key)\s*[:=]`),
	regexp.MustCompile(`(?i)\bauthorization\s*:`),
	regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._-]{12,}`),
	regexp.MustCompile(`sk-[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	regexp.MustCompile(`ghp_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
}

func CanonicalPath(p string) string {
	c := filepath.Clean(strings.TrimSpace(p))
	if resolved, err := filepath.EvalSymlinks(c); err == nil {
		c = resolved
	}
	return strings.ToLower(c)
}

func VerifyWhitelist(cfg Config, hashFile func(string) (string, error)) ([]VerifiedProcess, error) {
	out := make([]VerifiedProcess, 0, len(cfg.AllowedProcesses))
	for _, ap := range cfg.AllowedProcesses {
		computed, err := hashFile(ap.ExePath)
		if err != nil {
			return nil, fmt.Errorf("desktop: whitelist %s exe %s unreadable: %w", ap.ID, ap.ExePath, err)
		}
		if strings.ToLower(computed) != ap.SHA256 {
			return nil, fmt.Errorf("desktop: whitelist %s exe hash mismatch", ap.ID)
		}
		children := make([]VerifiedChild, 0, len(ap.ChildExeAllowlist))
		for _, ch := range ap.ChildExeAllowlist {
			children = append(children, VerifiedChild{Child: ch, CanonicalPath: CanonicalPath(ch.ExePath)})
		}
		out = append(out, VerifiedProcess{
			Allowed:           ap,
			CanonicalPath:     CanonicalPath(ap.ExePath),
			CanonicalChildren: children,
		})
	}
	return out, nil
}

func BuildChain(table map[int]ProcessInfo, pid int) []ProcessInfo {
	chain := make([]ProcessInfo, 0, 4)
	seen := map[int]bool{}
	cur := pid
	for len(chain) < MaxTreeDepth {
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

func ResolveOwner(vs []VerifiedProcess, table map[int]ProcessInfo, hashes map[string]string, pid int) (string, bool) {
	return ResolveOwnerChain(vs, BuildChain(table, pid), hashes)
}

func ResolveOwnerChain(vs []VerifiedProcess, chain []ProcessInfo, hashes map[string]string) (string, bool) {
	if len(chain) == 0 {
		return "", false
	}
	if v := matchRoot(vs, chain[0].ExePath); v != nil && nodeAllowed(*v, chain[0], hashes) {
		return v.Allowed.ID, true
	}
	for depth := 1; depth < len(chain); depth++ {
		v := matchRoot(vs, chain[depth].ExePath)
		if v == nil || !v.Allowed.MatchChildren {
			continue
		}
		if chainAllowed(*v, chain[:depth], chain[depth].SessionID, hashes) {
			return v.Allowed.ID, true
		}
	}
	return "", false
}

func matchRoot(vs []VerifiedProcess, exe string) *VerifiedProcess {
	for i := range vs {
		if vs[i].CanonicalPath == exe {
			return &vs[i]
		}
	}
	return nil
}

func nodeAllowed(v VerifiedProcess, node ProcessInfo, hashes map[string]string) bool {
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

func chainAllowed(v VerifiedProcess, descendants []ProcessInfo, rootSession int, hashes map[string]string) bool {
	for _, node := range descendants {
		if node.SessionID != rootSession {
			return false
		}
		if !nodeAllowed(v, node, hashes) {
			return false
		}
	}
	return true
}

func ValidateText(text string) error {
	if text == "" {
		return errors.New("text is required")
	}
	if !utf8.ValidString(text) {
		return errors.New("text is not valid UTF-8")
	}
	if utf8.RuneCountInString(text) > MaxTypeTextRunes {
		return fmt.Errorf("text exceeds %d characters", MaxTypeTextRunes)
	}
	for _, r := range text {
		if r == '\n' || r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f || unicode.Is(unicode.Cf, r) {
			return errors.New("text contains forbidden control or format characters")
		}
	}
	for _, re := range credentialPatterns {
		if re.MatchString(text) {
			return errors.New("text rejected by credential pattern guard")
		}
	}
	return nil
}

func WindowSnapshotDigest(windowID string, pid int, startMs int64, exeHash, title string, rect, client Rect) string {
	payload := fmt.Sprintf("%s|%d|%d|%s|%d,%d,%d,%d|%d,%d,%d,%d|%s",
		windowID, pid, startMs, exeHash, rect.X, rect.Y, rect.W, rect.H, client.X, client.Y, client.W, client.H, title)
	sum := sha256.Sum256([]byte(payload))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func TitleDigest(title string) string {
	sum := sha256.Sum256([]byte(title))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func TruncateTitle(title string, maxRunes int) string {
	runes := []rune(title)
	if len(runes) <= maxRunes {
		return title
	}
	return string(runes[:maxRunes])
}

func FormatWindowID(handle uint64) string {
	return fmt.Sprintf("win-%016x", handle)
}

func ParseWindowID(windowID string) (uint64, error) {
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
