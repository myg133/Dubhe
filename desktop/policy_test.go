package desktop

import (
	"strings"
	"testing"
)

func verifiedFixtures() ([]VerifiedProcess, map[int]ProcessInfo, map[string]string) {
	rootPath := `c:\windows\system32\notepad.exe`
	childPath := `c:\windows\system32\notepadhelper.exe`
	rootHash := "sha256:" + strings.Repeat("a", 64)
	childHash := "sha256:" + strings.Repeat("b", 64)
	vs := []VerifiedProcess{
		{
			Allowed: AllowedProcess{
				ID: "notepad", ExePath: `C:\Windows\System32\notepad.exe`, SHA256: rootHash,
				MatchChildren: true, ChildExeAllowlist: []ChildProcess{{ExePath: `C:\Windows\System32\notepadhelper.exe`, SHA256: childHash}},
			},
			CanonicalPath:     rootPath,
			CanonicalChildren: []VerifiedChild{{Child: ChildProcess{ExePath: `C:\Windows\System32\notepadhelper.exe`, SHA256: childHash}, CanonicalPath: childPath}},
		},
	}
	table := map[int]ProcessInfo{
		100: {PID: 100, ParentPID: 50, Name: "notepad.exe", ExePath: rootPath, SessionID: 1},
		200: {PID: 200, ParentPID: 100, Name: "notepadhelper.exe", ExePath: childPath, SessionID: 1},
		201: {PID: 201, ParentPID: 200, Name: "notepadhelper.exe", ExePath: childPath, SessionID: 1},
		300: {PID: 300, ParentPID: 100, Name: "evil.exe", ExePath: `c:\temp\evil.exe`, SessionID: 1},
		301: {PID: 301, ParentPID: 200, Name: "notepadhelper.exe", ExePath: childPath, SessionID: 2},
		400: {PID: 400, ParentPID: 0, Name: "edge.exe", ExePath: `c:\program files\edge\msedge.exe`, SessionID: 1},
	}
	hashes := map[string]string{rootPath: rootHash, childPath: childHash}
	return vs, table, hashes
}

func TestResolveOwnerDirectAndChild(t *testing.T) {
	vs, table, hashes := verifiedFixtures()
	cases := []struct {
		name string
		pid  int
		want string
		ok   bool
	}{
		{"direct_root", 100, "notepad", true},
		{"allowed_child", 200, "notepad", true},
		{"grandchild_same_exe", 201, "notepad", true},
		{"child_wrong_exe", 300, "", false},
		{"child_cross_session", 301, "", false},
		{"non_whitelist", 400, "", false},
		{"unknown_pid", 999, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			owner, ok := ResolveOwner(vs, table, hashes, tc.pid)
			if ok != tc.ok || owner != tc.want {
				t.Fatalf("got owner=%q ok=%v want %q %v", owner, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestResolveOwnerHashMismatchAndNoChildren(t *testing.T) {
	vs, table, hashes := verifiedFixtures()
	hashes[vs[0].CanonicalPath] = "sha256:" + strings.Repeat("c", 64)
	if _, ok := ResolveOwner(vs, table, hashes, 100); ok {
		t.Fatal("root hash mismatch must deny")
	}
	vs2, table2, hashes2 := verifiedFixtures()
	vs2[0].Allowed.MatchChildren = false
	if _, ok := ResolveOwner(vs2, table2, hashes2, 200); ok {
		t.Fatal("match_children=false must deny child")
	}
	vs3, table3, hashes3 := verifiedFixtures()
	delete(hashes3, `c:\windows\system32\notepadhelper.exe`)
	if _, ok := ResolveOwner(vs3, table3, hashes3, 200); ok {
		t.Fatal("missing child hash must deny child")
	}
}

func TestValidateText(t *testing.T) {
	good := []string{"Hello Dubhe", "你好，天枢", "line1\nline2\ttab", strings.Repeat("a", MaxTypeTextRunes)}
	for _, s := range good {
		if err := ValidateText(s); err != nil {
			t.Fatalf("expected ok for %q: %v", s, err)
		}
	}
	bad := []string{"", "bad\x00null", "bad\x1b[31m", "sk-abcdefghijklmnopqrstuv", "password=abc", "token: xyz", "Bearer abcdefghijklmnop", "-----BEGIN PRIVATE KEY-----", strings.Repeat("a", MaxTypeTextRunes+1)}
	for _, s := range bad {
		if err := ValidateText(s); err == nil {
			t.Fatalf("expected reject for %q", s)
		}
	}
}

func TestWindowIDAndSnapshotDigest(t *testing.T) {
	id := FormatWindowID(0x1a2b3c)
	if id != "win-00000000001a2b3c" {
		t.Fatalf("format: %s", id)
	}
	h, err := ParseWindowID(id)
	if err != nil || h != 0x1a2b3c {
		t.Fatalf("parse: %v %x", err, h)
	}
	for _, bad := range []string{"", "win-123", "win-00000000001A2B3C", "0x1a2b3c", "win-00000000001a2b3g"} {
		if _, err := ParseWindowID(bad); err == nil {
			t.Fatalf("expected reject window id %q", bad)
		}
	}
	rect := Rect{X: 1, Y: 2, W: 3, H: 4}
	client := Rect{X: 10, Y: 20, W: 30, H: 40}
	d1 := WindowSnapshotDigest(id, 100, 111, "sha256:aa", "title", rect, client)
	d2 := WindowSnapshotDigest(id, 100, 112, "sha256:aa", "title", rect, client)
	d3 := WindowSnapshotDigest(id, 100, 111, "sha256:aa", "title", rect, client)
	if d1 == d2 {
		t.Fatal("start time change must change snapshot digest")
	}
	if d1 != d3 {
		t.Fatal("snapshot digest must be deterministic")
	}
}

func TestVerifyWhitelistFailClosed(t *testing.T) {
	cfg := Config{Enabled: true, AllowedProcesses: []AllowedProcess{{
		ID: "notepad", ExePath: `C:\Windows\System32\notepad.exe`, SHA256: "sha256:" + strings.Repeat("a", 64),
	}}}
	if _, err := VerifyWhitelist(cfg, func(string) (string, error) { return "sha256:" + strings.Repeat("b", 64), nil }); err == nil {
		t.Fatal("hash mismatch must fail")
	}
	if _, err := VerifyWhitelist(cfg, func(string) (string, error) { return "", osErrFixture{} }); err == nil {
		t.Fatal("unreadable exe must fail")
	}
	if _, err := VerifyWhitelist(cfg, func(string) (string, error) { return "sha256:" + strings.Repeat("a", 64), nil }); err != nil {
		t.Fatalf("matching hash must pass: %v", err)
	}
}

type osErrFixture struct{}

func (osErrFixture) Error() string { return "not found" }
