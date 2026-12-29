package callback

import (
	"context"
	"errors"
	"net"
	"testing"

	"agentos/core/config"
)

func fakeLookup(ips map[string][]net.IP) lookupFunc {
	return func(ctx context.Context, host string) ([]net.IP, error) {
		v, ok := ips[host]
		if !ok {
			return nil, errors.New("no such host")
		}
		return v, nil
	}
}

func publicIP(s string) net.IP { return net.ParseIP(s) }

func TestCallbackURLPolicyAcceptsValidHTTPS(t *testing.T) {
	cfg := config.CallbackPushConfig{AllowedPorts: []int{443, 8443}}
	lookup := fakeLookup(map[string][]net.IP{"example.com": {publicIP("93.184.216.34")}})
	res := evaluateCallbackURL(context.Background(), cfg, "https://ExAmple.COM.:8443/hooks/cb", lookup)
	if !res.Allowed {
		t.Fatalf("valid url rejected: %+v", res)
	}
	if res.Host != "example.com" || res.Port != 8443 || res.HostPort != "example.com:8443" {
		t.Fatalf("normalized fields unexpected: %+v", res)
	}
	if len(res.PathSHA256) != len("sha256:")+64 {
		t.Fatalf("path digest unexpected: %q", res.PathSHA256)
	}
	ipRes := evaluateCallbackURL(context.Background(), cfg, "https://93.184.216.34/hook", lookup)
	if !ipRes.Allowed {
		t.Fatalf("public ip literal rejected: %+v", ipRes)
	}
}

func TestCallbackURLPolicyRejectsSyntax(t *testing.T) {
	cfg := config.CallbackPushConfig{AllowedPorts: []int{443, 8443}}
	lookup := fakeLookup(map[string][]net.IP{"example.com": {publicIP("93.184.216.34")}})
	cases := []struct {
		url  string
		want string
	}{
		{"http://example.com/hook", "scheme"},
		{"ftp://example.com/hook", "scheme"},
		{"https://user:pass@example.com/hook", "userinfo"},
		{"https://example.com/hook?token=1", "query"},
		{"https://example.com/hook?", "query"},
		{"https://example.com/hook#frag", "fragment"},
		{"https:///hook", "host"},
		{"https://example.com/hook\n", "control_chars"},
		{"https://example.com/" + string(make([]byte, 2048)), "length"},
		{"https://2130706433/hook", "host"},
		{"https://0177.0.0.1/hook", "host"},
		{"https://0x7f.0.0.1/hook", "host"},
		{"https://example.com:9443/hook", "port_not_allowed"},
		{"https://", "host"},
		{"", "length"},
	}
	for _, tc := range cases {
		res := evaluateCallbackURL(context.Background(), cfg, tc.url, lookup)
		if res.Allowed || res.Reason != tc.want {
			t.Fatalf("url %q allowed=%v reason=%q want %q", tc.url, res.Allowed, res.Reason, tc.want)
		}
	}
}

func TestCallbackURLPolicyBlocksForbiddenIPs(t *testing.T) {
	cfg := config.CallbackPushConfig{AllowedPorts: []int{443}}
	lookup := fakeLookup(nil)
	blocked := []string{
		"0.0.0.0", "10.0.0.1", "100.64.0.1", "127.0.0.1", "169.254.169.254",
		"172.16.0.1", "192.0.0.1", "192.0.2.1", "192.168.1.1", "198.18.0.1",
		"198.51.100.1", "203.0.113.1", "224.0.0.1", "240.0.0.1", "255.255.255.255",
	}
	for _, ip := range blocked {
		res := evaluateCallbackURL(context.Background(), cfg, "https://"+ip+"/hook", lookup)
		if res.Allowed || res.Reason != "private_target" {
			t.Fatalf("ipv4 %s allowed=%v reason=%q", ip, res.Allowed, res.Reason)
		}
	}
	blocked6 := []string{"[::]", "[::1]", "[::ffff:127.0.0.1]", "[64:ff9b::1]", "[100::1]", "[2001:db8::1]", "[fc00::1]", "[fd00::1]", "[fe80::1]", "[ff02::1]"}
	for _, ip := range blocked6 {
		res := evaluateCallbackURL(context.Background(), cfg, "https://"+ip+"/hook", lookup)
		if res.Allowed || res.Reason != "private_target" {
			t.Fatalf("ipv6 %s allowed=%v reason=%q", ip, res.Allowed, res.Reason)
		}
	}
}

func TestCallbackURLPolicyResolvedPrivateAndDNSFailure(t *testing.T) {
	cfg := config.CallbackPushConfig{AllowedPorts: []int{443}}
	lookup := fakeLookup(map[string][]net.IP{
		"evil.example":   {publicIP("93.184.216.34"), publicIP("10.0.0.8")},
		"public.example": {publicIP("93.184.216.34")},
		"local.example":  {publicIP("127.0.0.1")},
	})
	res := evaluateCallbackURL(context.Background(), cfg, "https://evil.example/hook", lookup)
	if res.Allowed || res.Reason != "private_target" {
		t.Fatalf("mixed private dns not blocked: %+v", res)
	}
	res = evaluateCallbackURL(context.Background(), cfg, "https://local.example/hook", lookup)
	if res.Allowed || res.Reason != "private_target" {
		t.Fatalf("private dns not blocked: %+v", res)
	}
	res = evaluateCallbackURL(context.Background(), cfg, "https://missing.example/hook", lookup)
	if res.Allowed || res.Reason != "dns" {
		t.Fatalf("dns failure not blocked: %+v", res)
	}
	res = evaluateCallbackURL(context.Background(), cfg, "https://public.example/hook", lookup)
	if !res.Allowed {
		t.Fatalf("public dns rejected: %+v", res)
	}
	res = evaluateCallbackURL(context.Background(), cfg, "https://localhost/hook", fakeLookup(map[string][]net.IP{"localhost": {publicIP("93.184.216.34")}}))
	if res.Allowed || res.Reason != "private_target" {
		t.Fatalf("localhost not blocked: %+v", res)
	}
}

func TestCallbackURLPolicyAllowlistsAndPrivateGate(t *testing.T) {
	lookup := fakeLookup(map[string][]net.IP{"example.com": {publicIP("93.184.216.34")}})
	cfg := config.CallbackPushConfig{AllowedPorts: []int{443, 8443}, AllowedHosts: []string{"example.com:8443"}}
	res := evaluateCallbackURL(context.Background(), cfg, "https://example.com/hook", lookup)
	if res.Allowed || res.Reason != "host_not_allowed" {
		t.Fatalf("allowlist port mismatch not blocked: %+v", res)
	}
	res = evaluateCallbackURL(context.Background(), cfg, "https://example.com:8443/hook", lookup)
	if !res.Allowed {
		t.Fatalf("allowlisted target rejected: %+v", res)
	}
	res = evaluateCallbackURL(context.Background(), cfg, "https://93.184.216.34:8443/hook", lookup)
	if res.Allowed || res.Reason != "host_not_allowed" {
		t.Fatalf("non allowlisted host not blocked: %+v", res)
	}

	priv := config.CallbackPushConfig{AllowedPorts: []int{443, 18443}, AllowedPrivateHosts: []string{"127.0.0.1:18443"}}
	res = evaluateCallbackURL(context.Background(), priv, "https://127.0.0.1:18443/hook", lookup)
	if res.Allowed || res.Reason != "private_target" {
		t.Fatalf("private allowed without allow_private: %+v", res)
	}
	priv.AllowPrivate = true
	res = evaluateCallbackURL(context.Background(), priv, "https://127.0.0.1:18443/hook", lookup)
	if !res.Allowed || !res.AllowedPriv {
		t.Fatalf("private double gate target rejected: %+v", res)
	}
	priv.AllowedPrivateHosts = []string{"127.0.0.1"}
	res = evaluateCallbackURL(context.Background(), priv, "https://127.0.0.1:443/hook", lookup)
	if !res.Allowed {
		t.Fatalf("private host entry without port rejected: %+v", res)
	}
	priv.AllowedPrivateHosts = []string{"127.0.0.2:18443"}
	res = evaluateCallbackURL(context.Background(), priv, "https://127.0.0.1:18443/hook", lookup)
	if res.Allowed || res.Reason != "private_target" {
		t.Fatalf("private host mismatch not blocked: %+v", res)
	}
	priv.AllowedPrivateHosts = []string{"169.254.169.254"}
	res = evaluateCallbackURL(context.Background(), priv, "https://169.254.169.254/hook", fakeLookup(nil))
	if !res.Allowed {
		t.Fatalf("explicit private exact host rejected: %+v", res)
	}
}

func TestCallbackDialIPValidation(t *testing.T) {
	cfg := config.CallbackPushConfig{AllowPrivate: false, AllowedPrivateHosts: []string{"127.0.0.1:8443"}}
	if _, ok := validateDialIPs(cfg, "example.com", 443, []net.IP{publicIP("93.184.216.34"), publicIP("10.0.0.1")}); ok {
		t.Fatal("mixed public/private dial ips must be rejected")
	}
	if ip, ok := validateDialIPs(cfg, "example.com", 443, []net.IP{publicIP("93.184.216.34")}); !ok || ip.String() != "93.184.216.34" {
		t.Fatalf("public dial ip rejected: %v %v", ip, ok)
	}
	if _, ok := validateDialIPs(cfg, "127.0.0.1", 8443, []net.IP{publicIP("127.0.0.1")}); ok {
		t.Fatal("private dial ip allowed without allow_private")
	}
	cfg.AllowPrivate = true
	if ip, ok := validateDialIPs(cfg, "127.0.0.1", 8443, []net.IP{publicIP("127.0.0.1")}); !ok || !ip.Equal(publicIP("127.0.0.1")) {
		t.Fatalf("private dial ip rejected with exact allow: %v %v", ip, ok)
	}
	if _, ok := validateDialIPs(cfg, "127.0.0.1", 9443, []net.IP{publicIP("127.0.0.1")}); ok {
		t.Fatal("private dial ip allowed for non-allowlisted port")
	}
}
