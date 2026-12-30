package mcpserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"strings"
	"testing"
	"time"
)

type fakeEntry struct {
	name string
	dir  bool
}

func (e fakeEntry) Name() string               { return e.name }
func (e fakeEntry) IsDir() bool                { return e.dir }
func (e fakeEntry) Type() fs.FileMode          { return 0 }
func (e fakeEntry) Info() (fs.FileInfo, error) { return nil, errors.New("unsupported") }

type fakeInfo struct {
	name string
	size int64
	mode fs.FileMode
}

func (i fakeInfo) Name() string       { return i.name }
func (i fakeInfo) Size() int64        { return i.size }
func (i fakeInfo) Mode() fs.FileMode  { return i.mode }
func (i fakeInfo) ModTime() time.Time { return time.Unix(0, 0) }
func (i fakeInfo) IsDir() bool        { return i.mode.IsDir() }
func (i fakeInfo) Sys() any           { return nil }

type fakeFS struct {
	files map[string]string
	dirs  map[string][]os.DirEntry
}

func newFakeFS() *fakeFS {
	return &fakeFS{files: map[string]string{}, dirs: map[string][]os.DirEntry{}}
}

func (f *fakeFS) ReadFile(name string) ([]byte, error) {
	if v, ok := f.files[name]; ok {
		return []byte(v), nil
	}
	return nil, errors.New("not found")
}

func (f *fakeFS) ReadDir(name string) ([]os.DirEntry, error) {
	if v, ok := f.dirs[name]; ok {
		return v, nil
	}
	return nil, errors.New("not found")
}

func (f *fakeFS) Lstat(name string) (os.FileInfo, error) {
	if v, ok := f.files[name]; ok {
		return fakeInfo{name: path.Base(name), size: int64(len(v)), mode: 0o644}, nil
	}
	return nil, errors.New("not found")
}

func (f *fakeFS) ReadTail(name string, maxBytes int64) ([]byte, error) {
	v, ok := f.files[name]
	if !ok {
		return nil, errors.New("not found")
	}
	return []byte(v), nil
}

func fixtureServer(t *testing.T) (*Server, *fakeFS) {
	t.Helper()
	f := newFakeFS()
	f.files["/proc/loadavg"] = "4.76 3.66 3.03 1/1455 10182\n"
	f.files["/proc/uptime"] = "4912352.53 38196785.86\n"
	f.files["/proc/cpuinfo"] = "processor\t: 0\nprocessor\t: 1\n"
	f.files["/proc/meminfo"] = "MemTotal: 5861796 kB\nMemFree: 85992 kB\nMemAvailable: 4827364 kB\nSwapTotal: 2621436 kB\nSwapFree: 2433108 kB\n"
	f.dirs["/proc"] = []os.DirEntry{fakeEntry{name: "8469", dir: true}, fakeEntry{name: "7792", dir: true}}
	f.files["/proc/8469/stat"] = "8469 (easytier-core) S 8197 1 1 0 -1 4194304 0 0 0 0 0 0 0 0 20 0 1 0 100 0 0"
	f.files["/proc/8469/statm"] = "1000 900 0 0 0 0 0"
	f.files["/proc/7792/stat"] = "7792 (cron) S 1 1 1 0 -1 4194304 0 0 0 0 0 0 0 0 20 0 1 0 100 0 0"
	f.files["/proc/7792/statm"] = "100 10 0 0 0 0 0"
	f.files["/etc/init.d/cron"] = "script"
	f.files["/sys/class/power_supply/battery/status"] = "Discharging\n"
	f.files["/sys/class/power_supply/battery/capacity"] = "53\n"
	f.files["/sys/class/power_supply/battery/temp"] = "300\n"
	f.files["/sys/class/power_supply/dc/online"] = "0\n"
	f.files["/sys/class/power_supply/usb/online"] = "0\n"
	f.files["/sys/class/net/wlan0/operstate"] = "up\n"
	f.files["/sys/class/net/tun0/operstate"] = "unknown\n"
	f.files["/proc/net/dev"] = "Inter-| Receive\n wlan0: 150240410655 1 0 0 0 0 0 0 153750401089 2 0 0 0 0 0 0\n tun0: 3427249439 1 0 0 0 0 0 0 83313231438 2 0 0 0 0 0 0\n"
	f.files["/var/log/chargec.log"] = "l1\nNow battery is: Charging.\ntoken=secretvalue x\n"
	runner := func(name string, args ...string) (string, error) {
		return "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/block/loop0 52428800 11534336 40894464 22% /\n", nil
	}
	srv := New(f, runner)
	srv.now = func() time.Time { return time.UnixMilli(1700000100000) }
	return srv, f
}

func rpcCall(t *testing.T, handler http.Handler, method string, params any) map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body)))
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("rpc response not json: %v %s", err, rec.Body.String())
	}
	return out
}

func toolCall(t *testing.T, handler http.Handler, name string, args map[string]any) (bool, string, map[string]any) {
	t.Helper()
	out := rpcCall(t, handler, "tools/call", map[string]any{"name": name, "arguments": args})
	raw, _ := json.Marshal(out)
	var resp struct {
		Result struct {
			Content           []map[string]any `json:"content"`
			StructuredContent map[string]any   `json:"structuredContent"`
			IsError           bool             `json:"isError"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("decode rpc: %v", err)
	}
	if resp.Error != nil {
		t.Fatalf("rpc error: %d %s", resp.Error.Code, resp.Error.Message)
	}
	text := ""
	if len(resp.Result.Content) > 0 {
		text, _ = resp.Result.Content[0]["text"].(string)
	}
	return resp.Result.IsError, text, resp.Result.StructuredContent
}

func TestToolsListAndDiscover(t *testing.T) {
	srv, _ := fixtureServer(t)
	h := srv.Handler()
	disc := rpcCall(t, h, "server/discover", map[string]any{})
	res := disc["result"].(map[string]any)
	if res["protocolVersion"] != ProtocolVersion {
		t.Fatalf("protocol version: %v", res["protocolVersion"])
	}
	list := rpcCall(t, h, "tools/list", map[string]any{})
	tools := list["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 6 {
		t.Fatalf("want 6 tools, got %d", len(tools))
	}
	want := map[string]bool{"armops.host_status": true, "armops.mem_disk_status": true, "armops.proc_list": true, "armops.service_status": true, "armops.log_tail": true, "armops.power_net_status": true}
	for _, raw := range tools {
		tm := raw.(map[string]any)
		name := tm["name"].(string)
		if !want[name] {
			t.Fatalf("unexpected tool %s", name)
		}
		if tm["inputSchema"].(map[string]any)["additionalProperties"] != false {
			t.Fatalf("tool %s must reject unknown fields", name)
		}
		if tm["annotations"].(map[string]any)["readOnlyHint"] != true {
			t.Fatalf("tool %s must be readOnlyHint", name)
		}
	}
}

func TestToolCallsAllReadOnlyTools(t *testing.T) {
	srv, _ := fixtureServer(t)
	h := srv.Handler()
	isErr, text, sc := toolCall(t, h, "armops.host_status", map[string]any{})
	if isErr {
		t.Fatalf("host_status failed: %s", text)
	}
	if sc["cpu_count"] != float64(2) || sc["proc_count"] != float64(2) {
		t.Fatalf("host_status fields mismatch: %v", sc)
	}
	mem := sc["memory"].(map[string]any)
	if mem["used_pct"] != 17.6 || mem["total_kib"] != float64(5861796) {
		t.Fatalf("memory mismatch: %v", mem)
	}
	isErr, text, sc = toolCall(t, h, "armops.mem_disk_status", map[string]any{"top": 1})
	if isErr {
		t.Fatalf("mem_disk_status failed: %s", text)
	}
	disk := sc["disk"].(map[string]any)
	if disk["use_pct"] != float64(22) || disk["mounted_on"] != "/" {
		t.Fatalf("disk mismatch: %v", disk)
	}
	top := sc["top_processes"].([]any)
	if len(top) != 1 || top[0].(map[string]any)["pid"] != float64(8469) {
		t.Fatalf("top mismatch: %v", top)
	}
	isErr, text, sc = toolCall(t, h, "armops.proc_list", map[string]any{"limit": 10, "sort": "pid"})
	if isErr {
		t.Fatalf("proc_list failed: %s", text)
	}
	procs := sc["processes"].([]any)
	if len(procs) != 2 || procs[0].(map[string]any)["pid"] != float64(7792) {
		t.Fatalf("proc sort mismatch: %v", procs)
	}
	if _, has := procs[0].(map[string]any)["args"]; has {
		t.Fatalf("proc_list must not expose cmdline: %v", procs[0])
	}
	isErr, text, sc = toolCall(t, h, "armops.service_status", map[string]any{"name": "cron"})
	if isErr {
		t.Fatalf("service_status failed: %s", text)
	}
	units := sc["units"].([]any)
	if len(units) != 1 || units[0].(map[string]any)["running"] != true || units[0].(map[string]any)["name"] != "cron" {
		t.Fatalf("service status mismatch: %v", units)
	}
	isErr, text, _ = toolCall(t, h, "armops.service_status", map[string]any{"name": "evil"})
	if !isErr || !strings.Contains(text, "unit_not_allowed") {
		t.Fatalf("non-whitelisted unit must fail: %s", text)
	}
	isErr, text, sc = toolCall(t, h, "armops.log_tail", map[string]any{"name": "charge", "lines": 2})
	if isErr {
		t.Fatalf("log_tail failed: %s", text)
	}
	lines := sc["lines"].([]any)
	if len(lines) != 2 || !strings.Contains(lines[1].(string), "<redacted>") || strings.Contains(strings.Join([]string{lines[0].(string), lines[1].(string)}, "\n"), "secretvalue") {
		t.Fatalf("log tail mismatch: %v", lines)
	}
	isErr, text, _ = toolCall(t, h, "armops.log_tail", map[string]any{"name": "../../etc/passwd"})
	if !isErr || !strings.Contains(text, "log_not_allowed") {
		t.Fatalf("non-whitelisted log must fail: %s", text)
	}
	isErr, text, sc = toolCall(t, h, "armops.power_net_status", map[string]any{})
	if isErr {
		t.Fatalf("power_net_status failed: %s", text)
	}
	bat := sc["battery"].(map[string]any)
	if bat["capacity_pct"] != float64(53) || bat["temp_c"] != float64(30) {
		t.Fatalf("battery mismatch: %v", bat)
	}
	net := sc["net"].(map[string]any)
	if net["wlan0_operstate"] != "up" || net["tun0_tx_bytes"] != float64(83313231438) {
		t.Fatalf("net mismatch: %v", net)
	}
	isErr, text, _ = toolCall(t, h, "armops.host_status", map[string]any{"bogus": 1})
	if !isErr || !strings.Contains(text, "invalid_params") {
		t.Fatalf("unknown arg must be rejected: %s", text)
	}
	unknown := rpcCall(t, h, "tools/call", map[string]any{"name": "armops.shell_exec", "arguments": map[string]any{}})
	if unknown["error"] == nil {
		t.Fatalf("unknown tool must be rpc error: %v", unknown)
	}
}

func TestReadyz(t *testing.T) {
	srv, f := fixtureServer(t)
	h := srv.Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("readyz: %d %s", rec.Code, rec.Body.String())
	}
	delete(f.files, "/proc/loadavg")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec2.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz unavailable expected: %d %s", rec2.Code, rec2.Body.String())
	}
}
