package tests

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestR20ConsoleUIBridgeEndToEnd(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available for headless browser UI test")
	}
	browser := ms07FindBrowser()
	if browser == "" {
		t.Skip("no chromium/edge browser available for headless UI test")
	}
	driver, err := filepath.Abs("r20_console_ui_driver.mjs")
	if err != nil {
		t.Fatal(err)
	}
	if _, serr := os.Stat(driver); serr != nil {
		t.Fatalf("ui driver missing: %v", serr)
	}
	env := r20StartEnv(t)
	opsA := r20OpsToken(env, "a")
	adminB := env.mint("b", "user/it-ops", []string{"platform_ops", "oncall", "approver"}, []string{"*"}, "S3")
	viewerB := r20ViewerToken(env, "b")
	shotsDir, err := filepath.Abs(filepath.Join("..", "var", "r20-evidence", "ui-e2e"))
	if err != nil {
		t.Fatal(err)
	}
	if merr := os.MkdirAll(shotsDir, 0o755); merr != nil {
		t.Fatal(merr)
	}
	evidencePath := filepath.Join(shotsDir, "assertions.json")
	requiredShots := []string{
		"01-b-bridge-empty.png", "02-b-invite-code.png", "03-a-bridge-page.png",
		"04-a-join-wizard.png", "05-a-join-pending.png", "06-b-todo-bridge-request.png",
		"07-b-bridge-connected.png", "08-b-map-bridge-node.png", "09-b-peer-edited.png",
		"10-b-peer-quarantined.png", "11-b-manual-pin-wizard.png", "12-b-viewer-readonly.png",
		"13-b-delete-confirm.png", "14-b-peer-deleted.png",
	}
	for _, s := range append(requiredShots, "assertions.json") {
		_ = os.Remove(filepath.Join(shotsDir, s))
	}
	idB := env.b.Bridge.Identity()
	idA := env.a.Bridge.Identity()
	cdpAddr := freeAddr(t)
	port := cdpAddr[strings.LastIndex(cdpAddr, ":")+1:]
	userData := t.TempDir()
	cmdEnv := append([]string{}, os.Environ()...)
	add := func(k, v string) {
		cmdEnv = append(cmdEnv, k+"="+v)
	}
	add("R20_BROWSER", browser)
	add("R20_CDP_PORT", port)
	add("R20_USER_DATA_DIR", userData)
	add("R20_BASE_A", env.baseA)
	add("R20_BASE_B", env.baseB)
	add("R20_TOKEN_A_OPS", opsA)
	add("R20_TOKEN_B_ADMIN", adminB)
	add("R20_TOKEN_B_VIEWER", viewerB)
	add("R20_SHOTS_DIR", shotsDir)
	add("R20_EVIDENCE_PATH", evidencePath)
	add("R20_EXPECT_B_FP", idB["fingerprint"].(string))
	add("R20_EXPECT_B_PUB", idB["public_key"].(string))
	add("R20_EXPECT_A_FP", idA["fingerprint"].(string))
	ctx, cancel := context.WithTimeout(context.Background(), 240*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, nodePath, driver)
	cmd.Env = cmdEnv
	cmd.Dir = filepath.Dir(driver)
	outPath := filepath.Join(shotsDir, "driver.log")
	outFile, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout = outFile
	cmd.Stderr = outFile
	runErr := cmd.Run()
	_ = outFile.Close()
	rawOut, _ := os.ReadFile(outPath)
	text := string(rawOut)
	t.Logf("ui driver output:\n%s", text)
	if runErr != nil {
		if ctx.Err() == context.DeadlineExceeded {
			t.Fatalf("console UI e2e timed out: %v\n%s", runErr, text)
		}
		t.Fatalf("console UI e2e failed: %v\n%s", runErr, text)
	}
	rawEv, rerr := os.ReadFile(evidencePath)
	if rerr != nil {
		t.Fatalf("ui evidence missing: %v", rerr)
	}
	var ev struct {
		Pass   bool `json:"pass"`
		Checks []struct {
			Name string `json:"name"`
		} `json:"checks"`
	}
	if jerr := json.Unmarshal(rawEv, &ev); jerr != nil || !ev.Pass {
		t.Fatalf("ui evidence not passing: %v %s", jerr, string(rawEv))
	}
	if len(ev.Checks) < 8 {
		t.Fatalf("ui evidence checks too few: %d", len(ev.Checks))
	}
	seen := map[string]string{}
	for _, s := range requiredShots {
		raw, serr := os.ReadFile(filepath.Join(shotsDir, s))
		if serr != nil || len(raw) == 0 {
			t.Fatalf("ui evidence screenshot missing or empty: %s (%v)", s, serr)
		}
		sum := sha256.Sum256(raw)
		key := string(sum[:])
		if prev, dup := seen[key]; dup {
			t.Fatalf("ui screenshots must be distinct: %s equals %s", s, prev)
		}
		seen[key] = s
	}
	if v, aerr := env.a.Audit.Verify(); aerr != nil || !v.Valid {
		t.Fatalf("hub-a audit invalid after UI e2e: %+v err=%v", v, aerr)
	}
	if v, berr := env.b.Audit.Verify(); berr != nil || !v.Valid {
		t.Fatalf("hub-b audit invalid after UI e2e: %+v err=%v", v, berr)
	}
	for _, dec := range []string{"bridge_invitation_created", "bridge_join_approved", "bridge_peer_added", "bridge_peer_updated", "bridge_peer_quarantined", "bridge_peer_unquarantined", "bridge_peer_removed"} {
		if !r19HasAudit(env.b, dec, "") {
			t.Fatalf("hub-b UI e2e audit missing %s", dec)
		}
	}
	for _, dec := range []string{"bridge_join_started", "bridge_join_completed", "bridge_peer_added"} {
		if !r19HasAudit(env.a, dec, "") {
			t.Fatalf("hub-a UI e2e audit missing %s", dec)
		}
	}
}
