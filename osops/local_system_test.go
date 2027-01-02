package osops

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"testing"
	"time"
)

type fakeOSEntry struct {
	name string
	dir  bool
}

func (e fakeOSEntry) Name() string               { return e.name }
func (e fakeOSEntry) IsDir() bool                { return e.dir }
func (e fakeOSEntry) Type() fs.FileMode          { return 0 }
func (e fakeOSEntry) Info() (fs.FileInfo, error) { return nil, errors.New("unsupported") }

type fakeOSInfo struct {
	name string
	size int64
	mode fs.FileMode
}

func (i fakeOSInfo) Name() string       { return i.name }
func (i fakeOSInfo) Size() int64        { return i.size }
func (i fakeOSInfo) Mode() fs.FileMode  { return i.mode }
func (i fakeOSInfo) ModTime() time.Time { return time.Unix(0, 0) }
func (i fakeOSInfo) IsDir() bool        { return i.mode.IsDir() }
func (i fakeOSInfo) Sys() any           { return nil }

type fakeOSFile struct {
	*bytes.Reader
	info os.FileInfo
}

func (f *fakeOSFile) Close() error               { return nil }
func (f *fakeOSFile) Stat() (os.FileInfo, error) { return f.info, nil }

type fakeOSFS struct {
	files map[string]string
	dirs  map[string][]os.DirEntry
	links map[string]bool
}

func newFakeOSFS() *fakeOSFS {
	return &fakeOSFS{files: map[string]string{}, dirs: map[string][]os.DirEntry{}, links: map[string]bool{}}
}

func (f *fakeOSFS) addDir(name string, entries ...os.DirEntry) {
	f.dirs[name] = entries
}

func (f *fakeOSFS) Open(name string) (File, error) {
	v, ok := f.files[name]
	if !ok {
		return nil, errors.New("not found")
	}
	return &fakeOSFile{Reader: bytes.NewReader([]byte(v)), info: fakeOSInfo{name: path.Base(name), size: int64(len(v)), mode: 0o644}}, nil
}

func (f *fakeOSFS) ReadFile(name string) ([]byte, error) {
	v, ok := f.files[name]
	if !ok {
		return nil, errors.New("not found")
	}
	return []byte(v), nil
}

func (f *fakeOSFS) ReadDir(name string) ([]os.DirEntry, error) {
	v, ok := f.dirs[name]
	if !ok {
		return nil, errors.New("not found")
	}
	return v, nil
}

func (f *fakeOSFS) Lstat(name string) (os.FileInfo, error) {
	if v, ok := f.files[name]; ok {
		mode := fs.FileMode(0o644)
		if f.links[name] {
			mode = fs.ModeSymlink | 0o777
		}
		return fakeOSInfo{name: path.Base(name), size: int64(len(v)), mode: mode}, nil
	}
	return nil, errors.New("not found")
}

type fakeSystemd struct {
	units   []SystemdUnit
	props   map[string]map[string]any
	loadErr error
}

func (f *fakeSystemd) ListUnits(ctx context.Context) ([]SystemdUnit, error) {
	return append([]SystemdUnit(nil), f.units...), nil
}

func (f *fakeSystemd) LoadUnit(ctx context.Context, unit string) (string, error) {
	if f.loadErr != nil {
		return "", f.loadErr
	}
	for _, u := range f.units {
		if u.Name == unit {
			return u.UnitPath, nil
		}
	}
	if f.props[unit] != nil {
		return unit, nil
	}
	return "", errors.New("unit not found")
}

func (f *fakeSystemd) UnitProperties(ctx context.Context, unitPath string) (map[string]any, error) {
	props, ok := f.props[unitPath]
	if !ok {
		return nil, errors.New("unit not found")
	}
	return props, nil
}

func alignUp8(n int) int {
	if n%8 == 0 {
		return n
	}
	return n + 8 - n%8
}

func appendJournalData(buf []byte, payload string) ([]byte, int64) {
	off := int64(len(buf))
	size := alignUp8(24 + len(payload))
	obj := make([]byte, size)
	obj[0] = journalObjectData
	binary.LittleEndian.PutUint64(obj[8:16], uint64(size))
	copy(obj[24:], payload)
	return append(buf, obj...), off
}

type journalFixtureEntry struct {
	seq    uint64
	tsUs   uint64
	fields map[string]string
}

func buildJournalFile(entries []journalFixtureEntry) []byte {
	buf := make([]byte, journalHeaderSize)
	copy(buf, []byte("LPKSHHRH"))
	binary.LittleEndian.PutUint64(buf[88:96], journalHeaderSize)
	for _, e := range entries {
		keys := make([]string, 0, len(e.fields))
		for k := range e.fields {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		offsets := make([]int64, 0, len(keys))
		for _, k := range keys {
			var off int64
			buf, off = appendJournalData(buf, k+"="+e.fields[k])
			offsets = append(offsets, off)
		}
		size := alignUp8(60 + 8*len(offsets))
		obj := make([]byte, size)
		obj[0] = journalObjectEntry
		binary.LittleEndian.PutUint64(obj[8:16], uint64(size))
		binary.LittleEndian.PutUint64(obj[16:24], e.seq)
		binary.LittleEndian.PutUint64(obj[24:32], e.tsUs)
		for i, off := range offsets {
			binary.LittleEndian.PutUint64(obj[60+i*8:60+i*8+8], uint64(off)<<16)
		}
		buf = append(buf, obj...)
	}
	return buf
}

func journalTestFS() *fakeOSFS {
	entries := []journalFixtureEntry{
		{seq: 1, tsUs: 1_800_000_000_000_000, fields: map[string]string{
			"UNIT": "cron.service", "_COMM": "systemd", "_PID": "1", "SYSLOG_IDENTIFIER": "systemd", "PRIORITY": "6", "MESSAGE": "Stopped cron.service.",
		}},
		{seq: 2, tsUs: 1_800_000_001_000_000, fields: map[string]string{
			"_SYSTEMD_UNIT": "cron.service", "_COMM": "systemd", "_PID": "1", "MESSAGE": "Started cron.service.",
		}},
		{seq: 3, tsUs: 1_800_000_002_000_000, fields: map[string]string{
			"UNIT": "ssh.service", "_COMM": "systemd", "_PID": "1", "SYSLOG_IDENTIFIER": "systemd", "MESSAGE": "Started ssh.service.",
		}},
	}
	f := newFakeOSFS()
	f.files["/var/log/journal/machine/system.journal"] = string(buildJournalFile(entries))
	f.addDir("/var/log/journal", fakeOSEntry{name: "machine", dir: true})
	f.addDir("/var/log/journal/machine", fakeOSEntry{name: "system.journal", dir: false})
	return f
}

func TestLocalSystemJournalQueries(t *testing.T) {
	sys := NewLocalSystem(journalTestFS(), &fakeSystemd{}, nil)
	recs, err := sys.QueryJournal(context.Background(), JournalQuery{Unit: "cron.service"})
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 || recs[0].Message != "Stopped cron.service." || recs[1].Message != "Started cron.service." {
		t.Fatalf("journal query mismatch: %+v", recs)
	}
	if recs[0].TimestampMs != 1_800_000_000_000 || recs[0].Unit != "cron.service" || recs[0].Comm != "systemd" || recs[0].PID != "1" {
		t.Fatalf("journal record fields mismatch: %+v", recs[0])
	}
	if recs[0].Cursor == "" || !strings.Contains(recs[0].Cursor, "t=") {
		t.Fatalf("journal cursor missing: %+v", recs[0])
	}
	limited, err := sys.QueryJournal(context.Background(), JournalQuery{Unit: "cron.service", Limit: 1})
	if err != nil || len(limited) != 1 || limited[0].Message != "Started cron.service." {
		t.Fatalf("journal limit mismatch: %+v err=%v", limited, err)
	}
	after, err := sys.QueryJournal(context.Background(), JournalQuery{Units: []string{"cron.service"}, AfterCursor: recs[0].Cursor})
	if err != nil || len(after) != 1 || after[0].Message != "Started cron.service." {
		t.Fatalf("journal after cursor mismatch: %+v err=%v", after, err)
	}
	byUnits, err := sys.QueryJournal(context.Background(), JournalQuery{Units: []string{"ssh.service"}})
	if err != nil || len(byUnits) != 1 || byUnits[0].Unit != "ssh.service" {
		t.Fatalf("journal units filter mismatch: %+v err=%v", byUnits, err)
	}
	missing := NewLocalSystem(newFakeOSFS(), &fakeSystemd{}, nil)
	if _, err := missing.QueryJournal(context.Background(), JournalQuery{Unit: "cron.service"}); err == nil {
		t.Fatal("missing journal dir must error")
	}
}

func TestLocalSystemUnitStatusAndLists(t *testing.T) {
	sd := &fakeSystemd{
		units: []SystemdUnit{
			{Name: "cron.service", Description: "Regular background program processing daemon", LoadState: "loaded", ActiveState: "active", SubState: "running", UnitPath: "/org/freedesktop/systemd1/unit/cron_2eservice"},
			{Name: "ssh.service", Description: "OpenSSH server daemon", LoadState: "loaded", ActiveState: "failed", SubState: "failed", UnitPath: "/org/freedesktop/systemd1/unit/ssh_2eservice"},
			{Name: "network.target", Description: "Network", LoadState: "loaded", ActiveState: "active", SubState: "active", UnitPath: "/org/freedesktop/systemd1/unit/network_2etarget"},
		},
		props: map[string]map[string]any{
			"/org/freedesktop/systemd1/unit/cron_2eservice": {
				"Id": "cron.service", "Description": "Regular background program processing daemon",
				"LoadState": "loaded", "ActiveState": "active", "SubState": "running",
				"UnitFileState": "enabled", "NRestarts": uint32(2), "ExecMainPID": uint32(741),
				"ActiveEnterTimestamp": uint64(1_800_000_000_000_000), "InactiveEnterTimestamp": uint64(0),
			},
		},
	}
	sys := NewLocalSystem(newFakeOSFS(), sd, nil)
	detail, err := sys.UnitStatus(context.Background(), "cron.service")
	if err != nil {
		t.Fatal(err)
	}
	if detail.IsActive != "active" || detail.LoadState != "loaded" || detail.ActiveState != "active" || detail.SubState != "running" {
		t.Fatalf("unit detail mismatch: %+v", detail)
	}
	if detail.UnitFileState != "enabled" || detail.NRestarts != "2" || detail.MainPID != "741" || detail.InactiveEnterTimestamp != "" {
		t.Fatalf("unit detail props mismatch: %+v", detail)
	}
	if !strings.Contains(detail.StatusLine, "Regular background program processing daemon") || detail.ActiveEnterTimestamp == "" {
		t.Fatalf("unit detail text mismatch: %+v", detail)
	}
	failed, err := sys.FailedUnits(context.Background())
	if err != nil || len(failed) != 1 || failed[0].Unit != "ssh.service" || failed[0].Description != "OpenSSH server daemon" {
		t.Fatalf("failed units mismatch: %+v err=%v", failed, err)
	}
	services, err := sys.ServiceUnits(context.Background())
	if err != nil || len(services) != 2 || services[0].Unit != "cron.service" || services[1].Unit != "ssh.service" {
		t.Fatalf("service units mismatch: %+v err=%v", services, err)
	}
	if _, err := sys.UnitStatus(context.Background(), "missing.service"); err == nil {
		t.Fatal("missing unit must error")
	}
}

func TestLocalSystemDiskMemoryProc(t *testing.T) {
	f := newFakeOSFS()
	f.files[MeminfoPath] = "MemTotal: 8028896 kB\nMemFree: 273136 kB\nMemAvailable: 1834244 kB\nBuffers: 100000 kB\nCached: 2000000 kB\nShmem: 175000 kB\nSwapTotal: 8388600 kB\nSwapFree: 6745152 kB\n"
	f.files[MountsPath] = "/dev/vda2 / ext4 rw 0 0\n"
	f.files[PasswdPath] = "alice:x:1000:1000::/home/alice:/bin/sh\n"
	f.addDir(ProcRoot, fakeOSEntry{name: "100", dir: true}, fakeOSEntry{name: "200", dir: true}, fakeOSEntry{name: "self", dir: true}, fakeOSEntry{name: "junk", dir: false})
	f.files["/proc/100/stat"] = "100 (cron) S 1 1 1 0 -1 0 0 0"
	f.files["/proc/100/statm"] = "1000 100 0 0 0 0 0"
	f.files["/proc/100/status"] = "Name:\tcron\nUid:\t1000\t1000\t1000\t1000\n"
	f.files["/proc/200/stat"] = "200 (bigproc) S 1 1 1 0 -1 0 0 0"
	f.files["/proc/200/statm"] = "1000 500 0 0 0 0 0"
	f.files["/proc/200/status"] = "Name:\tbigproc\nUid:\t1000\t1000\t1000\t1000\n"
	statfs := func(p string) (FSStat, error) {
		if p != "/" {
			return FSStat{}, errors.New("unexpected path")
		}
		return FSStat{Bsize: 1024, Blocks: 1000, Bfree: 780, Bavail: 780}, nil
	}
	sys := NewLocalSystem(f, &fakeSystemd{}, statfs)
	mem, err := sys.HostMemory(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if mem.TotalKiB != 8028896 || mem.AvailableKiB != 1834244 || mem.BuffCacheKiB != 2100000 || mem.SharedKiB != 175000 || mem.UsedKiB != 5655760 {
		t.Fatalf("memory mismatch: %+v", mem)
	}
	if mem.SummaryMap()["used_pct"] != 77.2 || mem.SummaryMap()["swap_used_pct"] != 19.6 {
		t.Fatalf("memory pct mismatch: %+v", mem.SummaryMap())
	}
	disk, err := sys.HostDisk(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if disk["filesystem"] != "/dev/vda2" || disk["use_percent"] != "22%" || disk["mounted_on"] != "/" || disk["size"] != "1000K" {
		t.Fatalf("disk mismatch: %+v", disk)
	}
	procs, err := sys.TopProcesses(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(procs) != 2 || procs[0].PID != 200 || procs[1].PID != 100 || procs[0].User != "alice" || procs[0].Comm != "bigproc" {
		t.Fatalf("proc mismatch: %+v", procs)
	}
	if procs[0].RSSKiB <= procs[1].RSSKiB {
		t.Fatalf("proc rss mismatch: %+v", procs)
	}
	if _, err := NewLocalSystem(newFakeOSFS(), &fakeSystemd{}, nil).TopProcesses(context.Background(), 5); err == nil {
		t.Fatal("missing proc must error")
	}
}

func makeSyncDB(t *testing.T, desc string) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "zlib-1.3-2/desc", Mode: 0o644, Size: int64(len(desc))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(desc)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func pacmanTestFS(t *testing.T) *fakeOSFS {
	t.Helper()
	f := newFakeOSFS()
	f.addDir(PacmanLocal,
		fakeOSEntry{name: "zlib-1.3-1", dir: true},
		fakeOSEntry{name: "linux-6.12.1-1", dir: true},
		fakeOSEntry{name: "ALPM_DB_VERSION", dir: false},
	)
	f.files[PacmanLocal+"/zlib-1.3-1/desc"] = "%NAME%\nzlib\n\n%VERSION%\n1.3-1\n\n%DESC%\nCompression library\n\n%SIZE%\n524288\n\n%REASON%\n1\n\n%LICENSE%\nMIT\n"
	f.files[PacmanLocal+"/linux-6.12.1-1/desc"] = "%NAME%\nlinux\n\n%VERSION%\n6.12.1-1\n\n%DESC%\nLinux kernel\n"
	f.addDir(PacmanSync, fakeOSEntry{name: "core.db", dir: false}, fakeOSEntry{name: "core.db.sig", dir: false})
	f.files[PacmanSync+"/core.db"] = makeSyncDB(t, "%NAME%\nzlib\n\n%VERSION%\n1.3-2\n")
	f.files[PacmanSync+"/core.db.sig"] = "sig"
	return f
}

func TestLocalSystemPacmanDatabase(t *testing.T) {
	sys := NewLocalSystem(pacmanTestFS(t), &fakeSystemd{}, nil)
	installed, err := sys.PacmanInstalled(context.Background())
	if err != nil || len(installed) != 2 || installed[0].Name != "linux" || installed[1].Name != "zlib" {
		t.Fatalf("installed mismatch: %+v err=%v", installed, err)
	}
	info, err := sys.PacmanInfo(context.Background(), "zlib")
	if err != nil {
		t.Fatal(err)
	}
	if info["Name"] != "zlib" || info["Version"] != "1.3-1" || info["Description"] != "Compression library" || info["Installed Size"] != "512.00 KiB" || info["Install Reason"] != "Explicitly installed" {
		t.Fatalf("info mismatch: %+v", info)
	}
	missing, err := sys.PacmanInfo(context.Background(), "missing")
	if err != nil || len(missing) != 0 {
		t.Fatalf("missing package mismatch: %+v err=%v", missing, err)
	}
	search, err := sys.PacmanSearch(context.Background(), "zlib")
	if err != nil || len(search) != 1 || search[0].Description != "Compression library" {
		t.Fatalf("search mismatch: %+v err=%v", search, err)
	}
	upgrades, err := sys.PacmanUpgrades(context.Background())
	if err != nil || len(upgrades) != 1 || upgrades[0].Name != "zlib" || upgrades[0].Current != "1.3-1" || upgrades[0].Available != "1.3-2" {
		t.Fatalf("upgrades mismatch: %+v err=%v", upgrades, err)
	}
	if _, err := NewLocalSystem(newFakeOSFS(), &fakeSystemd{}, nil).PacmanInstalled(context.Background()); err == nil {
		t.Fatal("missing pacman db must error")
	}
}

func TestServiceInvokeWithLocalSystemAndPolicy(t *testing.T) {
	f := journalTestFS()
	f.files[MeminfoPath] = "MemTotal: 8028896 kB\nMemFree: 273136 kB\nMemAvailable: 1834244 kB\nBuffers: 100000 kB\nCached: 2000000 kB\nShmem: 175000 kB\nSwapTotal: 8388600 kB\nSwapFree: 6745152 kB\n"
	f.files[MountsPath] = "/dev/vda2 / ext4 rw 0 0\n"
	f.files[PasswdPath] = "alice:x:1000:1000::/home/alice:/bin/sh\n"
	f.addDir(ProcRoot, fakeOSEntry{name: "100", dir: true})
	f.files["/proc/100/stat"] = "100 (cron) S 1 1 1 0 -1 0 0 0"
	f.files["/proc/100/statm"] = "1000 100 0 0 0 0 0"
	f.files["/proc/100/status"] = "Uid:\t1000\t1000\t1000\t1000\n"
	pfs := pacmanTestFS(t)
	for k, v := range pfs.files {
		f.files[k] = v
	}
	for k, v := range pfs.dirs {
		f.dirs[k] = v
	}
	sd := &fakeSystemd{
		units: []SystemdUnit{
			{Name: "ssh.service", Description: "OpenSSH", LoadState: "loaded", ActiveState: "failed", SubState: "failed", UnitPath: "ssh.service"},
			{Name: "cron.service", Description: "Cron", LoadState: "loaded", ActiveState: "active", SubState: "running", UnitPath: "cron.service"},
		},
		props: map[string]map[string]any{
			"ssh.service":  {"LoadState": "loaded", "ActiveState": "failed", "SubState": "failed", "Description": "OpenSSH"},
			"cron.service": {"LoadState": "loaded", "ActiveState": "active", "SubState": "running", "Description": "Cron"},
		},
	}
	statfs := func(string) (FSStat, error) { return FSStat{Bsize: 1024, Blocks: 1000, Bfree: 780, Bavail: 780}, nil }
	sys := NewLocalSystem(f, sd, statfs)
	svc := Service{Sys: sys, Now: func() time.Time { return time.UnixMilli(1_800_000_005_000) }, Units: UnitPolicy{Enforce: true, Allowed: map[string]bool{"ssh.service": true}}}
	ctx := context.Background()
	if _, err := svc.Invoke(ctx, "osops.unit_status", map[string]any{"unit": "cron.service"}); err == nil || !strings.Contains(err.Error(), "unit_not_allowed") {
		t.Fatalf("policy must deny cron.service: %v", err)
	}
	status, err := svc.Invoke(ctx, "osops.unit_status", map[string]any{"unit": "ssh.service"})
	if err != nil || status["active_state"] != "failed" {
		t.Fatalf("unit_status mismatch: %+v err=%v", status, err)
	}
	failed, err := svc.Invoke(ctx, "osops.failed_units", nil)
	if err != nil || failed["count"] != 1 {
		t.Fatalf("failed_units mismatch: %+v err=%v", failed, err)
	}
	list, err := svc.Invoke(ctx, "osops.service_list", map[string]any{"limit": 1})
	if err != nil || list["total"] != 1 || list["count"] != 1 {
		t.Fatalf("service_list mismatch: %+v err=%v", list, err)
	}
	host, err := svc.Invoke(ctx, "osops.host_status", nil)
	if err != nil {
		t.Fatal(err)
	}
	disk, _ := host["disk"].(map[string]string)
	if disk["use_percent"] != "22%" {
		t.Fatalf("host_status mismatch: %+v", host)
	}
	dm, err := svc.Invoke(ctx, "osops.disk_mem_status", map[string]any{"top": 99})
	if err != nil || dm["top_limit"] != MaxTopProcessLimit {
		t.Fatalf("disk_mem_status mismatch: %+v err=%v", dm, err)
	}
	pac, err := svc.Invoke(ctx, "osops.pacman_query", map[string]any{"action": "installed", "limit": 1})
	if err != nil || pac["total"] != 2 || pac["count"] != 1 {
		t.Fatalf("pacman_query mismatch: %+v err=%v", pac, err)
	}
	if _, err := svc.Invoke(ctx, "osops.query_journal", map[string]any{"unit": "cron.service"}); err == nil || !strings.Contains(err.Error(), "unit_not_allowed") {
		t.Fatalf("journal policy must deny cron.service: %v", err)
	}
	j, err := svc.Invoke(ctx, "osops.query_journal", map[string]any{"unit": "ssh.service"})
	if err != nil || j["count"] != 1 {
		t.Fatalf("query_journal mismatch: %+v err=%v", j, err)
	}
}
