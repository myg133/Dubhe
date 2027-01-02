package ir

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	rawArgs := helperArgs()
	if len(rawArgs) > 0 && rawArgs[0] == "child" {
		pidFile := os.Getenv("HELPER_PIDFILE")
		if pidFile != "" {
			_ = os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())), 0o644)
		}
		time.Sleep(60 * time.Second)
		os.Exit(0)
	}
	opts := parseHelperArgs(rawArgs)
	if opts.mode == "empty" {
		os.Exit(0)
	}
	if opts.message == "orphan" {
		cmd := exec.Command(os.Args[0], "-test.run=TestHelperProcess", "--", "child")
		cmd.Env = os.Environ()
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			os.Exit(9)
		}
		os.Exit(0)
	}
	if opts.message == "spawn" || opts.spawn {
		cmd := exec.Command(os.Args[0], "-test.run=TestHelperProcess", "--", "child")
		cmd.Env = os.Environ()
		if err := cmd.Start(); err != nil {
			os.Exit(9)
		}
		time.Sleep(60 * time.Second)
		os.Exit(0)
	}
	if opts.fail {
		_, _ = os.Stderr.WriteString("failure secret=" + os.Getenv("DEMO_SECRET") + "\n")
		os.Exit(3)
	}
	if opts.sleepMs > 0 {
		time.Sleep(time.Duration(opts.sleepMs) * time.Millisecond)
	}
	if opts.large {
		_, _ = os.Stdout.WriteString(strings.Repeat("X", 500))
		os.Exit(0)
	}
	if opts.badJSON {
		_, _ = os.Stdout.WriteString("not-json-at-all")
		os.Exit(0)
	}
	if opts.yaml {
		_, _ = os.Stdout.WriteString("a: 1\nb: two\n")
		os.Exit(0)
	}
	payload := map[string]any{
		"message": opts.message, "mode": opts.mode, "sleep": opts.sleepMs,
		"allowed": os.Getenv("ALLOWED_VAR"), "denied": os.Getenv("SECRET_HOST_VAR"),
		"secret_env": os.Getenv("DEMO_SECRET"), "args": rawArgs,
	}
	_ = json.NewEncoder(os.Stdout).Encode(payload)
	os.Exit(0)
}

type helperOpts struct {
	message string
	mode    string
	sleepMs int
	spawn   bool
	fail    bool
	large   bool
	badJSON bool
	yaml    bool
}

func helperArgs() []string {
	args := os.Args
	for i, a := range args {
		if a == "--" {
			return args[i+1:]
		}
	}
	return nil
}

func parseHelperArgs(raw []string) helperOpts {
	opts := helperOpts{}
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case "--message":
			if i+1 < len(raw) {
				i++
				opts.message = raw[i]
			}
		case "--mode":
			if i+1 < len(raw) {
				i++
				opts.mode = raw[i]
			}
		case "--sleep":
			if i+1 < len(raw) {
				i++
				opts.sleepMs, _ = strconv.Atoi(raw[i])
			}
		case "--spawn-child":
			opts.spawn = true
		case "--fail":
			opts.fail = true
		case "--large":
			opts.large = true
		case "--badjson":
			opts.badJSON = true
		case "--yaml":
			opts.yaml = true
		}
	}
	return opts
}

func helperToolSpec(output string) map[string]any {
	args := []any{
		map[string]any{
			"name": "message", "description": "message", "flag": "--message", "shorthand": "-m", "required": true,
			"schema": map[string]any{"name": "string", "json_schema": map[string]any{"type": "string"}},
		},
		map[string]any{"name": "mode", "flag": "--mode", "schema": map[string]any{"name": "string", "json_schema": map[string]any{"type": "string"}}},
		map[string]any{"name": "sleep", "flag": "--sleep", "schema": map[string]any{"name": "integer", "json_schema": map[string]any{"type": "integer"}}},
		map[string]any{"name": "spawn", "flag": "--spawn-child", "schema": map[string]any{"name": "boolean", "json_schema": map[string]any{"type": "boolean"}}},
		map[string]any{"name": "fail", "flag": "--fail", "schema": map[string]any{"name": "boolean", "json_schema": map[string]any{"type": "boolean"}}},
		map[string]any{"name": "large", "flag": "--large", "schema": map[string]any{"name": "boolean", "json_schema": map[string]any{"type": "boolean"}}},
		map[string]any{"name": "badjson", "flag": "--badjson", "schema": map[string]any{"name": "boolean", "json_schema": map[string]any{"type": "boolean"}}},
		map[string]any{"name": "yaml", "flag": "--yaml", "schema": map[string]any{"name": "boolean", "json_schema": map[string]any{"type": "boolean"}}},
	}
	return map[string]any{
		"name": "helper", "description": "helper tool", "command": "helper",
		"subcommand": []string{"-test.run=TestHelperProcess", "--"},
		"args":       args, "output": output,
	}
}

func loadCLIHelperTool(t *testing.T, output string, maxOutput int, envAllow []string, credEnv map[string]any) *Tool {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	sha := hex.EncodeToString(sum[:])
	base := "http://127.0.0.1:1"
	cliSpec := map[string]any{"tools": []any{helperToolSpec(output)}}
	cliDecl := map[string]any{
		"executable": exe, "sha256": sha, "allowed_paths": []string{filepath.Dir(exe)},
		"env_allowlist": envAllow, "timeout_ms": 3000, "max_output_bytes": maxOutput,
	}
	if credEnv != nil {
		cliDecl["credential_env"] = credEnv
	}
	tool := map[string]any{
		"name": "test.cli", "kind": "cli", "target": "helper", "sensitivity": "S1", "side_effect": "read_only",
		"permissions": []string{"test.cli"}, "idempotent": true, "rollback": "none", "sensitivity_confirmed": true,
		"cli": cliDecl,
	}
	declMap := baseDecl(base, tool)
	dir, declRaw := writeIRPackage(t, minimalSpec(base, paramsMap(endpoint("GET", "/x", nil, nil))), cliSpec, nil, declMap)
	pkg, err := LoadPackage(dir, declRaw, Options{})
	if err != nil {
		t.Fatalf("load cli package: %v", err)
	}
	return pkg.Tools[0]
}

func TestCLIExecutionFixedArgvOutputsAndEnv(t *testing.T) {
	t.Setenv("GO_WANT_HELPER_PROCESS", "1")
	t.Setenv("ALLOWED_VAR", "allowed-value")
	t.Setenv("SECRET_HOST_VAR", "should-not-leak")
	t.Setenv("DEMO_SECRET", "TOPSECRET123")
	envAllow := []string{"GO_WANT_HELPER_PROCESS", "ALLOWED_VAR", "SystemRoot"}
	credEnv := map[string]any{"connection": "demo", "name": "token", "env": "DEMO_SECRET"}
	tool := loadCLIHelperTool(t, "json", 4096, envAllow, credEnv)
	resolver := func(ctx context.Context, connection, name string) (string, error) {
		return "TOPSECRET123", nil
	}
	res := tool.Invoke(context.Background(), map[string]any{"message": "hello; echo pwned"}, resolver)
	if res == nil || res.IsError {
		t.Fatalf("cli execution failed: %+v", res)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(res.RawText()), &parsed); err != nil {
		t.Fatalf("decode json output: %v text=%s", err, res.RawText())
	}
	if parsed["message"] != "hello; echo pwned" {
		t.Fatalf("fixed argv message mismatch: %+v", parsed)
	}
	if parsed["allowed"] != "allowed-value" || parsed["denied"] != "" {
		t.Fatalf("env allowlist not enforced: %+v", parsed)
	}
	if parsed["secret_env"] != "[REDACTED]" {
		t.Fatalf("credential was not injected and redacted: %+v", parsed)
	}
	if strings.Contains(res.RawText(), "TOPSECRET123") {
		t.Fatalf("credential leaked into result: %s", res.RawText())
	}
	argsAny, _ := parsed["args"].([]any)
	joined := ""
	for _, a := range argsAny {
		joined += a.(string) + "|"
	}
	if !strings.Contains(joined, "--message|hello; echo pwned|") {
		t.Fatalf("unexpected argv layout: %s", joined)
	}
}

func TestCLIOutputTruncationAndYAMLAndInvalidJSON(t *testing.T) {
	t.Setenv("GO_WANT_HELPER_PROCESS", "1")
	textTool := loadCLIHelperTool(t, "text", 64, []string{"GO_WANT_HELPER_PROCESS", "SystemRoot"}, nil)
	res := textTool.Invoke(context.Background(), map[string]any{"message": "m", "large": true}, nil)
	if res == nil || res.IsError {
		t.Fatalf("large output should truncate not fail: %+v", res)
	}
	if len(res.RawText()) > 120 {
		t.Fatalf("output not bounded: len=%d", len(res.RawText()))
	}
	structured, _ := res.StructuredContent.(map[string]any)
	if structured["truncated"] != true {
		t.Fatalf("truncated flag missing: %+v", structured)
	}
	yamlTool := loadCLIHelperTool(t, "yaml", 4096, []string{"GO_WANT_HELPER_PROCESS", "SystemRoot"}, nil)
	yres := yamlTool.Invoke(context.Background(), map[string]any{"message": "m", "yaml": true}, nil)
	if yres == nil || yres.IsError {
		t.Fatalf("yaml output failed: %+v", yres)
	}
	ymap, _ := yres.StructuredContent.(map[string]any)
	if ymap["a"] != float64(1) && ymap["a"] != 1 {
		t.Fatalf("yaml parsed content mismatch: %+v", ymap)
	}
	jsonTool := loadCLIHelperTool(t, "json", 4096, []string{"GO_WANT_HELPER_PROCESS", "SystemRoot"}, nil)
	jres := jsonTool.Invoke(context.Background(), map[string]any{"message": "m", "badjson": true}, nil)
	if jres == nil || !jres.IsError || !strings.Contains(jres.RawText(), "invalid_json_output") {
		t.Fatalf("invalid json output must fail: %+v", jres)
	}
}

func TestCLINonZeroExitDoesNotLeakStderrSecret(t *testing.T) {
	t.Setenv("GO_WANT_HELPER_PROCESS", "1")
	t.Setenv("DEMO_SECRET", "TOPSECRET123")
	tool := loadCLIHelperTool(t, "text", 4096, []string{"GO_WANT_HELPER_PROCESS", "SystemRoot"}, map[string]any{"connection": "demo", "name": "token", "env": "DEMO_SECRET"})
	resolver := func(ctx context.Context, connection, name string) (string, error) { return "TOPSECRET123", nil }
	res := tool.Invoke(context.Background(), map[string]any{"message": "m", "fail": true}, resolver)
	if res == nil || !res.IsError || !strings.Contains(res.RawText(), "command_failed") {
		t.Fatalf("nonzero exit must fail: %+v", res)
	}
	if strings.Contains(res.RawText(), "TOPSECRET123") {
		t.Fatalf("stderr secret leaked: %s", res.RawText())
	}
}

func TestCLIEmptyOutputForStructuredFormatsFails(t *testing.T) {
	t.Setenv("GO_WANT_HELPER_PROCESS", "1")
	cases := []struct {
		output string
		code   string
	}{
		{"json", "invalid_json_output"},
		{"yaml", "invalid_yaml_output"},
	}
	for _, tc := range cases {
		t.Run(tc.output, func(t *testing.T) {
			tool := loadCLIHelperTool(t, tc.output, 4096, []string{"GO_WANT_HELPER_PROCESS", "SystemRoot"}, nil)
			res := tool.Invoke(context.Background(), map[string]any{"message": "m", "mode": "empty"}, nil)
			if res == nil || !res.IsError || !strings.Contains(res.RawText(), tc.code) {
				t.Fatalf("empty %s stdout must fail with %s: %+v", tc.output, tc.code, res)
			}
		})
	}
	for _, output := range []string{"text", "none"} {
		t.Run(output, func(t *testing.T) {
			tool := loadCLIHelperTool(t, output, 4096, []string{"GO_WANT_HELPER_PROCESS", "SystemRoot"}, nil)
			res := tool.Invoke(context.Background(), map[string]any{"message": "m", "mode": "empty"}, nil)
			if res == nil || res.IsError {
				t.Fatalf("empty %s stdout should succeed: %+v", output, res)
			}
		})
	}
}

func TestCLIExecutableHashRecheckedPerInvocation(t *testing.T) {
	dir := t.TempDir()
	exe, sha := writeExecutable(t, dir, "demo-tool", "original-binary")
	base := "http://127.0.0.1:1"
	cliSpec := map[string]any{"tools": []any{map[string]any{
		"name": "demo", "command": "demo-tool", "subcommand": []string{}, "output": "text", "args": []any{},
	}}}
	tool := map[string]any{
		"name": "test.cli", "kind": "cli", "target": "demo", "sensitivity": "S1", "side_effect": "read_only",
		"permissions": []string{"test.cli"}, "idempotent": true, "rollback": "none", "sensitivity_confirmed": true,
		"cli": map[string]any{"executable": exe, "sha256": sha, "allowed_paths": []string{dir}, "timeout_ms": 1000},
	}
	specDir, raw := writeIRPackage(t, minimalSpec(base, paramsMap(endpoint("GET", "/x", nil, nil))), cliSpec, nil, baseDecl(base, tool))
	pkg, err := LoadPackage(specDir, raw, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("tampered-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	res := pkg.Tools[0].Invoke(context.Background(), map[string]any{}, nil)
	if res == nil || !res.IsError || !strings.Contains(res.RawText(), "hash mismatch") {
		t.Fatalf("per-exec hash mismatch must fail closed: %+v", res)
	}
}

func loadCLITimeoutHelperTool(t *testing.T, timeoutMs int) *Tool {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	sha := hex.EncodeToString(sum[:])
	base := "http://127.0.0.1:1"
	cliSpec := map[string]any{"tools": []any{helperToolSpec("json")}}
	tool := map[string]any{
		"name": "test.cli", "kind": "cli", "target": "helper", "sensitivity": "S1", "side_effect": "read_only",
		"permissions": []string{"test.cli"}, "idempotent": true, "rollback": "none", "sensitivity_confirmed": true,
		"cli": map[string]any{
			"executable": exe, "sha256": sha, "allowed_paths": []string{filepath.Dir(exe)},
			"env_allowlist": []string{"GO_WANT_HELPER_PROCESS", "HELPER_PIDFILE", "SystemRoot"},
			"timeout_ms":    timeoutMs, "max_output_bytes": 1024,
		},
	}
	dir, declRaw := writeIRPackage(t, minimalSpec(base, paramsMap(endpoint("GET", "/x", nil, nil))), cliSpec, nil, baseDecl(base, tool))
	pkg, err := LoadPackage(dir, declRaw, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return pkg.Tools[0]
}

func waitForPidFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err == nil {
			pid, perr := strconv.Atoi(strings.TrimSpace(string(raw)))
			if perr == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("child pid file missing: %s", path)
	return 0
}

func waitProcessDead(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for testProcessAlive(pid) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if testProcessAlive(pid) {
		testKillProcess(pid)
		t.Fatalf("child process %d still alive after timeout", pid)
	}
}

func TestCLITimeoutKillsOrphanedGrandchild(t *testing.T) {
	t.Setenv("GO_WANT_HELPER_PROCESS", "1")
	pidFile := filepath.Join(t.TempDir(), "orphan.pid")
	t.Setenv("HELPER_PIDFILE", pidFile)
	tool := loadCLITimeoutHelperTool(t, 900)
	res := tool.Invoke(context.Background(), map[string]any{"message": "orphan"}, nil)
	if res == nil || !res.IsError || !strings.Contains(res.RawText(), "tool_timeout") {
		t.Fatalf("orphan timeout expected: %+v", res)
	}
	pid := waitForPidFile(t, pidFile)
	waitProcessDead(t, pid)
}

func TestCLITimeoutKillsProcessTree(t *testing.T) {
	t.Setenv("GO_WANT_HELPER_PROCESS", "1")
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	t.Setenv("HELPER_PIDFILE", pidFile)
	exe, _ := os.Executable()
	raw, _ := os.ReadFile(exe)
	sum := sha256.Sum256(raw)
	sha := hex.EncodeToString(sum[:])
	base := "http://127.0.0.1:1"
	cliSpec := map[string]any{"tools": []any{helperToolSpec("json")}}
	tool := map[string]any{
		"name": "test.cli", "kind": "cli", "target": "helper", "sensitivity": "S1", "side_effect": "read_only",
		"permissions": []string{"test.cli"}, "idempotent": true, "rollback": "none", "sensitivity_confirmed": true,
		"cli": map[string]any{
			"executable": exe, "sha256": sha, "allowed_paths": []string{filepath.Dir(exe)},
			"env_allowlist": []string{"GO_WANT_HELPER_PROCESS", "HELPER_PIDFILE", "SystemRoot"},
			"timeout_ms":    800, "max_output_bytes": 1024,
		},
	}
	dir, declRaw := writeIRPackage(t, minimalSpec(base, paramsMap(endpoint("GET", "/x", nil, nil))), cliSpec, nil, baseDecl(base, tool))
	pkg, err := LoadPackage(dir, declRaw, Options{})
	if err != nil {
		t.Fatal(err)
	}
	res := pkg.Tools[0].Invoke(context.Background(), map[string]any{"message": "spawn"}, nil)
	if res == nil || !res.IsError || !strings.Contains(res.RawText(), "tool_timeout") {
		t.Fatalf("spawn timeout expected: %+v", res)
	}
	rawPid, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("child pid file missing: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(rawPid)))
	if err != nil || pid <= 0 {
		t.Fatalf("invalid child pid %q", string(rawPid))
	}
	deadline := time.Now().Add(2 * time.Second)
	for testProcessAlive(pid) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if testProcessAlive(pid) {
		testKillProcess(pid)
		t.Fatalf("child process %d still alive after timeout", pid)
	}
}
