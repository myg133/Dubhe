package armops

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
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
	links map[string]bool
}

func newFakeFS() *fakeFS {
	return &fakeFS{files: map[string]string{}, dirs: map[string][]os.DirEntry{}, links: map[string]bool{}}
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
		mode := fs.FileMode(0o644)
		if f.links[name] {
			mode = fs.ModeSymlink | 0o777
		}
		return fakeInfo{name: filepath.Base(name), size: int64(len(v)), mode: mode}, nil
	}
	return nil, errors.New("not found")
}

func (f *fakeFS) ReadTail(name string, maxBytes int64) ([]byte, error) {
	v, ok := f.files[name]
	if !ok {
		return nil, errors.New("not found")
	}
	if maxBytes > 0 && int64(len(v)) > maxBytes {
		v = v[int64(len(v))-maxBytes:]
	}
	return []byte(v), nil
}

func TestParseMeminfoAndLoad(t *testing.T) {
	info, ok := ParseMeminfo("MemTotal: 5861796 kB\nMemFree: 85992 kB\nMemAvailable: 4827364 kB\nBuffers: 788872 kB\nCached: 3918316 kB\nSwapTotal: 2621436 kB\nSwapFree: 2433108 kB\nSReclaimable: 174224 kB\n")
	if !ok || info.TotalKiB != 5861796 || info.AvailableKiB != 4827364 || info.SwapTotalKiB != 2621436 {
		t.Fatalf("meminfo mismatch: %+v ok=%v", info, ok)
	}
	if info.UsedPct() != 17.6 || info.SwapUsedPct() != 7.2 {
		t.Fatalf("pct mismatch: used=%.1f swap=%.1f", info.UsedPct(), info.SwapUsedPct())
	}
	if _, ok := ParseMeminfo("garbage"); ok {
		t.Fatal("garbage meminfo must fail")
	}
	load, ok := ParseLoadAvg("4.76 3.66 3.03 1/1455 10182\n")
	if !ok || load.Load1 != 4.76 || load.Running != 1 || load.Total != 1455 {
		t.Fatalf("load mismatch: %+v ok=%v", load, ok)
	}
	if _, ok := ParseLoadAvg("x y z"); ok {
		t.Fatal("bad load must fail")
	}
	if up, ok := ParseUptime("4912352.53 38196785.86\n"); !ok || up != 4912352.53 {
		t.Fatalf("uptime mismatch: %v %v", up, ok)
	}
}

func TestParseProcStatAndStatm(t *testing.T) {
	st, ok := ParseProcStat("8469 (easytier-core) S 8197 8197 8197 0 -1 4194304 100 0 0 0 1 2 0 0 20 0 12 0 123 456 789")
	if !ok || st.Comm != "easytier-core" || st.State != "S" || st.PPID != 8197 {
		t.Fatalf("stat mismatch: %+v ok=%v", st, ok)
	}
	st2, ok := ParseProcStat("123 (weird (name)) R 1 2 3")
	if !ok || st2.Comm != "weird (name)" || st2.State != "R" || st2.PPID != 1 {
		t.Fatalf("nested parens mismatch: %+v ok=%v", st2, ok)
	}
	if _, ok := ParseProcStat("garbage"); ok {
		t.Fatal("bad stat must fail")
	}
	if pages, ok := ParseStatm("100 25 10 0 0 0"); !ok || pages != 25 {
		t.Fatalf("statm mismatch: %d %v", pages, ok)
	}
	if _, ok := ParseStatm("x"); ok {
		t.Fatal("bad statm must fail")
	}
	if CountCPUs("processor\t: 0\nmodel name\t: x\nprocessor\t: 1\n") != 2 {
		t.Fatal("cpu count mismatch")
	}
}

func TestParseNetDevAndDF(t *testing.T) {
	counters := ParseNetDev("Inter-|   Receive | Transmit\n face |bytes packets errs drop fifo frame compressed multicast|bytes packets errs drop fifo colls carrier compressed\n  wlan0: 150240410655 100 0 0 0 0 0 0 153750401089 200 0 0 0 0 0 0\n    tun0: 3427249439 10 0 0 0 0 0 0 83313231438 20 0 0 0 0 0 0\n")
	if counters["wlan0"].RxBytes != 150240410655 || counters["tun0"].TxBytes != 83313231438 {
		t.Fatalf("netdev mismatch: %+v", counters)
	}
	df := "Filesystem     1024-blocks    Used Available Capacity Mounted on\n/dev/block/loop0   52428800 11534336  40894464      22% /\n"
	st, ok := ParseDFK(df, "/")
	if !ok || st.Filesystem != "/dev/block/loop0" || st.SizeKiB != 52428800 || st.UsePct != 22 || st.MountedOn != "/" {
		t.Fatalf("df mismatch: %+v ok=%v", st, ok)
	}
	if _, ok := ParseDFK(df, "/data"); ok {
		t.Fatal("missing mount must fail")
	}
}

func TestRedactAndTruncate(t *testing.T) {
	line, changed := RedactLine("2026-12-30 token=abc123 password: hunter2 ok")
	if !changed || strings.Contains(line, "abc123") || strings.Contains(line, "hunter2") || !strings.Contains(line, "token=<redacted>") {
		t.Fatalf("assign redact mismatch: %q", line)
	}
	line2, changed2 := RedactLine("use sk-abcdefghijklmnop and eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abcdefgh")
	if !changed2 || strings.Contains(line2, "sk-abcdef") || strings.Contains(line2, "eyJhbGci") {
		t.Fatalf("token redact mismatch: %q", line2)
	}
	if l, c := RedactLine("plain log line 123"); c || l != "plain log line 123" {
		t.Fatalf("plain line changed: %q %v", l, c)
	}
	if TruncateRunes("你好世界", 2) != "你好…" {
		t.Fatalf("truncate runes wrong")
	}
}
