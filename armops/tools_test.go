package armops

import (
	"strings"
	"testing"
	"time"
)

func TestResolveWhitelists(t *testing.T) {
	logs, err := ResolveLogSpecs(nil)
	if err != nil || len(logs) != len(LogWhitelist) || logs[0].Name != "syslog" || logs[len(logs)-1].Name != "aria2" {
		t.Fatalf("default log specs mismatch: %+v err=%v", logs, err)
	}
	narrow, err := ResolveLogSpecs([]string{"/var/log/chargec.log"})
	if err != nil || len(narrow) != 1 || narrow[0].Name != "charge" {
		t.Fatalf("narrow log specs mismatch: %+v err=%v", narrow, err)
	}
	if _, err := ResolveLogSpecs([]string{"/var/log/unknown.log"}); err == nil {
		t.Fatal("unknown log path must fail")
	}
	if _, err := ResolveLogSpecs([]string{}); err == nil {
		t.Fatal("empty log whitelist must fail")
	}
	units, err := ResolveUnitSpecs(nil)
	if err != nil || len(units) != len(UnitWhitelist) || units[0].Name != "cron" || units[len(units)-1].Name != "xray" {
		t.Fatalf("default unit specs mismatch: %+v err=%v", units, err)
	}
	nu, err := ResolveUnitSpecs([]string{"cron", "xray"})
	if err != nil || len(nu) != 2 || nu[0].Name != "cron" || nu[1].Name != "xray" {
		t.Fatalf("narrow unit specs mismatch: %+v err=%v", nu, err)
	}
	if _, err := ResolveUnitSpecs([]string{"evil"}); err == nil {
		t.Fatal("unknown service must fail")
	}
	if _, err := ResolveUnitSpecs([]string{}); err == nil {
		t.Fatal("empty service whitelist must fail")
	}
}

func TestCollectDiskStatfs(t *testing.T) {
	f := newFakeFS()
	f.files["/proc/mounts"] = "/dev/block/loop0 / ext4 rw 0 0\n"
	statfs := func(p string) (FSStat, error) {
		return FSStat{Bsize: 1024, Blocks: 1000, Bfree: 780, Bavail: 780}, nil
	}
	d, err := CollectDiskStatfs(f, statfs, "/")
	if err != nil {
		t.Fatal(err)
	}
	if d.Filesystem != "/dev/block/loop0" || d.SizeKiB != 1000 || d.UsedKiB != 220 || d.AvailKiB != 780 || d.UsePct != 22 || d.MountedOn != "/" {
		t.Fatalf("statfs disk mismatch: %+v", d)
	}
	if _, err := CollectDiskStatfs(f, nil, "/"); err == nil {
		t.Fatal("nil statfs must fail")
	}
}

func runtimeTestFS() *fakeFS {
	f := newFakeFS()
	populateProcFS(f)
	f.files["/etc/init.d/cron"] = "script"
	f.files["/run/crond.pid"] = "7792\n"
	f.files["/var/log/chargec.log"] = "line1\nNow battery is: Charging.\nNow battery level is: 72.\n"
	f.files["/var/log/cf-ddns.log"] = "token=supersecret valuetoken more\nnormal line\n"
	f.files["/sys/class/power_supply/battery/status"] = "Discharging\n"
	f.files["/sys/class/power_supply/battery/capacity"] = "53\n"
	f.files["/sys/class/power_supply/battery/temp"] = "300\n"
	f.files["/sys/class/power_supply/dc/online"] = "0\n"
	f.files["/sys/class/power_supply/usb/online"] = "0\n"
	f.files["/sys/class/net/wlan0/operstate"] = "up\n"
	f.files["/sys/class/net/tun0/operstate"] = "unknown\n"
	f.files[NetDevPath] = "Inter-| Receive | Transmit\n wlan0: 150240410655 1 0 0 0 0 0 0 153750401089 2 0 0 0 0 0 0\n tun0: 3427249439 1 0 0 0 0 0 0 83313231438 2 0 0 0 0 0 0\n"
	return f
}

func TestRuntimeNarrowedWhitelistAndStatfsDisk(t *testing.T) {
	f := runtimeTestFS()
	f.links["/var/log/chargec.log"] = false
	logs, err := ResolveLogSpecs([]string{"/var/log/chargec.log"})
	if err != nil {
		t.Fatal(err)
	}
	units, err := ResolveUnitSpecs([]string{"cron"})
	if err != nil {
		t.Fatal(err)
	}
	rt := Runtime{
		FS: f,
		CollectDisk: func(mount string) (DiskStatus, error) {
			return CollectDiskStatfs(f, func(string) (FSStat, error) {
				return FSStat{Bsize: 1024, Blocks: 1000, Bfree: 780, Bavail: 780}, nil
			}, mount)
		},
		Now:   func() time.Time { return time.UnixMilli(1700000100000) },
		Logs:  logs,
		Units: units,
	}
	host, err := rt.Invoke("armops.host_status", nil)
	if err != nil || host["cpu_count"] != 4 || host["proc_count"] != 3 {
		t.Fatalf("host_status mismatch: %+v err=%v", host, err)
	}
	md, err := rt.Invoke("armops.mem_disk_status", map[string]any{"top": 2})
	if err != nil {
		t.Fatal(err)
	}
	disk, _ := md["disk"].(DiskStatus)
	if disk.UsePct != 22 || disk.Filesystem != "/" {
		t.Fatalf("mem_disk_status disk mismatch: %+v", md)
	}
	pl, err := rt.Invoke("armops.proc_list", map[string]any{"limit": 2, "sort": "pid"})
	if err != nil || pl["count"] != 2 {
		t.Fatalf("proc_list mismatch: %+v err=%v", pl, err)
	}
	svc, err := rt.Invoke("armops.service_status", nil)
	if err != nil || svc["count"] != 1 {
		t.Fatalf("service_status all mismatch: %+v err=%v", svc, err)
	}
	if _, err := rt.Invoke("armops.service_status", map[string]any{"name": "ssh"}); err == nil || !strings.Contains(err.Error(), "unit_not_allowed") {
		t.Fatalf("non-allowed service must fail: %v", err)
	}
	svcCron, err := rt.Invoke("armops.service_status", map[string]any{"name": "cron"})
	if err != nil {
		t.Fatal(err)
	}
	unitsOut := svcCron["units"].([]UnitStatus)
	if len(unitsOut) != 1 || !unitsOut[0].Running {
		t.Fatalf("cron service mismatch: %+v", svcCron)
	}
	logRes, err := rt.Invoke("armops.log_tail", map[string]any{"name": "charge", "lines": 3})
	if err != nil || logRes["count"] != 3 {
		t.Fatalf("log_tail mismatch: %+v err=%v", logRes, err)
	}
	if _, err := rt.Invoke("armops.log_tail", map[string]any{"name": "ddns"}); err == nil || !strings.Contains(err.Error(), "log_not_allowed") {
		t.Fatalf("non-allowed log must fail: %v", err)
	}
	f.links["/var/log/chargec.log"] = true
	if _, err := rt.Invoke("armops.log_tail", map[string]any{"name": "charge"}); err == nil || !strings.Contains(err.Error(), "symlink rejected") {
		t.Fatalf("symlink log must be rejected: %v", err)
	}
	f.links["/var/log/chargec.log"] = false
	pn, err := rt.Invoke("armops.power_net_status", nil)
	if err != nil || pn["ts_ms"] != time.UnixMilli(1700000100000).UnixMilli() {
		t.Fatalf("power_net_status mismatch: %+v err=%v", pn, err)
	}
	if _, err := rt.Invoke("armops.proc_list", map[string]any{"bogus": 1}); err == nil || !strings.Contains(err.Error(), "invalid_params") {
		t.Fatalf("unknown arg must fail: %v", err)
	}
}

func TestRuntimeDefaultWhitelistRedaction(t *testing.T) {
	f := runtimeTestFS()
	rt := Runtime{
		FS: f,
		CollectDisk: func(mount string) (DiskStatus, error) {
			return CollectDiskStatfs(f, func(string) (FSStat, error) {
				return FSStat{Bsize: 1024, Blocks: 1000, Bfree: 780, Bavail: 780}, nil
			}, mount)
		},
		Now: time.Now,
	}
	res, err := rt.Invoke("armops.log_tail", map[string]any{"name": "ddns", "lines": 10})
	if err != nil {
		t.Fatal(err)
	}
	lines := res["lines"].([]string)
	if len(lines) != 2 || !strings.Contains(lines[0], "<redacted>") || strings.Contains(strings.Join(lines, "\n"), "supersecret") {
		t.Fatalf("default log redaction mismatch: %+v", res)
	}
	svc, err := rt.Invoke("armops.service_status", nil)
	if err != nil {
		t.Fatal(err)
	}
	if svc["count"] != len(UnitWhitelist) {
		t.Fatalf("default service whitelist count mismatch: %+v", svc)
	}
}
