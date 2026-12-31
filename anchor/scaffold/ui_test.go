package scaffold

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentos/anchor/lint"
)

func TestScaffoldUIAnchor(t *testing.T) {
	opts := Options{Kind: "business", Template: "ui", ID: "erp-ui-anchor", System: "erp", Dept: "it-ops", Out: t.TempDir(), Port: 0}
	res, err := New(opts)
	if err != nil {
		t.Fatalf("scaffold ui failed: %+v", err)
	}
	if !res.OK || res.Template != "ui" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if !strings.Contains(res.SelfCheck, "go test ./... ok") || !strings.Contains(res.SelfCheck, "baseline lint ok (4/4)") {
		t.Fatalf("ui self-check incomplete: %s", res.SelfCheck)
	}
	for _, rel := range []string{
		"internal/anchor/desktop_types.go",
		"internal/anchor/desktop_config.go",
		"internal/anchor/desktop_policy.go",
		"internal/anchor/desktop_audit.go",
		"internal/anchor/desktop_mask.go",
		"internal/anchor/desktop_args.go",
		"internal/anchor/desktop_service.go",
		"internal/anchor/desktop_platform.go",
		"internal/anchor/desktop_platform_windows.go",
		"internal/anchor/desktop_platform_linux.go",
		"internal/anchor/desktop_platform_darwin.go",
		"internal/anchor/desktop_glue.go",
		"internal/anchor/desktop_test.go",
		"deploy/install.ps1",
		"skills/desktop_sense/1.0.0/manifest.json",
		"skills/desktop_sense/1.0.0/procedure.json",
		"skills/desktop_sense/1.0.0/SKILL.md",
	} {
		if _, statErr := os.Stat(filepath.Join(res.Dir, filepath.FromSlash(rel))); statErr != nil {
			t.Errorf("missing generated file %s: %v", rel, statErr)
		}
	}
	cfgPath := filepath.Join(res.Dir, "deploy", "touchpoint.json")
	cfgRaw, rerr := os.ReadFile(cfgPath)
	if rerr != nil {
		t.Fatal(rerr)
	}
	var cfg map[string]any
	if jerr := json.Unmarshal(cfgRaw, &cfg); jerr != nil {
		t.Fatal(jerr)
	}
	if cfg["mcp_server_name"] != "desktop" {
		t.Fatalf("ui mcp_server_name unexpected: %v", cfg["mcp_server_name"])
	}
	desktop, ok := cfg["desktop"].(map[string]any)
	if !ok || desktop["enabled"] != true {
		t.Fatalf("desktop section missing or disabled: %v", cfg["desktop"])
	}
	allowed, _ := desktop["allowed_processes"].([]any)
	if len(allowed) != 1 {
		t.Fatalf("allowed_processes placeholder missing: %v", desktop["allowed_processes"])
	}
	entry, _ := allowed[0].(map[string]any)
	if entry["id"] != "erp-client" || !strings.HasPrefix(entry["sha256"].(string), "sha256:") {
		t.Fatalf("allowed_processes entry unexpected: %v", entry)
	}
	if !strings.HasPrefix(entry["exe_path"].(string), `C:\Program Files\`) {
		t.Fatalf("ui placeholder exe_path must target windows host: %v", entry["exe_path"])
	}
	sig, _ := entry["signature"].(map[string]any)
	if sig["required"] != true || sig["type"] != "authenticode" || sig["subject"] == "" {
		t.Fatalf("signature requirement unexpected: %v", entry["signature"])
	}
	region, _ := desktop["region_lock"].(map[string]any)
	displays, _ := region["allow_displays"].([]any)
	if region["mode"] != "window" || len(displays) != 1 || displays[0] != float64(1) {
		t.Fatalf("region_lock unexpected: %v", desktop["region_lock"])
	}
	if desktop["audit_file"] == "" || desktop["desktop_estop"] == nil || desktop["screenshot"] == nil {
		t.Fatalf("desktop policy fields incomplete: %v", desktop)
	}
	if !strings.HasPrefix(desktop["audit_file"].(string), `C:\ProgramData\AgentOS\erp-ui-anchor\`) {
		t.Fatalf("ui deployment paths must be windows host paths: %v", desktop["audit_file"])
	}
	if _, hasInput := desktop["input"]; hasInput {
		t.Fatalf("default ui template must not enable desktop input: %v", desktop["input"])
	}
	if _, hasSession := desktop["session_approval"]; hasSession {
		t.Fatalf("default ui template must not generate session approval: %v", desktop["session_approval"])
	}
	if _, statErr := os.Stat(filepath.Join(res.Dir, "deploy", "erp-ui-anchor-mcp.service")); statErr == nil {
		t.Fatal("ui template must not generate linux systemd unit")
	}
	readmeRaw, rerr := os.ReadFile(filepath.Join(res.Dir, "README.md"))
	if rerr != nil {
		t.Fatal(rerr)
	}
	if !strings.Contains(string(readmeRaw), "deploy\\install.ps1") || !strings.Contains(string(readmeRaw), "Windows 宿主") {
		t.Fatalf("ui README missing windows deployment guidance: %s", string(readmeRaw))
	}
	if !strings.Contains(string(readmeRaw), "CN=<值>") || !strings.Contains(string(readmeRaw), "Audit") && !strings.Contains(string(readmeRaw), "审计") {
		t.Fatalf("ui README signature/audit wording missing: %s", string(readmeRaw))
	}
	installRaw, ierr := os.ReadFile(filepath.Join(res.Dir, "deploy", "install.ps1"))
	if ierr != nil {
		t.Fatal(ierr)
	}
	for _, token := range []string{"/inheritance:r", "*S-1-5-18:(OI)(CI)F", "*S-1-5-32-544:(OI)(CI)F", ":(OI)(CI)M", "LogonType Interactive", "RunLevel Limited"} {
		if !strings.Contains(string(installRaw), token) {
			t.Fatalf("install.ps1 missing hardened ACL/task token %s", token)
		}
	}
	contracts, _ := cfg["tool_contracts"].(map[string]any)
	for _, tool := range []string{"desktop.window_list", "desktop.process_list", "desktop.screenshot"} {
		tc, found := contracts[tool].(map[string]any)
		if !found {
			t.Fatalf("missing tool contract %s", tool)
		}
		if tc["sensitivity"] != "S1" || tc["side_effect"] != "read_only" {
			t.Fatalf("unexpected desktop contract %s: %v", tool, tc)
		}
	}
	toolsGen, terr := os.ReadFile(filepath.Join(res.Dir, "internal", "anchor", "tools_gen.go"))
	if terr != nil {
		t.Fatal(terr)
	}
	for _, tool := range []string{"desktop.window_list", "desktop.process_list", "desktop.screenshot"} {
		if !strings.Contains(string(toolsGen), tool) {
			t.Errorf("tools_gen.go missing %s", tool)
		}
	}
	for _, tool := range []string{"desktop.window_focus", "desktop.mouse_click", "desktop.mouse_drag", "desktop.mouse_scroll", "desktop.key_press", "desktop.type_text"} {
		if strings.Contains(string(toolsGen), tool) {
			t.Errorf("default ui template must not generate input tool %s", tool)
		}
	}
	for _, rel := range []string{"internal/anchor/desktop_input.go", "internal/anchor/desktop_input_test.go"} {
		if _, statErr := os.Stat(filepath.Join(res.Dir, filepath.FromSlash(rel))); statErr == nil {
			t.Errorf("default ui template must not generate input source %s", rel)
		}
	}
	for _, rel := range []string{
		"internal/anchor/desktop_config.go",
		"internal/anchor/desktop_service.go",
		"internal/anchor/desktop_platform_windows.go",
		"internal/anchor/desktop_platform.go",
		"internal/anchor/desktop_glue.go",
		"internal/anchor/backend.go",
		"internal/anchor/audit.go",
	} {
		src, readErr := os.ReadFile(filepath.Join(res.Dir, filepath.FromSlash(rel)))
		if readErr != nil {
			t.Fatal(readErr)
		}
		for _, token := range []string{"SendInput", "FocusWindow", "MouseClick", "desktop_mouse_click", "desktop_window_focus", "SessionGrant", "desktop_input"} {
			if strings.Contains(string(src), token) {
				t.Errorf("default ui template source %s must not contain %s", rel, token)
			}
		}
	}
	for _, field := range []string{"display", "scale", "window_id", "desktop.screenshot"} {
		if !strings.Contains(string(toolsGen), field) {
			t.Errorf("screenshot input schema missing %s", field)
		}
	}
	skillDir := filepath.Join(res.Dir, "skills", "desktop_sense", "1.0.0")
	rep, lerr := lint.Lint(skillDir, lint.Options{ConfigPath: cfgPath, WithDesktop: true})
	if lerr != nil || !rep.Passed {
		t.Fatalf("desktop_sense failed lint: %+v %v", rep, lerr)
	}
	manifestRaw, merr := os.ReadFile(filepath.Join(skillDir, "manifest.json"))
	if merr != nil {
		t.Fatal(merr)
	}
	var manifest map[string]any
	if jerr := json.Unmarshal(manifestRaw, &manifest); jerr != nil {
		t.Fatal(jerr)
	}
	procs, _ := manifest["allowed_processes"].([]any)
	if len(procs) != 1 || procs[0] != "erp-client" {
		t.Fatalf("manifest allowed_processes unexpected: %v", manifest["allowed_processes"])
	}
}

func TestScaffoldUIAnchorWithDesktopInput(t *testing.T) {
	opts := Options{Kind: "business", Template: "ui", ID: "erp-ui-input", System: "erp", Dept: "it-ops", Out: t.TempDir(), Port: 0, WithDesktopInput: true, Shadow: true}
	res, err := New(opts)
	if err != nil {
		t.Fatalf("scaffold ui input failed: %+v", err)
	}
	if !strings.Contains(res.SelfCheck, "baseline lint ok (5/5)") {
		t.Fatalf("input self-check incomplete: %s", res.SelfCheck)
	}
	cfgPath := filepath.Join(res.Dir, "deploy", "touchpoint.json")
	cfgRaw, rerr := os.ReadFile(cfgPath)
	if rerr != nil {
		t.Fatal(rerr)
	}
	var cfg map[string]any
	if jerr := json.Unmarshal(cfgRaw, &cfg); jerr != nil {
		t.Fatal(jerr)
	}
	desktop, _ := cfg["desktop"].(map[string]any)
	if desktop["input"] == nil || desktop["session_approval"] == nil || desktop["local_confirm"] == nil {
		t.Fatalf("input config sections missing: %v", desktop)
	}
	inputCfg, _ := desktop["input"].(map[string]any)
	if inputCfg["enabled"] != true {
		t.Fatalf("input must be explicitly enabled with flag: %v", inputCfg)
	}
	sessCfg, _ := desktop["session_approval"].(map[string]any)
	if sessCfg["enabled"] != true || sessCfg["core_public_key"] == "" || sessCfg["state_file"] == "" {
		t.Fatalf("session approval config incomplete: %v", sessCfg)
	}
	allowed, _ := desktop["allowed_processes"].([]any)
	entry, _ := allowed[0].(map[string]any)
	if entry["max_instances"] != float64(1) {
		t.Fatalf("max_instances must be explicit 1: %v", entry)
	}
	contracts, _ := cfg["tool_contracts"].(map[string]any)
	inputTools := []string{"desktop.window_focus", "desktop.mouse_click", "desktop.mouse_drag", "desktop.mouse_scroll", "desktop.key_press", "desktop.type_text"}
	var declaredBounds map[string]any
	for _, tool := range inputTools {
		tc, found := contracts[tool].(map[string]any)
		if !found {
			t.Fatalf("missing input tool contract %s", tool)
		}
		if tc["sensitivity"] != "S2" || tc["side_effect"] != "reversible_write" || tc["approval"] != "session" || tc["bounds"] == nil {
			t.Fatalf("input contract declaration wrong %s: %v", tool, tc)
		}
		bounds, _ := tc["bounds"].(map[string]any)
		if bounds["max_steps"] != float64(8) || bounds["ttl_ms"] != float64(300000) || bounds["max_chars"] != float64(4000) || bounds["max_text_chars"] != float64(2000) {
			t.Fatalf("input contract bounds wrong %s: %v", tool, bounds)
		}
		declaredBounds = bounds
	}
	skillsCfg, _ := cfg["skills"].(map[string]any)
	current, _ := skillsCfg["current"].(map[string]any)
	if current["desktop_input"] != "1.0.0" {
		t.Fatalf("desktop_input skill not registered: %v", current)
	}
	shadow, _ := skillsCfg["shadow"].(map[string]any)
	shadowInput, _ := shadow["desktop_input"].(map[string]any)
	if shadowInput["stage"] != "shadow_read" {
		t.Fatalf("desktop_input must start in shadow_read: %v", shadow)
	}
	skillDir := filepath.Join(res.Dir, "skills", "desktop_input", "1.0.0")
	rep, lerr := lint.Lint(skillDir, lint.Options{ConfigPath: cfgPath, WithDesktop: true, Strict: true})
	if lerr != nil || !rep.Passed {
		t.Fatalf("desktop_input failed strict lint: %+v %v", rep, lerr)
	}
	manifestRaw, merr := os.ReadFile(filepath.Join(skillDir, "manifest.json"))
	if merr != nil {
		t.Fatal(merr)
	}
	var manifest map[string]any
	if jerr := json.Unmarshal(manifestRaw, &manifest); jerr != nil {
		t.Fatal(jerr)
	}
	if manifest["sensitivity"] != "S2" || manifest["approval"] != "session" {
		t.Fatalf("skill manifest sensitivity/approval wrong: %v", manifest)
	}
	manifestBounds, _ := manifest["bounds"].(map[string]any)
	for k, v := range declaredBounds {
		if manifestBounds[k] != v {
			t.Fatalf("skill manifest bounds mismatch on %s: manifest=%v contract=%v", k, manifestBounds[k], v)
		}
	}
	bound, _ := manifest["bound_tools"].([]any)
	if len(bound) != len(inputTools) {
		t.Fatalf("skill manifest bound_tools wrong: %v", bound)
	}
	toolsGen, terr := os.ReadFile(filepath.Join(res.Dir, "internal", "anchor", "tools_gen.go"))
	if terr != nil {
		t.Fatal(terr)
	}
	for _, tool := range inputTools {
		if !strings.Contains(string(toolsGen), tool) {
			t.Errorf("tools_gen.go missing input tool %s", tool)
		}
	}
	if !strings.Contains(string(toolsGen), "approvalRequired") || !strings.Contains(string(toolsGen), "desktop-session") && !strings.Contains(string(toolsGen), "max_steps") {
		t.Fatalf("tools_gen.go missing input approval/bounds annotations")
	}
	readmeRaw, rerr := os.ReadFile(filepath.Join(res.Dir, "README.md"))
	if rerr != nil {
		t.Fatal(rerr)
	}
	for _, token := range []string{"--with-desktop-input", "session_grant", "anchor_id", "window_scope", "shadow_read", "local_confirm", "max_instances", "masked_regions_truncated", "state_file"} {
		if !strings.Contains(string(readmeRaw), token) {
			t.Fatalf("input README missing %s", token)
		}
	}
}

func TestUITemplateInputFlagsValidated(t *testing.T) {
	base := Options{Kind: "business", Template: "ui", ID: "erp-ui-anchor", System: "erp", Dept: "it-ops", Out: t.TempDir(), WithDesktopInput: true}
	if _, err := New(base); err == nil || err.Code != 2 {
		t.Fatalf("with-desktop-input must require shadow: %+v", err)
	}
	base.Template = "blank"
	base.Shadow = true
	if _, err := New(base); err == nil || err.Code != 2 {
		t.Fatalf("with-desktop-input must be ui-only: %+v", err)
	}
}

func TestUITemplateRejectsOpenAPISwitches(t *testing.T) {
	base := Options{Kind: "business", Template: "ui", ID: "erp-ui-anchor", System: "erp", Dept: "it-ops", Out: t.TempDir(), AggregateByTag: true}
	if _, err := New(base); err == nil || err.Code != 2 {
		t.Fatalf("ui template must reject --aggregate-by-tag: %+v", err)
	}
	base.AggregateByTag = false
	base.ResponseWhitelist = true
	if _, err := New(base); err == nil || err.Code != 2 {
		t.Fatalf("ui template must reject --response-whitelist: %+v", err)
	}
}
