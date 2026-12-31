package tests

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestR25ConsoleUICapabilityGrantsEndToEnd(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available for headless browser UI test")
	}
	browser := ms07FindBrowser()
	if browser == "" {
		t.Skip("no chromium/edge browser available for headless UI test")
	}
	driver, err := filepath.Abs("bridge_grants_ui_driver.mjs")
	if err != nil {
		t.Fatal(err)
	}
	if _, serr := os.Stat(driver); serr != nil {
		t.Fatalf("ui driver missing: %v", serr)
	}
	env := r23StartEnv(t)
	opsB := env.mint("b", "ops.zhang", []string{"platform_ops", "oncall"}, []string{"*"}, "S3")
	approverB := env.mint("b", "approver-b", []string{"approver"}, []string{"*"}, "S1")
	shotsDir, err := filepath.Abs(filepath.Join("..", "var", "federation-ui-evidence", "ui-e2e"))
	if err != nil {
		t.Fatal(err)
	}
	if merr := os.MkdirAll(shotsDir, 0o755); merr != nil {
		t.Fatal(merr)
	}
	evidencePath := filepath.Join(shotsDir, "assertions.json")
	requiredShots := []string{
		"01-grants-empty.png", "02-grant-create-modal.png", "03-outbound-pending.png",
		"04-both-pending.png", "05-grant-approve-modal.png", "06-grants-active.png",
		"07-grant-suspend-modal.png", "08-grant-suspended.png", "09-grant-revoke-modal.png",
		"10-grant-revoked.png",
	}
	for _, s := range append(requiredShots, "assertions.json") {
		_ = os.Remove(filepath.Join(shotsDir, s))
	}
	cdpAddr := freeAddr(t)
	port := cdpAddr[strings.LastIndex(cdpAddr, ":")+1:]
	userData := uiProfileDir(t)
	cmdEnv := append([]string{}, os.Environ()...)
	add := func(k, v string) {
		cmdEnv = append(cmdEnv, k+"="+v)
	}
	add("R25_BROWSER", browser)
	add("R25_CDP_PORT", port)
	add("R25_USER_DATA_DIR", userData)
	add("R25_BASE_B", env.baseB)
	add("R25_TOKEN_OPS", opsB)
	add("R25_TOKEN_APPROVER", approverB)
	add("R25_SHOTS_DIR", shotsDir)
	add("R25_EVIDENCE_PATH", evidencePath)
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
	grants := r23GrantList(t, env.b.ControlAddr(), "test-admin-token", "hub-a")
	var outGrant, inGrant map[string]any
	for _, g := range grants {
		if g["skill_id"] != "alert-triage" {
			continue
		}
		if g["direction"] == "outbound_expose" {
			outGrant = g
		}
		if g["direction"] == "inbound_use" {
			inGrant = g
		}
	}
	if outGrant == nil || outGrant["state"] != "revoked" {
		t.Fatalf("outbound grant should be revoked after UI flow: %v", outGrant)
	}
	if inGrant == nil || inGrant["state"] != "active" {
		t.Fatalf("inbound grant should be active after UI flow: %v", inGrant)
	}
	for _, dec := range []string{"bridge_capability_grant_requested", "bridge_capability_grant_approved", "bridge_capability_grant_suspended", "bridge_capability_grant_revoked"} {
		if !r19HasAudit(env.b, dec, "") {
			t.Fatalf("hub-b UI e2e audit missing %s", dec)
		}
	}
	if v, aerr := env.a.Audit.Verify(); aerr != nil || !v.Valid {
		t.Fatalf("hub-a audit invalid after UI e2e: %+v err=%v", v, aerr)
	}
	if v, berr := env.b.Audit.Verify(); berr != nil || !v.Valid {
		t.Fatalf("hub-b audit invalid after UI e2e: %+v err=%v", v, berr)
	}
	code, _ := r20Control(t, http.MethodGet, env.b.ControlAddr(), "/api/admin/bridge/peers/hub-a/capability-grants", "test-admin-token", nil)
	if code != http.StatusOK {
		t.Fatalf("grant list control api failed: %d", code)
	}
}
