package osops

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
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

const archivedJournalName = "system@3a80676faf5143d298e890808dddf4ab-000000000000a81e-00065f1a3963cfc5.journal~"

func loadJournalFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(path.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(gz)
	if err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func journalFixtureFS(t *testing.T) *fakeOSFS {
	t.Helper()
	f := newFakeOSFS()
	f.files["/var/log/journal/machine/system.journal"] = loadJournalFixture(t, "journal-current.journal.gz")
	f.files["/var/log/journal/machine/"+archivedJournalName] = loadJournalFixture(t, "journal-archived.journal.gz")
	f.addDir("/var/log/journal", fakeOSEntry{name: "machine", dir: true})
	f.addDir("/var/log/journal/machine", fakeOSEntry{name: "system.journal", dir: false}, fakeOSEntry{name: archivedJournalName, dir: false})
	return f
}

func TestLocalSystemJournalQueries(t *testing.T) {
	sys := NewLocalSystem(journalFixtureFS(t), &fakeSystemd{}, nil)
	recs, err := sys.QueryJournal(context.Background(), JournalQuery{Unit: "systemd-journald.service"})
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 18 {
		t.Fatalf("expected 18 real journal records for systemd-journald.service, got %d", len(recs))
	}
	for i := 1; i < len(recs); i++ {
		if recs[i].TimestampMs < recs[i-1].TimestampMs {
			t.Fatalf("journal records not sorted by timestamp")
		}
	}
	first := recs[0]
	if first.Unit != "systemd-journald.service" || first.Cursor == "" || !strings.Contains(first.Cursor, "t=") || first.Message == "" {
		t.Fatalf("journal record fields mismatch: %+v", first)
	}
	limited, err := sys.QueryJournal(context.Background(), JournalQuery{Unit: "systemd-journald.service", Limit: 1})
	if err != nil || len(limited) != 1 || limited[0].Cursor != recs[len(recs)-1].Cursor {
		t.Fatalf("journal limit mismatch: %+v err=%v", limited, err)
	}
	after, err := sys.QueryJournal(context.Background(), JournalQuery{Units: []string{"systemd-journald.service"}, AfterCursor: first.Cursor})
	if err != nil || len(after) != len(recs)-1 {
		t.Fatalf("journal after cursor mismatch: len=%d err=%v", len(after), err)
	}
	byUnits, err := sys.QueryJournal(context.Background(), JournalQuery{Units: []string{"systemd-journald.service"}})
	if err != nil || len(byUnits) != len(recs) {
		t.Fatalf("journal units filter mismatch: len=%d err=%v", len(byUnits), err)
	}
	archiveSince := recs[0].TimestampMs - 1000
	archiveUntil := recs[0].TimestampMs + 1000
	archiveRecs, err := sys.QueryJournal(context.Background(), JournalQuery{
		Unit: "systemd-journald.service", SinceMs: archiveSince, UntilMs: archiveUntil,
	})
	if err != nil || len(archiveRecs) == 0 {
		t.Fatalf("archived journal window query must match archived records: len=%d err=%v", len(archiveRecs), err)
	}
	if _, err := sys.QueryJournal(context.Background(), JournalQuery{
		Unit: "nonexistent.service", SinceMs: recs[len(recs)-1].TimestampMs - 60000, UntilMs: recs[len(recs)-1].TimestampMs + 1000,
	}); err != nil {
		t.Fatalf("covered window with no matching unit must not error: %v", err)
	}
	emptyRecs, err := sys.QueryJournal(context.Background(), JournalQuery{
		Unit: "nonexistent.service", SinceMs: recs[len(recs)-1].TimestampMs - 60000, UntilMs: recs[len(recs)-1].TimestampMs + 1000,
	})
	if err != nil || len(emptyRecs) != 0 {
		t.Fatalf("covered window with no matching unit must return empty: len=%d err=%v", len(emptyRecs), err)
	}
	if earlyRecs, err := sys.QueryJournal(context.Background(), JournalQuery{
		Unit: "systemd-journald.service", SinceMs: 946_684_800_000, UntilMs: 949_190_400_000,
	}); err != nil || len(earlyRecs) != 0 {
		t.Fatalf("window before earliest file must return empty nil: len=%d err=%v", len(earlyRecs), err)
	}
	gapSince := time.Date(2026, 12, 29, 0, 0, 0, 0, time.Local).UnixMilli()
	if gapRecs, err := sys.QueryJournal(context.Background(), JournalQuery{
		Unit: "systemd-journald.service", SinceMs: gapSince, UntilMs: gapSince + 24*3600*1000,
	}); err != nil || len(gapRecs) != 0 {
		t.Fatalf("archive gap window must return empty nil: len=%d err=%v", len(gapRecs), err)
	}
	activeCand, err := readJournalCandidate(sys.fs(), journalFileInfo{path: "/var/log/journal/machine/system.journal"})
	if err != nil {
		t.Fatal(err)
	}
	activeTailMs := int64(activeCand.header.tailRealtimeUs / 1000)
	quietUntil := activeTailMs + 600_000
	quietSince := activeTailMs + 60_000
	quietSys := *sys
	quietSys.Now = func() time.Time { return time.UnixMilli(quietUntil + 1000) }
	if quietRecs, err := quietSys.QueryJournal(context.Background(), JournalQuery{
		Unit: "systemd-journald.service", SinceMs: quietSince, UntilMs: quietUntil,
	}); err != nil || len(quietRecs) != 0 {
		t.Fatalf("quiet window after active tail must return empty nil: len=%d err=%v", len(quietRecs), err)
	}
	windowed, sinceUs, untilUs := journalWindowBounds(JournalQuery{SinceMs: 1, UntilMs: 1000})
	if !windowed || sinceUs != 1000 || untilUs != 1_000_999 {
		t.Fatalf("journal window bounds mismatch: since=%d until=%d", sinceUs, untilUs)
	}
	if !headerIntersectsWindow(journalHeader{nEntries: 1, headRealtimeUs: 1_000_500, tailRealtimeUs: 1_000_900}, sinceUs, untilUs) {
		t.Fatal("sub-millisecond header range at until boundary must intersect")
	}
	if _, err := sys.QueryJournal(context.Background(), JournalQuery{
		Unit: "systemd-journald.service", SinceMs: 4_000_000_000_000, UntilMs: 4_000_000_001_000,
	}); err == nil || !strings.Contains(err.Error(), "no files covering") {
		t.Fatalf("future window must return explicit error: %v", err)
	}
	zeroRange := newFakeOSFS()
	rawCurrent := []byte(loadJournalFixture(t, "journal-current.journal.gz"))
	for i := 184; i < 200; i++ {
		rawCurrent[i] = 0
	}
	zeroRange.files["/var/log/journal/machine/system.journal"] = string(rawCurrent)
	zeroRange.addDir("/var/log/journal", fakeOSEntry{name: "machine", dir: true})
	zeroRange.addDir("/var/log/journal/machine", fakeOSEntry{name: "system.journal", dir: false})
	zeroSys := NewLocalSystem(zeroRange, &fakeSystemd{}, nil)
	boundaryMs := recs[len(recs)-1].TimestampMs
	zeroRecs, err := zeroSys.QueryJournal(context.Background(), JournalQuery{
		Unit: "systemd-journald.service", SinceMs: boundaryMs, UntilMs: boundaryMs,
	})
	if err != nil || len(zeroRecs) == 0 {
		t.Fatalf("zero head/tail realtime archive must still be scanned: len=%d err=%v", len(zeroRecs), err)
	}
	resolved, err := sys.QueryJournal(context.Background(), JournalQuery{Unit: "systemd-resolved.service"})
	if err != nil || len(resolved) != 21 {
		t.Fatalf("compressed journal data must decode: len=%d err=%v", len(resolved), err)
	}
	compressedSeen := 0
	for _, rec := range resolved {
		if !strings.HasPrefix(rec.Message, "Negative trust anchors:") {
			continue
		}
		compressedSeen++
		if rec.Unit != "systemd-resolved.service" || rec.Identifier == "" {
			t.Fatalf("compressed journal record mismatch: %+v", rec)
		}
	}
	if compressedSeen != 2 {
		t.Fatalf("expected 2 decoded compressed records, got %d", compressedSeen)
	}
	missing := NewLocalSystem(newFakeOSFS(), &fakeSystemd{}, nil)
	if _, err := missing.QueryJournal(context.Background(), JournalQuery{Unit: "systemd-journald.service"}); err == nil {
		t.Fatal("missing journal dir must error")
	}
	bad := newFakeOSFS()
	bad.files["/var/log/journal/machine/system.journal"] = "garbage"
	bad.addDir("/var/log/journal", fakeOSEntry{name: "machine", dir: true})
	bad.addDir("/var/log/journal/machine", fakeOSEntry{name: "system.journal", dir: false})
	if _, err := NewLocalSystem(bad, &fakeSystemd{}, nil).QueryJournal(context.Background(), JournalQuery{Unit: "systemd-journald.service"}); err == nil {
		t.Fatal("corrupt journal file must error")
	}
	badArchive := journalFixtureFS(t)
	badArchive.files["/var/log/journal/machine/system@bad.journal~"] = "garbage"
	badArchive.addDir("/var/log/journal/machine",
		fakeOSEntry{name: "system.journal", dir: false},
		fakeOSEntry{name: archivedJournalName, dir: false},
		fakeOSEntry{name: "system@bad.journal~", dir: false},
	)
	if _, err := NewLocalSystem(badArchive, &fakeSystemd{}, nil).QueryJournal(context.Background(), JournalQuery{Unit: "systemd-journald.service"}); err == nil {
		t.Fatal("corrupt archived journal file must error explicitly")
	}
}

func singleJournalFS(raw string) *fakeOSFS {
	f := newFakeOSFS()
	f.files["/var/log/journal/machine/system.journal"] = raw
	f.addDir("/var/log/journal", fakeOSEntry{name: "machine", dir: true})
	f.addDir("/var/log/journal/machine", fakeOSEntry{name: "system.journal", dir: false})
	return f
}

func TestJournalCompressedDecodeErrors(t *testing.T) {
	base := loadJournalFixture(t, "journal-current.journal.gz")
	magic := []byte{0x28, 0xb5, 0x2f, 0xfd}
	idx := bytes.Index([]byte(base), magic)
	if idx < journalDataHeaderCompact {
		t.Fatalf("fixture missing zstd compressed data object: idx=%d", idx)
	}
	flagsPos := idx - journalDataHeaderCompact + 1
	if byte(base[flagsPos]) != journalCompressedZSTD {
		t.Fatalf("fixture compressed object flags mismatch: 0x%x", base[flagsPos])
	}
	corrupt := []byte(base)
	corrupt[idx] = 0x00
	if _, err := NewLocalSystem(singleJournalFS(string(corrupt)), &fakeSystemd{}, nil).QueryJournal(context.Background(), JournalQuery{Unit: "systemd-resolved.service"}); err == nil || !strings.Contains(err.Error(), "compressed") {
		t.Fatalf("corrupt zstd journal data must return explicit error: %v", err)
	}
	for _, tc := range []struct {
		name  string
		flags byte
	}{
		{name: "xz", flags: journalCompressedXZ},
		{name: "lz4", flags: journalCompressedLZ4},
		{name: "multiple", flags: journalCompressedXZ | journalCompressedZSTD},
	} {
		raw := []byte(base)
		raw[flagsPos] = tc.flags
		_, err := NewLocalSystem(singleJournalFS(string(raw)), &fakeSystemd{}, nil).QueryJournal(context.Background(), JournalQuery{Unit: "systemd-resolved.service"})
		if err == nil || !strings.Contains(err.Error(), "compressed") {
			t.Fatalf("%s compressed journal data must return explicit error: %v", tc.name, err)
		}
	}
}

func TestListJournalFilesKeepsActiveWithManyFiles(t *testing.T) {
	f := newFakeOSFS()
	entries := []os.DirEntry{fakeOSEntry{name: "system.journal", dir: false}}
	for i := 0; i < 40; i++ {
		entries = append(entries, fakeOSEntry{name: fmt.Sprintf("system@%02d.journal~", i), dir: false})
	}
	f.addDir("/var/log/journal", fakeOSEntry{name: "machine", dir: true})
	f.addDir("/var/log/journal/machine", entries...)
	files, ok := listJournalFiles(f, []string{"/var/log/journal"})
	if !ok || len(files) != 41 {
		t.Fatalf("journal file selection mismatch: ok=%v len=%d", ok, len(files))
	}
	active := false
	for _, info := range files {
		if info.active {
			active = true
		}
	}
	if !active {
		t.Fatal("active system.journal must be kept when many archive files exist")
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
	if mem.TotalKiB != 8028896 || mem.AvailableKiB != 1834244 || mem.BuffCacheKiB != 2100000 || mem.SharedKiB != 175000 || mem.UsedKiB != 6194652 {
		t.Fatalf("memory mismatch: %+v", mem)
	}
	if mem.UsedKiB != mem.TotalKiB-mem.AvailableKiB {
		t.Fatalf("used_kib must match total-available: %+v", mem)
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
	for _, tc := range []struct {
		name string
		data string
	}{
		{"zstd", string([]byte{0x28, 0xb5, 0x2f, 0xfd, 1, 2, 3, 4})},
		{"xz", string([]byte{0xfd, 0x37, 0x7a, 0x58, 0x5a, 0x00, 1, 2})},
	} {
		cf := pacmanTestFS(t)
		cf.files[PacmanSync+"/core.db"] = tc.data
		csys := NewLocalSystem(cf, &fakeSystemd{}, nil)
		if _, err := csys.PacmanUpgrades(context.Background()); err == nil || !strings.Contains(err.Error(), "compression unsupported") {
			t.Fatalf("%s sync db must return explicit unsupported error: %v", tc.name, err)
		}
	}
	broken := pacmanTestFS(t)
	broken.files[PacmanSync+"/core.db"] = "not a tar archive"
	if _, err := NewLocalSystem(broken, &fakeSystemd{}, nil).PacmanUpgrades(context.Background()); err == nil {
		t.Fatal("corrupt sync db must return error")
	}
	noSync := pacmanTestFS(t)
	delete(noSync.dirs, PacmanSync)
	if _, err := NewLocalSystem(noSync, &fakeSystemd{}, nil).PacmanUpgrades(context.Background()); err == nil || !strings.Contains(err.Error(), "sync database unavailable") {
		t.Fatalf("missing sync dir must return error: %v", err)
	}
}

func TestServiceInvokeWithLocalSystemAndPolicy(t *testing.T) {
	f := journalFixtureFS(t)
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
	ctx := context.Background()
	allJournal, err := sys.QueryJournal(ctx, JournalQuery{Unit: "systemd-journald.service"})
	if err != nil || len(allJournal) == 0 {
		t.Fatalf("journal fixture query failed: %v", err)
	}
	maxMs := allJournal[len(allJournal)-1].TimestampMs
	svc := Service{
		Sys: sys,
		Now: func() time.Time { return time.UnixMilli(maxMs + 1000) },
		Units: UnitPolicy{Enforce: true, Allowed: map[string]bool{
			"ssh.service": true, "systemd-journald.service": true,
		}},
	}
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
	j, err := svc.Invoke(ctx, "osops.query_journal", map[string]any{
		"unit": "systemd-journald.service", "since_ms": maxMs - 6*3600*1000, "until_ms": maxMs + 1000,
	})
	if err != nil || j["count"] != 7 {
		t.Fatalf("query_journal mismatch: %+v err=%v", j, err)
	}
	emptySvc := Service{Sys: sys, Now: svc.Now, Units: UnitPolicy{Enforce: true, Allowed: map[string]bool{}}}
	for _, toolName := range []string{"osops.failed_units", "osops.service_list"} {
		if _, err := emptySvc.Invoke(ctx, toolName, nil); err == nil || !strings.Contains(err.Error(), "whitelist is empty") {
			t.Fatalf("%s must fail explicitly on empty whitelist: %v", toolName, err)
		}
	}
	if _, err := emptySvc.Invoke(ctx, "osops.unit_status", map[string]any{"unit": "ssh.service"}); err == nil || !strings.Contains(err.Error(), "unit_not_allowed") {
		t.Fatalf("unit_status must fail closed on empty whitelist: %v", err)
	}
}
