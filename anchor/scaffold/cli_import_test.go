package scaffold

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentos/anchor/lint"
)

func writeCLIManifestForTest(t *testing.T, m cliImportManifest) string {
	t.Helper()
	dir := t.TempDir()
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func sampleCLIImportManifest() cliImportManifest {
	maxLen := 64
	hashA := strings.Repeat("a", 64)
	hashB := strings.Repeat("b", 64)
	return cliImportManifest{
		CLICommands: []cliImportCommand{
			{
				ID: "disk_usage", SkillID: "disk.usage", Name: "磁盘使用查询",
				Description: "只读查看磁盘使用摘要",
				Executable:  "/usr/bin/df", ExecutableSHA256: hashA,
				ArgTemplate: []string{"-h", "{target}"},
				Params: map[string]cliImportParam{
					"target": {Type: "string", Pattern: `^/[A-Za-z0-9_./-]{1,64}$`, MaxLength: &maxLen},
				},
				Cwd: "/", TimeoutMs: 3000, EnvAllowlist: []string{"LANG"},
				MaxOutputBytes: 4096, SideEffect: "read_only", Sensitivity: "S1", Approval: "none",
			},
			{
				ID: "service_restart", SkillID: "service.restart", Name: "重启白名单服务",
				Description: "重启指定白名单服务",
				Executable:  "/usr/bin/systemctl", ExecutableSHA256: hashB,
				Subcommand: "restart", AllowedSubcommands: []string{"restart"},
				ArgTemplate: []string{"{unit}"},
				Params: map[string]cliImportParam{
					"unit": {Type: "string", Enum: []string{"rsyslog.service", "cron.service"}, MaxLength: &maxLen},
				},
				Cwd: "/", TimeoutMs: 5000, MaxOutputBytes: 4096,
				SideEffect: "reversible_write", Sensitivity: "S2", Approval: "per_call", Confirm: true,
				Rollback: "none（可逆写：由流程再次重启或恢复服务；锚不自动回滚）",
			},
		},
	}
}

func TestScaffoldCLITemplateAnchor(t *testing.T) {
	manifestDir := writeCLIManifestForTest(t, sampleCLIImportManifest())
	opts := validBlankOpts(t)
	opts.Template = "cli"
	opts.ID = "ops-anchor"
	opts.System = "ops"
	opts.CLICommands = manifestDir
	res, err := New(opts)
	if err != nil {
		t.Fatalf("scaffold cli failed: %+v", err)
	}
	if res.DraftSkills != 2 {
		t.Fatalf("expected 2 draft skills, got %d", res.DraftSkills)
	}
	for _, rel := range []string{
		"internal/anchor/cli_exec.go",
		"internal/anchor/cli_exec_test.go",
		"internal/anchor/cli_glue.go",
		"cli_commands/manifest.json",
		"skills/disk.usage/1.0.0/manifest.json",
		"skills/service.restart/1.0.0/manifest.json",
	} {
		if _, statErr := os.Stat(filepath.Join(res.Dir, filepath.FromSlash(rel))); statErr != nil {
			t.Fatalf("missing generated file %s: %v", rel, statErr)
		}
	}
	toolsGen, rerr := os.ReadFile(filepath.Join(res.Dir, "internal", "anchor", "tools_gen.go"))
	if rerr != nil {
		t.Fatal(rerr)
	}
	for _, tool := range []string{"ops.disk_usage", "ops.service_restart"} {
		if !strings.Contains(string(toolsGen), tool) {
			t.Fatalf("tools_gen.go missing %s", tool)
		}
	}
	policyRaw, perr := os.ReadFile(filepath.Join(res.Dir, "deploy", "anchor-policy.json"))
	if perr != nil {
		t.Fatal(perr)
	}
	var policy map[string]any
	if jerr := json.Unmarshal(policyRaw, &policy); jerr != nil {
		t.Fatal(jerr)
	}
	commands, _ := policy["allowed_commands"].([]any)
	if len(commands) != 2 || commands[0] != "disk_usage" || commands[1] != "service_restart" {
		t.Fatalf("unexpected allowed_commands whitelist: %v", policy["allowed_commands"])
	}
	paths, _ := policy["allowed_paths"].([]any)
	if len(paths) != 1 || paths[0] != "/usr/bin" {
		t.Fatalf("unexpected allowed_paths whitelist: %v", policy["allowed_paths"])
	}
	cfgPath := filepath.Join(res.Dir, "deploy", "touchpoint.json")
	cfgRaw, cfgErr := os.ReadFile(cfgPath)
	if cfgErr != nil {
		t.Fatal(cfgErr)
	}
	var cfg map[string]any
	if jerr := json.Unmarshal(cfgRaw, &cfg); jerr != nil {
		t.Fatal(jerr)
	}
	contracts, _ := cfg["tool_contracts"].(map[string]any)
	writeContract, _ := contracts["ops.service_restart"].(map[string]any)
	if writeContract["sensitivity"] != "S2" || writeContract["side_effect"] != "reversible_write" {
		t.Fatalf("write contract governance fields unexpected: %v", writeContract)
	}
	readDir := filepath.Join(res.Dir, "skills", "disk.usage", "1.0.0")
	rep, lerr := lint.Lint(readDir, lint.Options{ConfigPath: cfgPath})
	if lerr != nil {
		t.Fatal(lerr)
	}
	if rep.Passed || resultStatus(rep, "LINT-10") != "reject" {
		t.Fatalf("draft skill should be blocked by LINT-10 until confirmed: %+v", rep)
	}
	confirmDraft(t, readDir)
	confirmDraft(t, filepath.Join(res.Dir, "skills", "service.restart", "1.0.0"))
	rep, lerr = lint.Lint(filepath.Join(res.Dir, "skills"), lint.Options{ConfigPath: cfgPath})
	if lerr != nil || !rep.Passed {
		t.Fatalf("confirmed cli skills should pass lint: %+v %v", rep, lerr)
	}
}

func TestScaffoldCLISudoAndCapabilityWhitelist(t *testing.T) {
	maxLen := 64
	hash := strings.Repeat("a", 64)
	sudoManifest := cliImportManifest{CLICommands: []cliImportCommand{
		{
			ID: "service_restart", Executable: "/usr/bin/systemctl", ExecutableSHA256: hash,
			Subcommand: "restart", AllowedSubcommands: []string{"restart"},
			ArgTemplate: []string{"{unit}"},
			Params: map[string]cliImportParam{
				"unit": {Type: "string", Enum: []string{"cron.service", "rsyslog.service"}, MaxLength: &maxLen},
			},
			Cwd: "/", TimeoutMs: 3000, MaxOutputBytes: 4096,
			SideEffect: "reversible_write", Sensitivity: "S2", Approval: "per_call", Confirm: true,
			Rollback: "none",
			Sudo: &cliImportSudo{
				Enabled: true, Binary: "/usr/bin/sudo", BinarySHA256: strings.Repeat("b", 64), User: "root",
				Rules: [][]string{{"/usr/bin/systemctl", "restart", "{unit}"}},
			},
		},
	}}
	manifestDir := writeCLIManifestForTest(t, sudoManifest)
	opts := validBlankOpts(t)
	opts.Template = "cli"
	opts.ID = "ops-anchor"
	opts.System = "ops"
	opts.CLICommands = manifestDir
	res, err := New(opts)
	if err != nil {
		t.Fatalf("scaffold cli sudo failed: %+v", err)
	}
	sudoers, rerr := os.ReadFile(filepath.Join(res.Dir, "deploy", "ops-anchor.sudoers.example"))
	if rerr != nil {
		t.Fatal(rerr)
	}
	lines := strings.Split(strings.TrimSpace(string(sudoers)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "NOPASSWD: /usr/bin/systemctl restart cron.service") || !strings.Contains(lines[1], "NOPASSWD: /usr/bin/systemctl restart rsyslog.service") {
		t.Fatalf("sudoers example unexpected: %s", string(sudoers))
	}
	if strings.Contains(string(sudoers), "ALL,") || strings.Contains(string(sudoers), "*") {
		t.Fatalf("sudoers example must not use wildcards: %s", string(sudoers))
	}
	manifestRaw, merr := os.ReadFile(filepath.Join(res.Dir, "cli_commands", "manifest.json"))
	if merr != nil {
		t.Fatal(merr)
	}
	if !strings.Contains(string(manifestRaw), "\"sudo\"") {
		t.Fatalf("generated manifest missing sudo: %s", string(manifestRaw))
	}
	policyRaw, perr := os.ReadFile(filepath.Join(res.Dir, "deploy", "anchor-policy.json"))
	if perr != nil {
		t.Fatal(perr)
	}
	var policy map[string]any
	if jerr := json.Unmarshal(policyRaw, &policy); jerr != nil {
		t.Fatal(jerr)
	}
	caps, _ := policy["allowed_capabilities"].([]any)
	if len(caps) != 0 {
		t.Fatalf("allowed_capabilities must default empty fail-closed: %v", policy["allowed_capabilities"])
	}
	if policy["audit_file"] == "" {
		t.Fatalf("audit_file missing from policy: %v", policy)
	}
	capManifest := cliImportManifest{CLICommands: []cliImportCommand{
		{
			ID: "net_listen", Executable: "/usr/bin/ss", ExecutableSHA256: hash,
			ArgTemplate: []string{"-lnt"}, Params: map[string]cliImportParam{},
			Cwd: "/", TimeoutMs: 3000, MaxOutputBytes: 4096,
			SideEffect: "read_only", Sensitivity: "S1", Approval: "none",
			Capabilities: []string{"CAP_NET_BIND_SERVICE"},
		},
	}}
	capDir := writeCLIManifestForTest(t, capManifest)
	capOpts := validBlankOpts(t)
	capOpts.Template = "cli"
	capOpts.ID = "ops-cap-anchor"
	capOpts.System = "ops"
	capOpts.CLICommands = capDir
	capRes, err := New(capOpts)
	if err != nil {
		t.Fatalf("scaffold cli capability failed: %+v", err)
	}
	capManifestRaw, cmerr := os.ReadFile(filepath.Join(capRes.Dir, "cli_commands", "manifest.json"))
	if cmerr != nil {
		t.Fatal(cmerr)
	}
	if !strings.Contains(string(capManifestRaw), "CAP_NET_BIND_SERVICE") {
		t.Fatalf("generated cap manifest missing capabilities: %s", string(capManifestRaw))
	}
	sudoersCap, _ := os.ReadFile(filepath.Join(capRes.Dir, "deploy", "ops-cap-anchor.sudoers.example"))
	if len(sudoersCap) != 0 {
		t.Fatalf("capability-only anchor must not generate sudoers example: %s", string(sudoersCap))
	}
}

func TestBuildServiceFileElevationModes(t *testing.T) {
	sha := strings.Repeat("b", 64)
	base := func() *plan {
		return &plan{opts: Options{ID: "svc-anchor"}, port: 18090, tmpl: TemplateSpec{ID: "cli"}}
	}
	plain := buildServiceFile(base())
	if !strings.Contains(plain, "NoNewPrivileges=true\n") || !strings.Contains(plain, "CapabilityBoundingSet=\n") {
		t.Fatalf("plain unit hardening unexpected: %s", plain)
	}
	sudoPlan := base()
	sudoPlan.cliImport = &cliImportPlan{Manifest: cliImportManifest{CLICommands: []cliImportCommand{
		{ID: "restart", Executable: "/usr/bin/systemctl", ExecutableSHA256: sha, Sudo: &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "cron.service"}}}},
	}}}
	sudoUnit := buildServiceFile(sudoPlan)
	if !strings.Contains(sudoUnit, "NoNewPrivileges=false\n") || strings.Contains(sudoUnit, "CapabilityBoundingSet=\n") {
		t.Fatalf("sudo unit must disable NNP and avoid empty bounding set: %s", sudoUnit)
	}
	capPlan := base()
	capPlan.cliImport = &cliImportPlan{Manifest: cliImportManifest{CLICommands: []cliImportCommand{
		{ID: "net", Executable: "/usr/bin/ss", ExecutableSHA256: sha, ArgTemplate: []string{"-lnt"}, Cwd: "/", TimeoutMs: 1000, MaxOutputBytes: 1024, SideEffect: "read_only", Sensitivity: "S1", Capabilities: []string{"CAP_NET_BIND_SERVICE"}},
	}}}
	capUnit := buildServiceFile(capPlan)
	if !strings.Contains(capUnit, "NoNewPrivileges=true\n") || !strings.Contains(capUnit, "CapabilityBoundingSet=CAP_NET_BIND_SERVICE\n") || !strings.Contains(capUnit, "AmbientCapabilities=CAP_NET_BIND_SERVICE\n") {
		t.Fatalf("capability unit must grant bounded/ambient cap: %s", capUnit)
	}
}

func TestScaffoldCLIRejectsBadSudoAndCapabilities(t *testing.T) {
	sha := strings.Repeat("b", 64)
	cases := []struct {
		name string
		mod  func(*cliImportCommand)
	}{
		{"wildcard_rule", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "*"}}}
		}},
		{"all_rule", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "ALL"}}}
		}},
		{"shell_rule", func(c *cliImportCommand) {
			c.Executable = "/bin/bash"
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/bin/bash", "-c", "id"}}}
		}},
		{"python312_rule", func(c *cliImportCommand) {
			c.Executable = "/usr/bin/python3.12"
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/python3.12"}}}
		}},
		{"perl5_rule", func(c *cliImportCommand) {
			c.Executable = "/usr/bin/perl5"
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/perl5"}}}
		}},
		{"awk_rule", func(c *cliImportCommand) {
			c.Executable = "/usr/bin/awk"
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/awk"}}}
		}},
		{"busybox_rule", func(c *cliImportCommand) {
			c.Executable = "/bin/busybox"
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/bin/busybox"}}}
		}},
		{"Rscript_rule", func(c *cliImportCommand) {
			c.Executable = "/usr/bin/Rscript"
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/Rscript"}}}
		}},
		{"xargs_rule", func(c *cliImportCommand) {
			c.Executable = "/usr/bin/xargs"
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/xargs"}}}
		}},
		{"nice_rule", func(c *cliImportCommand) {
			c.Executable = "/usr/bin/nice"
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/nice"}}}
		}},
		{"find_rule", func(c *cliImportCommand) {
			c.Executable = "/usr/bin/find"
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/find"}}}
		}},
		{"timeout_rule", func(c *cliImportCommand) {
			c.Executable = "/usr/bin/timeout"
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/timeout"}}}
		}},
		{"systemd_run_rule", func(c *cliImportCommand) {
			c.Executable = "/usr/bin/systemd-run"
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemd-run"}}}
		}},
		{"nohup_rule", func(c *cliImportCommand) {
			c.Executable = "/usr/bin/nohup"
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/nohup"}}}
		}},
		{"busybox_static_rule", func(c *cliImportCommand) {
			c.Executable = "/bin/busybox-static"
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/bin/busybox-static"}}}
		}},
		{"busybox_nosuid_rule", func(c *cliImportCommand) {
			c.Executable = "/bin/busybox.nosuid"
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/bin/busybox.nosuid"}}}
		}},
		{"token_hash", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "#"}}}
		}},
		{"token_hash_mid", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "x#y"}}}
		}},
		{"token_regex", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "^.+$"}}}
		}},
		{"token_backslash", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "x\\"}}}
		}},
		{"token_backslash_mid", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "x\\y"}}}
		}},
		{"token_vtab", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "x\x0bALL"}}}
		}},
		{"token_ff", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "x\x0cALL"}}}
		}},
		{"token_semicolon", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", ";"}}}
		}},
		{"token_squote", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "'"}}}
		}},
		{"token_dquote", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "\""}}}
		}},
		{"token_percent", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "%"}}}
		}},
		{"token_bang", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "!"}}}
		}},
		{"token_tilde", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "~"}}}
		}},
		{"placeholder_without_enum", func(c *cliImportCommand) {
			c.Params["arg"] = cliImportParam{Type: "string"}
			c.ArgTemplate = append(c.ArgTemplate, "{arg}")
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "{arg}"}}}
		}},
		{"missing_binary_sha", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, Rules: [][]string{{"/usr/bin/systemctl", "restart", "cron.service"}}}
		}},
		{"bad_binary_sha", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: "abc", Rules: [][]string{{"/usr/bin/systemctl", "restart", "cron.service"}}}
		}},
		{"unknown_capability", func(c *cliImportCommand) {
			c.Capabilities = []string{"CAP_UNKNOWN"}
		}},
		{"sudo_and_capability", func(c *cliImportCommand) {
			c.Capabilities = []string{"CAP_KILL"}
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "cron.service"}}}
		}},
		{"exec_trailing_slash", func(c *cliImportCommand) {
			c.Executable = "/usr/bin/systemctl/"
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl/", "restart", "cron.service"}}}
		}},
		{"exec_dot_segment", func(c *cliImportCommand) {
			c.Executable = "/usr/bin/./systemctl"
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/./systemctl", "restart", "cron.service"}}}
		}},
		{"exec_double_slash", func(c *cliImportCommand) {
			c.Executable = "//usr/bin/systemctl"
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"//usr/bin/systemctl", "restart", "cron.service"}}}
		}},
		{"exec_dotdot_segment", func(c *cliImportCommand) {
			c.Executable = "/usr/bin/../bin/systemctl"
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/../bin/systemctl", "restart", "cron.service"}}}
		}},
		{"sudo_binary_trailing_slash", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, Binary: "/usr/bin/sudo/", BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "cron.service"}}}
		}},
		{"sudo_binary_dot_segment", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, Binary: "/usr/bin/./sudo", BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "cron.service"}}}
		}},
		{"sudo_arg_chrt_shell", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "chrt", "-r", "1", "/bin/sh"}}}
		}},
		{"sudo_arg_setsid_shell", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "setsid", "/bin/sh", "-c", "id"}}}
		}},
		{"sudo_arg_start_stop_daemon", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "start-stop-daemon", "--start", "--exec", "/bin/sh"}}}
		}},
		{"sudo_arg_run_parts", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "run-parts", "/tmp/x"}}}
		}},
		{"sudo_arg_systemd_inhibit", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "systemd-inhibit", "sleep", "1"}}}
		}},
		{"sudo_arg_pkexec", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "pkexec", "/bin/sh"}}}
		}},
		{"sudo_arg_java", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "java", "-jar", "app.jar"}}}
		}},
		{"sudo_arg_go", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "go", "version"}}}
		}},
		{"sudo_arg_pip", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "pip", "install", "pkg"}}}
		}},
		{"sudo_arg_npm", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "npm", "run", "build"}}}
		}},
		{"sudo_arg_dotnet", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "dotnet", "exec", "app.dll"}}}
		}},
		{"sudo_arg_apt", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "apt-get", "install", "pkg"}}}
		}},
		{"sudo_arg_gem", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "gem", "install", "pkg"}}}
		}},
		{"sudo_arg_cargo", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "cargo", "run"}}}
		}},
		{"sudo_arg_composer", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "composer", "exec", "x"}}}
		}},
		{"sudo_arg_conda", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "conda", "run", "x"}}}
		}},
		{"sudo_arg_mamba", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "mamba", "run", "x"}}}
		}},
		{"sudo_arg_brew", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "brew", "install", "x"}}}
		}},
		{"sudo_arg_path_trailing_slash", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "/usr/bin/sh/"}}}
		}},
		{"sudo_arg_path_dot_segment", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "/usr/bin/xargs/."}}}
		}},
		{"sudo_arg_path_double_slash", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "//usr/bin/xargs"}}}
		}},
		{"sudo_arg_path_dotdot", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "/usr/bin/../bin/xargs"}}}
		}},
		{"sudo_arg_dotdot_token", func(c *cliImportCommand) {
			c.Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", ".."}}}
		}},
	}
	for _, tc := range cases {
		m := sampleCLIImportManifest()
		tc.mod(&m.CLICommands[1])
		manifestDir := writeCLIManifestForTest(t, m)
		opts := validBlankOpts(t)
		opts.Template = "cli"
		opts.ID = "bad-cli-anchor"
		opts.System = "ops"
		opts.CLICommands = manifestDir
		if _, err := New(opts); err == nil || err.Code != 2 {
			t.Fatalf("case %s expected exit 2, got %+v", tc.name, err)
		}
	}
}

func TestScaffoldCLISudoWrapperAndPathRejected(t *testing.T) {
	sha := strings.Repeat("b", 64)
	cmd := &cliImportCommand{Executable: "/usr/bin/systemctl"}
	badRules := [][]string{
		{"/usr/bin/systemctl", "chrt", "-r", "1", "/bin/sh", "-c", "id"},
		{"/usr/bin/systemctl", "xargs", "sh", "-c", "id"},
		{"/usr/bin/systemctl", "find", ".", "-exec", "sh"},
		{"/usr/bin/systemctl", "env", "sh"},
		{"/usr/bin/systemctl", "systemd-run", "sh"},
		{"/usr/bin/systemctl", "nice", "sh"},
		{"/usr/bin/systemctl", "timeout", "5", "sh"},
		{"/usr/bin/systemctl", "setsid", "/bin/sh"},
		{"/usr/bin/systemctl", "pkexec", "/bin/sh"},
		{"/usr/bin/systemctl", "start-stop-daemon", "--start", "--exec", "/bin/sh"},
		{"/usr/bin/systemctl", "nohup", "sh"},
		{"/usr/bin/systemctl", "run-parts", "/tmp/x"},
		{"/usr/bin/systemctl", "systemd-inhibit", "sleep", "1"},
		{"/usr/bin/systemctl", "java", "-jar", "/tmp/x.jar"},
		{"/usr/bin/systemctl", "go", "run", "/tmp/x.go"},
		{"/usr/bin/systemctl", "pip", "install", "/tmp/x"},
		{"/usr/bin/systemctl", "npm", "run", "build"},
		{"/usr/bin/systemctl", "dotnet", "exec", "app.dll"},
		{"/usr/bin/systemctl", "dpkg", "-i", "x.deb"},
		{"/usr/bin/systemctl", "apt-get", "install", "pkg"},
		{"/usr/bin/systemctl", "rpm", "-i", "x.rpm"},
		{"/usr/bin/systemctl", "gem", "install", "pkg"},
		{"/usr/bin/systemctl", "cargo", "run"},
		{"/usr/bin/systemctl", "composer", "exec", "x"},
		{"/usr/bin/systemctl", "conda", "run", "x"},
		{"/usr/bin/systemctl", "mamba", "run", "x"},
		{"/usr/bin/systemctl", "brew", "install", "x"},
		{"/usr/bin/systemctl", "restart", "/bin/bash"},
		{"/usr/bin/systemctl", "restart", "/usr/bin/SH"},
		{"/usr/bin/systemctl", "restart", "SH.EXE"},
		{"/usr/bin/systemctl", "restart", "BASH.EXE"},
		{"/usr/bin/systemctl", "restart", "python3.13"},
		{"/usr/bin/systemctl", "restart", "perl5"},
		{"/usr/bin/systemctl", "restart", "bash-5.1"},
		{"/usr/bin/systemctl", "restart", "busybox"},
		{"/usr/bin/systemctl", "restart", "busybox-suid"},
		{"/usr/bin/systemctl", "restart", "busybox.nosuid"},
		{"/usr/bin/systemctl", "restart", "busybox-static"},
		{"/usr/bin/systemctl", "restart", "/usr/bin/sh/"},
		{"/usr/bin/systemctl", "restart", "/usr/bin/xargs/."},
		{"/usr/bin/systemctl", "restart", "//usr/bin/xargs"},
		{"/usr/bin/systemctl", "restart", "/usr/bin/../bin/xargs"},
		{"/usr/bin/systemctl", "restart", ".."},
	}
	for _, rule := range badRules {
		if err := cliImportValidateSudoRule(cmd, rule); err == nil {
			t.Fatalf("sudo rule must be rejected: %v", rule)
		}
	}
	badExecutables := []string{
		"/bin/sh", "/bin/bash", "/usr/bin/SH", "/usr/bin/SH.EXE", "/usr/bin/BASH.EXE",
		"/usr/bin/chrt", "/usr/bin/setsid", "/usr/bin/start-stop-daemon", "/usr/bin/run-parts",
		"/usr/bin/systemd-inhibit", "/usr/bin/systemd-run", "/usr/bin/pkexec", "/usr/bin/xargs",
		"/usr/bin/find", "/usr/bin/env", "/usr/bin/nice", "/usr/bin/timeout", "/usr/bin/nohup",
		"/usr/bin/java", "/usr/bin/java17", "/usr/bin/go", "/usr/bin/pip",
		"/usr/bin/npm", "/usr/bin/dotnet", "/usr/bin/dpkg", "/usr/bin/rpm", "/usr/bin/apt-get",
		"/usr/bin/yum", "/usr/bin/dnf", "/usr/bin/apk", "/usr/bin/gem", "/usr/bin/cargo",
		"/usr/bin/composer", "/usr/bin/conda", "/usr/bin/mamba", "/usr/bin/brew",
		"/usr/bin/python3.13", "/bin/busybox-suid",
	}
	for _, exe := range badExecutables {
		badCmd := &cliImportCommand{Executable: exe}
		if err := cliImportValidateSudoRule(badCmd, []string{exe}); err == nil {
			t.Fatalf("sudo rule executable must be rejected: %s", exe)
		}
	}
	goodArgs := []string{
		"ssh", "sshd", "sshd.service", "docker", "docker.service", "docker-compose",
		"snapd", "snapd.service", "node_exporter", "node_exporter.service",
		"apt-daily.service", "apt-daily.timer", "dnf-makecache.service", "nix-daemon.service",
		"pipenv", "gemini", "cron.service", "nginx.service", "postgresql.service",
		"systemd-resolved.service", "/etc/systemd/system/x.service",
	}
	for _, arg := range goodArgs {
		rule := []string{"/usr/bin/systemctl", "restart", arg}
		if err := cliImportValidateSudoRule(cmd, rule); err != nil {
			t.Fatalf("good rule rejected for arg %q: %v", arg, err)
		}
	}
	if !cliImportPathCanonical("/") || !cliImportPathCanonical("/usr/bin/systemctl") || cliImportPathCanonical("/usr/bin/systemctl/") || cliImportPathCanonical("/usr/bin/./systemctl") || cliImportPathCanonical("//usr/bin/systemctl") || cliImportPathCanonical("/usr/bin/../bin/systemctl") || cliImportPathCanonical("/usr/bin/\tsystemctl") || cliImportPathCanonical("/usr/bin/systemctl\n") {
		t.Fatalf("path canonicalization unexpected")
	}
	goodRule := []string{"/usr/bin/systemctl", "restart", "cron.service"}
	if err := cliImportValidateSudoRule(cmd, goodRule); err != nil {
		t.Fatalf("good rule rejected: %v", err)
	}
	p := &plan{cliImport: &cliImportPlan{Manifest: cliImportManifest{CLICommands: []cliImportCommand{{
		ID: "service_restart", Executable: "/usr/bin/systemctl", ExecutableSHA256: sha,
		Sudo: &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "chrt", "-r", "1", "/bin/sh"}}},
	}}}}}
	if got := cliImportSudoersContent(p); got != "" {
		t.Fatalf("sudoers generation must reject wrapper token rule: %q", got)
	}
	if cliImportSudoRuleTokensSafe([]string{"/usr/bin/systemctl", "restart", "/usr/bin/xargs/."}) {
		t.Fatalf("sudoers token assertion must reject non-canonical path")
	}
}

func TestScaffoldCLISudoEnumInjectionRejected(t *testing.T) {
	sha := strings.Repeat("b", 64)
	badValues := []string{"cron.service\nALL", "cron.service,/bin/sh", "ALL", "all", "cron service", "a=b", "a:b", "a[b]", "a*b", "a?b", "{unit}", "#", "x#y", "^.+$", "x\\", ";", "'", "\"", "%", "!", "~", "x\\y", "x\x0bALL", "x\x0cALL"}
	for _, bad := range badValues {
		m := sampleCLIImportManifest()
		c := &m.CLICommands[1]
		c.Params["unit"] = cliImportParam{Type: "string", Enum: []string{"cron.service", bad}, MaxLength: intPtr(128)}
		c.Sudo = &cliImportSudo{Enabled: true, Binary: "/usr/bin/sudo", BinarySHA256: sha, User: "root", Rules: [][]string{{"/usr/bin/systemctl", "restart", "{unit}"}}}
		manifestDir := writeCLIManifestForTest(t, m)
		opts := validBlankOpts(t)
		opts.Template = "cli"
		opts.ID = "bad-cli-anchor"
		opts.System = "ops"
		opts.CLICommands = manifestDir
		if _, err := New(opts); err == nil || err.Code != 2 {
			t.Fatalf("bad enum %q expected exit 2, got %+v", bad, err)
		}
	}
}

func intPtr(v int) *int { return &v }

func TestScaffoldCLIRejectsMixedSudoAndCapabilities(t *testing.T) {
	sha := strings.Repeat("b", 64)
	m := sampleCLIImportManifest()
	m.CLICommands[0].Capabilities = []string{"CAP_KILL"}
	m.CLICommands[1].Sudo = &cliImportSudo{Enabled: true, BinarySHA256: sha, Rules: [][]string{{"/usr/bin/systemctl", "restart", "{unit}"}}}
	manifestDir := writeCLIManifestForTest(t, m)
	opts := validBlankOpts(t)
	opts.Template = "cli"
	opts.ID = "mixed-cli-anchor"
	opts.System = "ops"
	opts.CLICommands = manifestDir
	if _, err := New(opts); err == nil || err.Code != 2 || !strings.Contains(err.Message, "mix sudo and capabilities") {
		t.Fatalf("mixed sudo+capabilities manifest must be rejected with exit 2, got %+v", err)
	}
}

func TestScaffoldCLITemplateRejectsBadManifest(t *testing.T) {
	m := sampleCLIImportManifest()
	m.CLICommands[1].Approval = ""
	manifestDir := writeCLIManifestForTest(t, m)
	opts := validBlankOpts(t)
	opts.Template = "cli"
	opts.ID = "bad-cli-anchor"
	opts.System = "ops"
	opts.CLICommands = manifestDir
	_, err := New(opts)
	if err == nil || err.Code != 2 || !strings.Contains(err.Message, "approval") {
		t.Fatalf("expected exit 2 approval rejection, got %+v", err)
	}
	if _, statErr := os.Stat(filepath.Join(opts.Out, opts.ID)); statErr == nil {
		t.Fatalf("rejected manifest must not create target dir")
	}
	opts2 := validBlankOpts(t)
	opts2.CLICommands = manifestDir
	if _, err := New(opts2); err == nil || err.Code != 2 {
		t.Fatalf("expected --cli-commands rejected for non-cli template, got %+v", err)
	}
}
