package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"reflect"
	"strings"
	"testing"
	"time"

	"agentos/armops"
	armopsmcpserver "agentos/armops/mcpserver"
	"agentos/osops"
	osopsmcpserver "agentos/osops/mcpserver"
	"agentos/tool"
)

type fakeSys struct {
	journal  []osops.JournalRecord
	detail   osops.UnitDetail
	failed   []osops.FailedUnit
	services []osops.ServiceUnit
	disk     map[string]string
	mem      osops.MemoryInfo
	procs    []osops.ProcessRSS
	packages []osops.PacmanPackage
	info     map[string]string
	upgrades []osops.PacmanUpgrade
	denyErr  error
}

type failingOSSystem struct{}

func (failingOSSystem) QueryJournal(ctx context.Context, q osops.JournalQuery) ([]osops.JournalRecord, error) {
	return nil, errors.New("read failed")
}

func (failingOSSystem) UnitStatus(ctx context.Context, unit string) (osops.UnitDetail, error) {
	return osops.UnitDetail{}, errors.New("read failed")
}

func (failingOSSystem) FailedUnits(ctx context.Context) ([]osops.FailedUnit, error) {
	return nil, errors.New("read failed")
}

func (failingOSSystem) ServiceUnits(ctx context.Context) ([]osops.ServiceUnit, error) {
	return nil, errors.New("read failed")
}

func (failingOSSystem) HostDisk(ctx context.Context) (map[string]string, error) {
	return nil, errors.New("read failed")
}

func (failingOSSystem) HostMemory(ctx context.Context) (osops.MemoryInfo, error) {
	return osops.MemoryInfo{}, errors.New("read failed")
}

func (failingOSSystem) TopProcesses(ctx context.Context, limit int) ([]osops.ProcessRSS, error) {
	return nil, errors.New("read failed")
}

func (failingOSSystem) PacmanInstalled(ctx context.Context) ([]osops.PacmanPackage, error) {
	return nil, errors.New("read failed")
}

func (failingOSSystem) PacmanInfo(ctx context.Context, pkg string) (map[string]string, error) {
	return nil, errors.New("read failed")
}

func (failingOSSystem) PacmanSearch(ctx context.Context, query string) ([]osops.PacmanPackage, error) {
	return nil, errors.New("read failed")
}

func (failingOSSystem) PacmanUpgrades(ctx context.Context) ([]osops.PacmanUpgrade, error) {
	return nil, errors.New("read failed")
}

func (f *fakeSys) QueryJournal(ctx context.Context, q osops.JournalQuery) ([]osops.JournalRecord, error) {
	return append([]osops.JournalRecord(nil), f.journal...), nil
}

func (f *fakeSys) UnitStatus(ctx context.Context, unit string) (osops.UnitDetail, error) {
	if f.denyErr != nil {
		return osops.UnitDetail{}, f.denyErr
	}
	d := f.detail
	d.Unit = unit
	return d, nil
}

func (f *fakeSys) FailedUnits(ctx context.Context) ([]osops.FailedUnit, error) {
	return append([]osops.FailedUnit(nil), f.failed...), nil
}

func (f *fakeSys) ServiceUnits(ctx context.Context) ([]osops.ServiceUnit, error) {
	return append([]osops.ServiceUnit(nil), f.services...), nil
}

func (f *fakeSys) HostDisk(ctx context.Context) (map[string]string, error) {
	return f.disk, nil
}

func (f *fakeSys) HostMemory(ctx context.Context) (osops.MemoryInfo, error) {
	return f.mem, nil
}

func (f *fakeSys) TopProcesses(ctx context.Context, limit int) ([]osops.ProcessRSS, error) {
	if len(f.procs) > limit {
		return f.procs[:limit], nil
	}
	return f.procs, nil
}

func (f *fakeSys) PacmanInstalled(ctx context.Context) ([]osops.PacmanPackage, error) {
	return append([]osops.PacmanPackage(nil), f.packages...), nil
}

func (f *fakeSys) PacmanInfo(ctx context.Context, pkg string) (map[string]string, error) {
	return f.info, nil
}

func (f *fakeSys) PacmanSearch(ctx context.Context, query string) ([]osops.PacmanPackage, error) {
	return append([]osops.PacmanPackage(nil), f.packages...), nil
}

func (f *fakeSys) PacmanUpgrades(ctx context.Context) ([]osops.PacmanUpgrade, error) {
	return append([]osops.PacmanUpgrade(nil), f.upgrades...), nil
}

func testFakeSys() *fakeSys {
	return &fakeSys{
		journal: []osops.JournalRecord{
			{Cursor: "c1", TimestampUs: 1_800_000_001_000_000, TimestampMs: 1_800_000_001_000, Unit: "cron.service", Comm: "systemd", PID: "1", Identifier: "systemd", Priority: "6", Message: "Stopped cron.service."},
		},
		detail: osops.UnitDetail{IsActive: "active", LoadState: "loaded", ActiveState: "active", SubState: "running", UnitFileState: "enabled", NRestarts: "0", MainPID: "741", StatusLine: "● cron.service"},
		failed: []osops.FailedUnit{
			{Unit: "cron.service", LoadState: "loaded", ActiveState: "failed", SubState: "failed", Description: "Cron"},
			{Unit: "ssh.service", LoadState: "loaded", ActiveState: "failed", SubState: "failed", Description: "SSH"},
		},
		services: []osops.ServiceUnit{
			{Unit: "cron.service", LoadState: "loaded", ActiveState: "active", SubState: "running", Description: "Cron"},
			{Unit: "ssh.service", LoadState: "loaded", ActiveState: "active", SubState: "running", Description: "SSH"},
		},
		disk:     map[string]string{"filesystem": "/dev/vda2", "size": "30G", "used": "4.8G", "avail": "24G", "use_percent": "17%", "mounted_on": "/"},
		mem:      osops.MemoryInfo{TotalKiB: 8028896, AvailableKiB: 1834244, UsedKiB: 6000000, FreeKiB: 273136, SharedKiB: 175000, BuffCacheKiB: 2100000, SwapTotalKiB: 8388600, SwapUsedKiB: 1643448, SwapFreeKiB: 6745152},
		procs:    []osops.ProcessRSS{{PID: 4854, User: "root", Comm: "cron", RSSKiB: 1463304, MemPct: 18.2}},
		packages: []osops.PacmanPackage{{Name: "linux", Version: "6.12.1-1"}, {Name: "zlib", Version: "1.3-1"}},
		info:     map[string]string{"Name": "zlib", "Version": "1.3-1"},
		upgrades: []osops.PacmanUpgrade{{Name: "zlib", Current: "1.3-1", Available: "1.3-2"}},
	}
}

func entryByName(t *testing.T, entries []tool.Entry, name string) tool.Entry {
	t.Helper()
	for _, e := range entries {
		if e.Name == name {
			return e
		}
	}
	t.Fatalf("missing entry %s", name)
	return tool.Entry{}
}

func invokeEntry(t *testing.T, e tool.Entry, args map[string]any) (map[string]any, bool, string) {
	t.Helper()
	if e.Handler == nil {
		t.Fatalf("entry %s has no handler", e.Name)
	}
	res, err := e.Handler(context.Background(), tool.Request{ToolName: e.Name, Args: args})
	if err != nil {
		t.Fatalf("handler %s error: %v", e.Name, err)
	}
	text := res.RawText()
	sc, _ := res.StructuredContent.(map[string]any)
	return sc, res.IsError, text
}

func TestBuildOSOpsWithFakeSystemAndPolicy(t *testing.T) {
	sys := testFakeSys()
	now := func() time.Time { return time.UnixMilli(1_800_000_005_000) }
	entries, err := buildOSOpsWith(GroupConfig{ReadOnly: true, AllowedUnits: []string{"cron.service"}}, sys, now)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"osops.query_journal", "osops.unit_status", "osops.failed_units", "osops.host_status", "osops.service_list", "osops.disk_mem_status", "osops.pacman_query"}
	if len(entries) != len(want) {
		t.Fatalf("expected %d entries, got %d", len(want), len(entries))
	}
	for _, name := range want {
		e := entryByName(t, entries, name)
		if e.Source.Kind != tool.SourceBuiltin || e.Source.Name != tool.SourceNameOSOps || e.SideEffect != tool.SideEffectReadOnly || e.Sensitivity != "S1" {
			t.Fatalf("entry %s metadata mismatch: %+v", name, e)
		}
		var schema map[string]any
		if err := json.Unmarshal([]byte(e.InputSchema), &schema); err != nil || schema["type"] != "object" {
			t.Fatalf("entry %s schema invalid: %s err=%v", name, e.InputSchema, err)
		}
	}
	qj := entryByName(t, entries, "osops.query_journal")
	res, isErr, text := invokeEntry(t, qj, map[string]any{"unit": "cron.service"})
	if isErr || res["count"] != 1 {
		t.Fatalf("query_journal mismatch: isErr=%v text=%s res=%+v", isErr, text, res)
	}
	_, isErr, text = invokeEntry(t, qj, map[string]any{"unit": "ssh.service"})
	if !isErr || !strings.Contains(text, "unit_not_allowed") {
		t.Fatalf("policy must deny ssh.service: isErr=%v text=%s", isErr, text)
	}
	us := entryByName(t, entries, "osops.unit_status")
	res, isErr, _ = invokeEntry(t, us, map[string]any{"unit": "cron.service"})
	if isErr || res["active_state"] != "active" || res["main_pid"] != "741" {
		t.Fatalf("unit_status mismatch: %+v", res)
	}
	fu := entryByName(t, entries, "osops.failed_units")
	res, isErr, _ = invokeEntry(t, fu, nil)
	if isErr || res["count"] != 1 {
		t.Fatalf("failed_units policy filter mismatch: %+v", res)
	}
	hs := entryByName(t, entries, "osops.host_status")
	res, isErr, _ = invokeEntry(t, hs, nil)
	if isErr || res["memory"] == nil {
		t.Fatalf("host_status mismatch: %+v", res)
	}
	sl := entryByName(t, entries, "osops.service_list")
	res, isErr, _ = invokeEntry(t, sl, map[string]any{"limit": 10})
	if isErr || res["total"] != 1 || res["count"] != 1 {
		t.Fatalf("service_list policy filter mismatch: %+v", res)
	}
	dm := entryByName(t, entries, "osops.disk_mem_status")
	res, isErr, _ = invokeEntry(t, dm, map[string]any{"top": 99})
	if isErr || res["top_limit"] != osops.MaxTopProcessLimit {
		t.Fatalf("disk_mem_status mismatch: %+v", res)
	}
	pq := entryByName(t, entries, "osops.pacman_query")
	res, isErr, _ = invokeEntry(t, pq, map[string]any{"action": "installed", "limit": 1})
	if isErr || res["total"] != 2 || res["count"] != 1 {
		t.Fatalf("pacman_query mismatch: %+v", res)
	}
	denyEntries, err := buildOSOpsWith(GroupConfig{ReadOnly: true}, sys, now)
	if err != nil {
		t.Fatal(err)
	}
	_, isErr, text = invokeEntry(t, entryByName(t, denyEntries, "osops.unit_status"), map[string]any{"unit": "cron.service"})
	if !isErr || !strings.Contains(text, "unit_not_allowed") {
		t.Fatalf("empty unit whitelist must fail closed: isErr=%v text=%s", isErr, text)
	}
	for _, toolName := range []string{"osops.failed_units", "osops.service_list"} {
		_, isErr, text = invokeEntry(t, entryByName(t, denyEntries, toolName), nil)
		if !isErr || !strings.Contains(text, "whitelist is empty") {
			t.Fatalf("%s empty unit whitelist must fail closed: isErr=%v text=%s", toolName, isErr, text)
		}
	}
	if _, err := buildOSOpsWith(GroupConfig{ReadOnly: false}, sys, now); err == nil {
		t.Fatal("read_only=false must be rejected")
	}
	if _, err := buildOSOpsWith(GroupConfig{ReadOnly: true, WriteTools: []string{"osops.restart_unit"}}, sys, now); err == nil {
		t.Fatal("write_tools must be rejected in K2 read-only group")
	}
	sys.denyErr = errors.New("systemd unavailable")
	_, isErr, text = invokeEntry(t, us, map[string]any{"unit": "cron.service"})
	if !isErr || !strings.Contains(text, "systemd unavailable") {
		t.Fatalf("backend error must return tool error: isErr=%v text=%s", isErr, text)
	}
}

type fakeArmEntry struct {
	name string
	dir  bool
}

func (e fakeArmEntry) Name() string               { return e.name }
func (e fakeArmEntry) IsDir() bool                { return e.dir }
func (e fakeArmEntry) Type() fs.FileMode          { return 0 }
func (e fakeArmEntry) Info() (fs.FileInfo, error) { return nil, errors.New("unsupported") }

type fakeArmInfo struct {
	name string
	size int64
	mode fs.FileMode
}

func (i fakeArmInfo) Name() string       { return i.name }
func (i fakeArmInfo) Size() int64        { return i.size }
func (i fakeArmInfo) Mode() fs.FileMode  { return i.mode }
func (i fakeArmInfo) ModTime() time.Time { return time.Unix(0, 0) }
func (i fakeArmInfo) IsDir() bool        { return i.mode.IsDir() }
func (i fakeArmInfo) Sys() any           { return nil }

type fakeArmFS struct {
	files map[string]string
	dirs  map[string][]os.DirEntry
	links map[string]bool
}

func newFakeArmFS() *fakeArmFS {
	return &fakeArmFS{files: map[string]string{}, dirs: map[string][]os.DirEntry{}, links: map[string]bool{}}
}

func (f *fakeArmFS) ReadFile(name string) ([]byte, error) {
	if v, ok := f.files[name]; ok {
		return []byte(v), nil
	}
	return nil, errors.New("not found")
}

func (f *fakeArmFS) ReadDir(name string) ([]os.DirEntry, error) {
	if v, ok := f.dirs[name]; ok {
		return v, nil
	}
	return nil, errors.New("not found")
}

func (f *fakeArmFS) Lstat(name string) (os.FileInfo, error) {
	if v, ok := f.files[name]; ok {
		mode := fs.FileMode(0o644)
		if f.links[name] {
			mode = fs.ModeSymlink | 0o777
		}
		return fakeArmInfo{name: path.Base(name), size: int64(len(v)), mode: mode}, nil
	}
	return nil, errors.New("not found")
}

func (f *fakeArmFS) ReadTail(name string, maxBytes int64) ([]byte, error) {
	v, ok := f.files[name]
	if !ok {
		return nil, errors.New("not found")
	}
	if maxBytes > 0 && int64(len(v)) > maxBytes {
		v = v[int64(len(v))-maxBytes:]
	}
	return []byte(v), nil
}

func armTestFS() *fakeArmFS {
	f := newFakeArmFS()
	f.files[armops.LoadAvgPath] = "4.76 3.66 3.03 1/1455 10182\n"
	f.files[armops.UptimePath] = "4912352.53 38196785.86\n"
	f.files[armops.CPUInfoPath] = "processor\t: 0\nprocessor\t: 1\n"
	f.files[armops.MeminfoPath] = "MemTotal: 5861796 kB\nMemFree: 85992 kB\nMemAvailable: 4827364 kB\nSwapTotal: 2621436 kB\nSwapFree: 2433108 kB\n"
	f.dirs[armops.ProcRoot] = []os.DirEntry{fakeArmEntry{name: "8469", dir: true}}
	f.files[armops.ProcRoot+"/8469/stat"] = "8469 (cron) S 1 1 1 0 -1 0 0 0"
	f.files[armops.ProcRoot+"/8469/statm"] = "100 10 0 0 0 0 0"
	f.files["/etc/init.d/cron"] = "script"
	f.files["/run/crond.pid"] = "8469\n"
	f.files["/proc/mounts"] = "/dev/block/loop0 / ext4 rw 0 0\n"
	f.files["/var/log/chargec.log"] = "line1\nNow battery is: Charging.\nNow battery level is: 72.\n"
	f.files["/var/log/cf-ddns.log"] = "token=supersecret x\n"
	f.files["/sys/class/power_supply/battery/status"] = "Discharging\n"
	f.files["/sys/class/power_supply/battery/capacity"] = "53\n"
	f.files["/sys/class/power_supply/battery/temp"] = "300\n"
	f.files["/sys/class/power_supply/dc/online"] = "0\n"
	f.files["/sys/class/power_supply/usb/online"] = "0\n"
	f.files["/sys/class/net/wlan0/operstate"] = "up\n"
	f.files["/sys/class/net/tun0/operstate"] = "unknown\n"
	f.files[armops.NetDevPath] = "Inter-| Receive | Transmit\n wlan0: 150240410655 1 0 0 0 0 0 0 153750401089 2 0 0 0 0 0 0\n tun0: 3427249439 1 0 0 0 0 0 0 83313231438 2 0 0 0 0 0 0\n"
	return f
}

func TestBuildArmOpsWithFakeFSWhitelistAndStatfs(t *testing.T) {
	f := armTestFS()
	statfs := func(string) (armops.FSStat, error) {
		return armops.FSStat{Bsize: 1024, Blocks: 1000, Bfree: 780, Bavail: 780}, nil
	}
	now := func() time.Time { return time.UnixMilli(1_700_000_100_000) }
	entries, err := buildArmOpsWith(GroupConfig{ReadOnly: true}, f, statfs, now)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"armops.host_status", "armops.mem_disk_status", "armops.proc_list", "armops.service_status", "armops.log_tail", "armops.power_net_status"}
	if len(entries) != len(want) {
		t.Fatalf("expected %d entries, got %d", len(want), len(entries))
	}
	for _, name := range want {
		e := entryByName(t, entries, name)
		if e.Source.Kind != tool.SourceBuiltin || e.Source.Name != tool.SourceNameArmOps || e.SideEffect != tool.SideEffectReadOnly || e.Sensitivity != "S1" {
			t.Fatalf("entry %s metadata mismatch: %+v", name, e)
		}
	}
	md, isErr, text := invokeEntry(t, entryByName(t, entries, "armops.mem_disk_status"), map[string]any{"top": 2})
	if isErr {
		t.Fatalf("mem_disk_status failed: %s", text)
	}
	disk := md["disk"].(armops.DiskStatus)
	if disk.UsePct != 22 || disk.Filesystem != "/dev/block/loop0" {
		t.Fatalf("statfs disk mismatch: %+v", disk)
	}
	svc, isErr, text := invokeEntry(t, entryByName(t, entries, "armops.service_status"), nil)
	if isErr || svc["count"] != 5 {
		t.Fatalf("default service whitelist mismatch: isErr=%v text=%s %+v", isErr, text, svc)
	}
	logs, isErr, text := invokeEntry(t, entryByName(t, entries, "armops.log_tail"), map[string]any{"name": "ddns"})
	if isErr {
		t.Fatalf("default log whitelist failed: %s", text)
	}
	lines := logs["lines"].([]string)
	if len(lines) != 1 || !strings.Contains(lines[0], "<redacted>") {
		t.Fatalf("log redaction mismatch: %+v", logs)
	}
	narrow, err := buildArmOpsWith(GroupConfig{ReadOnly: true, AllowedLogs: []string{"/var/log/chargec.log"}, AllowedServices: []string{"cron"}}, f, statfs, now)
	if err != nil {
		t.Fatal(err)
	}
	svcEntry := entryByName(t, narrow, "armops.service_status")
	var schema map[string]any
	if err := json.Unmarshal([]byte(svcEntry.InputSchema), &schema); err != nil {
		t.Fatal(err)
	}
	props := schema["properties"].(map[string]any)
	enum := props["name"].(map[string]any)["enum"].([]any)
	if len(enum) != 1 || enum[0] != "cron" {
		t.Fatalf("service enum not narrowed: %+v", enum)
	}
	logEntry := entryByName(t, narrow, "armops.log_tail")
	if err := json.Unmarshal([]byte(logEntry.InputSchema), &schema); err != nil {
		t.Fatal(err)
	}
	props = schema["properties"].(map[string]any)
	enum = props["name"].(map[string]any)["enum"].([]any)
	if len(enum) != 1 || enum[0] != "charge" {
		t.Fatalf("log enum not narrowed: %+v", enum)
	}
	_, isErr, text = invokeEntry(t, entryByName(t, narrow, "armops.log_tail"), map[string]any{"name": "ddns"})
	if !isErr || !strings.Contains(text, "log_not_allowed") {
		t.Fatalf("narrowed log must reject ddns: isErr=%v text=%s", isErr, text)
	}
	_, isErr, text = invokeEntry(t, entryByName(t, narrow, "armops.service_status"), map[string]any{"name": "ssh"})
	if !isErr || !strings.Contains(text, "unit_not_allowed") {
		t.Fatalf("narrowed service must reject ssh: isErr=%v text=%s", isErr, text)
	}
	f.links["/var/log/chargec.log"] = true
	_, isErr, text = invokeEntry(t, entryByName(t, narrow, "armops.log_tail"), map[string]any{"name": "charge"})
	if !isErr || !strings.Contains(text, "symlink rejected") {
		t.Fatalf("symlink log must be rejected: isErr=%v text=%s", isErr, text)
	}
	if _, err := buildArmOpsWith(GroupConfig{ReadOnly: true, AllowedLogs: []string{"/var/log/unknown.log"}}, f, statfs, now); err == nil {
		t.Fatal("unknown allowed_logs path must fail")
	}
	if _, err := buildArmOpsWith(GroupConfig{ReadOnly: true, AllowedServices: []string{"evil"}}, f, statfs, now); err == nil {
		t.Fatal("unknown allowed_services name must fail")
	}
	if _, err := buildArmOpsWith(GroupConfig{ReadOnly: false}, f, statfs, now); err == nil {
		t.Fatal("read_only=false must fail")
	}
}

func TestRegisterRejectsUnknownGroup(t *testing.T) {
	if err := Register("bogus", nil, func(GroupConfig) ([]tool.Entry, error) { return nil, nil }); err == nil {
		t.Fatal("unknown builtin group must fail registration")
	}
}

func TestBuiltinOSOpsFailingSystemAllToolsReturnError(t *testing.T) {
	entries, err := buildOSOpsWith(GroupConfig{ReadOnly: true, AllowedUnits: []string{"cron.service"}}, failingOSSystem{}, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	argsByTool := map[string]map[string]any{
		"osops.query_journal":   {"unit": "cron.service"},
		"osops.unit_status":     {"unit": "cron.service"},
		"osops.failed_units":    {},
		"osops.host_status":     {},
		"osops.service_list":    {},
		"osops.disk_mem_status": {},
		"osops.pacman_query":    {"action": "installed"},
	}
	for _, entry := range entries {
		_, isErr, text := invokeEntry(t, entry, argsByTool[entry.Name])
		if !isErr || !strings.Contains(text, "read failed") {
			t.Fatalf("%s must return tool error on failing system: isErr=%v text=%s", entry.Name, isErr, text)
		}
	}
}

func normalizedJSON(t *testing.T, v any) any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func compareBuiltinSchema(t *testing.T, name, raw string, want map[string]any) {
	t.Helper()
	var got any
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("builtin %s schema invalid: %v", name, err)
	}
	if !reflect.DeepEqual(got, normalizedJSON(t, want)) {
		t.Fatalf("builtin %s input schema differs from legacy MCP server", name)
	}
}

func TestBuiltinToolListsMatchLegacyMCPServers(t *testing.T) {
	osEntries, err := buildOSOpsWith(GroupConfig{ReadOnly: true, AllowedUnits: []string{"cron.service"}}, testFakeSys(), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	legacyOS := osopsmcpserver.NewReadOnly(nil).Tools()
	if len(osEntries) != len(legacyOS) || len(legacyOS) != 7 {
		t.Fatalf("osops tool count mismatch: builtin=%d legacy=%d", len(osEntries), len(legacyOS))
	}
	for i, legacy := range legacyOS {
		entry := osEntries[i]
		if entry.Name != legacy.Name || entry.Description != legacy.Description {
			t.Fatalf("osops tool %d mismatch: builtin=%+v legacy=%+v", i, entry, legacy)
		}
		compareBuiltinSchema(t, entry.Name, entry.InputSchema, legacy.InputSchema)
		if entry.SideEffect != tool.SideEffectReadOnly || entry.Sensitivity != "S1" || !entry.Idempotent {
			t.Fatalf("osops tool %s metadata mismatch: %+v", entry.Name, entry)
		}
		if ro, _ := legacy.Annotations["readOnlyHint"].(bool); !ro {
			t.Fatalf("legacy osops tool %s must be readOnlyHint", legacy.Name)
		}
		if destructive, ok := legacy.Annotations["destructiveHint"].(bool); !ok || destructive {
			t.Fatalf("legacy osops tool %s destructiveHint mismatch: %v", legacy.Name, legacy.Annotations)
		}
		if idempotent, ok := legacy.Annotations["idempotentHint"].(bool); !ok || !idempotent {
			t.Fatalf("legacy osops tool %s idempotentHint mismatch: %v", legacy.Name, legacy.Annotations)
		}
	}
	statfs := func(string) (armops.FSStat, error) {
		return armops.FSStat{Bsize: 1024, Blocks: 1000, Bfree: 780, Bavail: 780}, nil
	}
	armEntries, err := buildArmOpsWith(GroupConfig{ReadOnly: true}, armTestFS(), statfs, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	legacyArm := armopsmcpserver.New(nil, nil).Tools()
	if len(armEntries) != len(legacyArm) || len(legacyArm) != 6 {
		t.Fatalf("armops tool count mismatch: builtin=%d legacy=%d", len(armEntries), len(legacyArm))
	}
	for i, legacy := range legacyArm {
		entry := armEntries[i]
		if entry.Name != legacy.Name || entry.Description != legacy.Description {
			t.Fatalf("armops tool %d mismatch: builtin=%+v legacy=%+v", i, entry, legacy)
		}
		compareBuiltinSchema(t, entry.Name, entry.InputSchema, legacy.InputSchema)
		if entry.SideEffect != tool.SideEffectReadOnly || entry.Sensitivity != "S1" || !entry.Idempotent {
			t.Fatalf("armops tool %s metadata mismatch: %+v", entry.Name, entry)
		}
		if ro, _ := legacy.Annotations["readOnlyHint"].(bool); !ro {
			t.Fatalf("legacy armops tool %s must be readOnlyHint", legacy.Name)
		}
		if destructive, ok := legacy.Annotations["destructiveHint"].(bool); !ok || destructive {
			t.Fatalf("legacy armops tool %s destructiveHint mismatch: %v", legacy.Name, legacy.Annotations)
		}
		if idempotent, ok := legacy.Annotations["idempotentHint"].(bool); !ok || !idempotent {
			t.Fatalf("legacy armops tool %s idempotentHint mismatch: %v", legacy.Name, legacy.Annotations)
		}
	}
}
