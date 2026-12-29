package callback

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/url"
	"strconv"
	"strings"

	"agentos/core/config"
)

type lookupFunc func(ctx context.Context, host string) ([]net.IP, error)

type urlPolicyResult struct {
	Allowed      bool
	URL          string
	Host         string
	HostPort     string
	Port         int
	PathSHA256   string
	Reason       string
	PrivateHost  bool
	PrivateIP    bool
	Resolved     int
	ResolvedAll  []net.IP
	AllowedPriv  bool
	EntryMatched bool
}

var forbiddenV4 = mustParseCIDRs([]string{
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
	"172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.168.0.0/16", "198.18.0.0/15",
	"198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4", "255.255.255.255/32",
})

var forbiddenV6 = mustParseCIDRs([]string{
	"::/128", "::1/128", "::ffff:0:0/96", "64:ff9b::/96", "100::/64",
	"2001:db8::/32", "fc00::/7", "fe80::/10", "ff00::/8",
})

func mustParseCIDRs(list []string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(list))
	for _, s := range list {
		_, ipnet, err := net.ParseCIDR(s)
		if err == nil {
			out = append(out, ipnet)
		}
	}
	return out
}

func isForbiddenIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		for _, n := range forbiddenV4 {
			if n.Contains(v4) {
				return true
			}
		}
		return false
	}
	if ip.To16() == nil {
		return true
	}
	for _, n := range forbiddenV6 {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func pathDigest(path string) string {
	if path == "" {
		path = "/"
	}
	sum := sha256.Sum256([]byte(path))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func hasControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func numericShorthandHost(host string) bool {
	if net.ParseIP(host) != nil {
		return false
	}
	hasDigit := false
	for i := 0; i < len(host); i++ {
		ch := host[i]
		if ch >= '0' && ch <= '9' {
			hasDigit = true
			continue
		}
		if ch == '.' || ch == 'x' || ch == 'X' || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F') {
			continue
		}
		return false
	}
	return hasDigit
}

func validHostLabel(label string) bool {
	if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
		return false
	}
	for i := 0; i < len(label); i++ {
		ch := label[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-' {
			continue
		}
		return false
	}
	return true
}

func validHostName(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if net.ParseIP(host) != nil {
		return true
	}
	if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if !validHostLabel(label) {
			return false
		}
	}
	return true
}

func parseAllowedEntry(entry string) (string, int, bool) {
	raw := strings.TrimSpace(entry)
	if raw == "" {
		return "", 0, false
	}
	if strings.HasPrefix(raw, "[") {
		idx := strings.Index(raw, "]")
		if idx <= 1 {
			return "", 0, false
		}
		host := strings.ToLower(raw[1:idx])
		rest := raw[idx+1:]
		if rest == "" {
			return host, 0, true
		}
		if !strings.HasPrefix(rest, ":") {
			return "", 0, false
		}
		p, err := strconv.Atoi(rest[1:])
		if err != nil || p < 1 || p > 65535 {
			return "", 0, false
		}
		return host, p, true
	}
	parts := strings.SplitN(raw, ":", 2)
	host := strings.ToLower(strings.TrimSuffix(parts[0], "."))
	if len(parts) == 1 {
		return host, 0, host != ""
	}
	p, err := strconv.Atoi(parts[1])
	if err != nil || p < 1 || p > 65535 {
		return "", 0, false
	}
	return host, p, host != ""
}

func entryMatches(entries []string, host string, port int) bool {
	for _, e := range entries {
		eh, ep, ok := parseAllowedEntry(e)
		if !ok || eh != host {
			continue
		}
		if ep == 0 || ep == port {
			return true
		}
	}
	return false
}

func portAllowed(ports []int, port int) bool {
	for _, p := range ports {
		if p == port {
			return true
		}
	}
	return false
}

func rejectURL(res urlPolicyResult, reason string) urlPolicyResult {
	res.Allowed = false
	res.Reason = reason
	return res
}

type parsedCallbackURL struct {
	Raw    string
	Host   string
	Port   int
	Path   string
	Scheme string
}

func parseCallbackURL(raw string) (parsedCallbackURL, string) {
	if len(raw) == 0 || len(raw) > 2048 {
		return parsedCallbackURL{}, "length"
	}
	if hasControlChars(raw) {
		return parsedCallbackURL{}, "control_chars"
	}
	u, err := url.Parse(raw)
	if err != nil || u == nil {
		return parsedCallbackURL{}, "bad_url"
	}
	if reason := checkURLParts(u); reason != "" {
		return parsedCallbackURL{}, reason
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" || numericShorthandHost(host) || !validHostName(host) {
		return parsedCallbackURL{}, "host"
	}
	port, ok := urlPort(u)
	if !ok {
		return parsedCallbackURL{}, "port"
	}
	return parsedCallbackURL{Raw: raw, Host: host, Port: port, Path: u.EscapedPath(), Scheme: u.Scheme}, ""
}

func checkURLParts(u *url.URL) string {
	if u.Scheme != "https" {
		return "scheme"
	}
	if u.User != nil {
		return "userinfo"
	}
	if u.RawQuery != "" || u.ForceQuery {
		return "query"
	}
	if u.Fragment != "" || u.RawFragment != "" {
		return "fragment"
	}
	if u.Opaque != "" || u.Host == "" {
		return "host"
	}
	return ""
}

func evaluateCallbackURL(ctx context.Context, cfg config.CallbackPushConfig, raw string, lookup lookupFunc) urlPolicyResult {
	var res urlPolicyResult
	res.URL = raw
	parsed, reason := parseCallbackURL(raw)
	if reason != "" {
		return rejectURL(res, reason)
	}
	res.Host = parsed.Host
	res.Port = parsed.Port
	res.HostPort = net.JoinHostPort(parsed.Host, strconv.Itoa(parsed.Port))
	res.PathSHA256 = pathDigest(parsed.Path)
	if !portAllowed(cfg.AllowedPorts, parsed.Port) {
		return rejectURL(res, "port_not_allowed")
	}
	if len(cfg.AllowedHosts) > 0 && !entryMatches(cfg.AllowedHosts, parsed.Host, parsed.Port) {
		return rejectURL(res, "host_not_allowed")
	}
	ips, dnsReason := resolveTargetIPs(ctx, parsed.Host, lookup)
	if dnsReason != "" {
		return rejectURL(res, dnsReason)
	}
	res.Resolved = len(ips)
	res.ResolvedAll = ips
	res.PrivateHost = isPrivateHost(parsed.Host)
	for _, ip := range ips {
		if isForbiddenIP(ip) {
			res.PrivateIP = true
			break
		}
	}
	if res.PrivateHost || res.PrivateIP {
		if !cfg.AllowPrivate || !entryMatches(cfg.AllowedPrivateHosts, parsed.Host, parsed.Port) {
			return rejectURL(res, "private_target")
		}
		res.AllowedPriv = true
	}
	res.Allowed = true
	res.EntryMatched = true
	return res
}

func urlPort(u *url.URL) (int, bool) {
	if strings.HasSuffix(u.Host, ":") {
		return 0, false
	}
	p := u.Port()
	if p == "" {
		return 443, true
	}
	n, err := strconv.Atoi(p)
	if err != nil || n < 1 || n > 65535 {
		return 0, false
	}
	return n, true
}

func isPrivateHost(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && isForbiddenIP(ip)
}

func resolveTargetIPs(ctx context.Context, host string, lookup lookupFunc) ([]net.IP, string) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}, ""
	}
	if lookup == nil {
		return nil, "dns"
	}
	ips, err := lookup(ctx, host)
	if err != nil || len(ips) == 0 {
		return nil, "dns"
	}
	return ips, ""
}

func validateDialIPs(cfg config.CallbackPushConfig, host string, port int, ips []net.IP) (net.IP, bool) {
	if len(ips) == 0 {
		return nil, false
	}
	privateOK := cfg.AllowPrivate && entryMatches(cfg.AllowedPrivateHosts, host, port)
	var chosen net.IP
	for _, ip := range ips {
		if isForbiddenIP(ip) {
			if !privateOK {
				return nil, false
			}
			if chosen == nil {
				chosen = ip
			}
			continue
		}
		if chosen == nil {
			chosen = ip
		}
	}
	if chosen == nil {
		return nil, false
	}
	return chosen, true
}
