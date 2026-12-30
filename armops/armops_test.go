package armops

import (
	"os"
	"strings"
	"testing"
)

func populateProcFS(f *fakeFS) {
	f.files[LoadAvgPath] = "4.76 3.66 3.03 1/1455 10182\n"
	f.files[UptimePath] = "4912352.53 38196785.86\n"
	f.files[CPUInfoPath] = "processor\t: 0\nprocessor\t: 1\nprocessor\t: 2\nprocessor\t: 3\n"
	f.files[MeminfoPath] = "MemTotal: 5861796 kB\nMemFree: 85992 kB\nMemAvailable: 4827364 kB\nSwapTotal: 2621436 kB\nSwapFree: 2433108 kB\n"
	f.dirs[ProcRoot] = []os.DirEntry{
		fakeEntry{name: "8469", dir: true}, fakeEntry{name: "7792", dir: true},
		fakeEntry{name: "1", dir: true}, fakeEntry{name: "self", dir: true}, fakeEntry{name: "77", dir: false},
	}
	f.files[ProcRoot+"/8469/stat"] = "8469 (easytier-core) S 8197 1 1 0 -1 4194304 0 0 0 0 0 0 0 0 20 0 1 0 100 0 0"
	f.files[ProcRoot+"/8469/statm"] = "1000 600 0 0 0 0 0"
	f.files[ProcRoot+"/7792/stat"] = "7792 (cron) S 1 1 1 0 -1 4194304 0 0 0 0 0 0 0 0 20 0 1 0 100 0 0"
	f.files[ProcRoot+"/7792/statm"] = "100 10 0 0 0 0 0"
	f.files["/run/crond.pid"] = "7792\n"
	f.files[ProcRoot+"/1/stat"] = "1 (init) S 0 0 0 0 0 0 0 0 0 0 0 0 0 0 20 0 1 0 1 0 0"
	f.files[ProcRoot+"/1/statm"] = "500 300 0 0 0 0 0"
}

func TestCollectProcsTopAndServices(t *testing.T) {
	f := newFakeFS()
	populateProcFS(f)
	procs := CollectProcs(f, ProcRoot)
	if len(procs) != 3 {
		t.Fatalf("expected 3 numeric procs, got %d: %+v", len(procs), procs)
	}
	top := TopProcs(procs, 2)
	if len(top) != 2 || top[0].PID != 8469 || top[1].PID != 1 {
		t.Fatalf("top mismatch: %+v", top)
	}
	if top[0].RSSKiB != 600*int64(os.Getpagesize())/1024 {
		t.Fatalf("rss math mismatch: %+v", top[0])
	}
	units, err := CollectServiceStatus(f, procs, "")
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]UnitStatus{}
	for _, u := range units {
		byName[u.Name] = u
	}
	if !byName["cron"].Running || byName["cron"].Count != 1 || byName["cron"].PIDs[0] != 7792 || byName["cron"].State != "running" || !byName["cron"].PidFilePresent || byName["cron"].PidFilePID != 7792 {
		t.Fatalf("cron status mismatch: %+v", byName["cron"])
	}
	if !byName["easytier-core"].Running || byName["easytier-core"].Count != 1 {
		t.Fatalf("easytier status mismatch: %+v", byName["easytier-core"])
	}
	if byName["rsyslog"].Running || byName["rsyslog"].State != "not_observed" || byName["ssh"].Running || byName["xray"].Running {
		t.Fatalf("unexpected running units: %+v", byName)
	}
	if _, err := CollectServiceStatus(f, procs, "cron"); err != nil {
		t.Fatalf("single whitelisted unit must pass: %v", err)
	}
	if _, err := CollectServiceStatus(f, procs, "sshd-arbitrary"); err == nil || !strings.Contains(err.Error(), "unit_not_allowed") {
		t.Fatalf("non-whitelisted unit must fail: %v", err)
	}
}

func TestReadLogTailWhitelistRedactionAndSymlink(t *testing.T) {
	f := newFakeFS()
	f.files["/var/log/chargec.log"] = "line1\nNow battery is: Charging.\nNow battery level is: 72.\n"
	f.files["/var/log/cf-ddns.log"] = "token=supersecret valuetoken more\nnormal line\n"
	f.links["/var/log/cf-ddns.log"] = true
	if _, err := ReadLogTail(f, "../etc/passwd", 10); err == nil || !strings.Contains(err.Error(), "log_not_allowed") {
		t.Fatalf("non-whitelisted log must fail: %v", err)
	}
	res, err := ReadLogTail(f, "charge", 2)
	if err != nil {
		t.Fatal(err)
	}
	if res.Count != 2 || res.Lines[0] != "Now battery is: Charging." || res.Lines[1] != "Now battery level is: 72." || !res.Truncated {
		t.Fatalf("tail mismatch: %+v", res)
	}
	if _, err := ReadLogTail(f, "ddns", 10); err == nil || !strings.Contains(err.Error(), "symlink rejected") {
		t.Fatalf("symlink log must be rejected: %v", err)
	}
	f.links["/var/log/cf-ddns.log"] = false
	red, err := ReadLogTail(f, "ddns", 10)
	if err != nil {
		t.Fatal(err)
	}
	if red.Redacted != 1 || strings.Contains(strings.Join(red.Lines, "\n"), "supersecret") || !strings.Contains(red.Lines[0], "<redacted>") {
		t.Fatalf("redaction mismatch: %+v", red)
	}
	if _, err := ReadLogTail(f, "syslog", 10); err == nil || !strings.Contains(err.Error(), "log_unreadable") {
		t.Fatalf("missing log must be unreadable: %v", err)
	}
}

func TestCollectBatteryNetAndDisk(t *testing.T) {
	f := newFakeFS()
	f.files["/sys/class/power_supply/battery/status"] = "Discharging\n"
	f.files["/sys/class/power_supply/battery/capacity"] = "53\n"
	f.files["/sys/class/power_supply/battery/temp"] = "300\n"
	f.files["/sys/class/power_supply/dc/online"] = "0\n"
	f.files["/sys/class/power_supply/usb/online"] = "0\n"
	f.files["/sys/class/net/wlan0/operstate"] = "up\n"
	f.files["/sys/class/net/tun0/operstate"] = "unknown\n"
	f.files[NetDevPath] = "Inter-| Receive | Transmit\n wlan0: 150240410655 1 0 0 0 0 0 0 153750401089 2 0 0 0 0 0 0\n tun0: 3427249439 1 0 0 0 0 0 0 83313231438 2 0 0 0 0 0 0\n"
	b := CollectBattery(f, SysRoot)
	if b.Status != "Discharging" || b.CapacityPct != 53 || b.TempC != 30.0 || b.TempRaw != 300 {
		t.Fatalf("battery mismatch: %+v", b)
	}
	p := CollectPowerState(f, SysRoot)
	if p.WirelessOnline != 0 || p.UsbOnline != 0 {
		t.Fatalf("power mismatch: %+v", p)
	}
	n := CollectNetState(f, SysRoot, NetDevPath)
	if n.Wlan0Operstate != "up" || n.Tun0Operstate != "unknown" || n.Wlan0RxBytes != 150240410655 || n.Tun0TxBytes != 83313231438 {
		t.Fatalf("net state mismatch: %+v", n)
	}
	runner := func(name string, args ...string) (string, error) {
		return "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/block/loop0 52428800 11534336 40894464 22% /\n", nil
	}
	d, err := CollectDisk(runner, "/")
	if err != nil || d.UsePct != 22 || d.SizeKiB != 52428800 {
		t.Fatalf("disk mismatch: %+v err=%v", d, err)
	}
}
