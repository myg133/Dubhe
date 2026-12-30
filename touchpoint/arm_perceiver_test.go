package touchpoint

import (
	"os"
	"path"
	"path/filepath"
	"testing"
	"time"
)

func withArmPaths(t *testing.T, sysRoot, netDev string, cronFiles []string, cronDir string) {
	t.Helper()
	oldSys, oldNet, oldFiles, oldDir := armSysRootPath, armNetDevPath, armCronFiles, armCronDirPath
	armSysRootPath, armNetDevPath, armCronFiles, armCronDirPath = sysRoot, netDev, cronFiles, cronDir
	t.Cleanup(func() {
		armSysRootPath, armNetDevPath, armCronFiles, armCronDirPath = oldSys, oldNet, oldFiles, oldDir
	})
}

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestArmSourceDefaultsAndValidation(t *testing.T) {
	cfg := &Config{
		TouchpointID: "tp-arm-cfg", OwnerDept: "it-ops", CoreAddr: "127.0.0.1:7443",
		DataDir: t.TempDir(), MCPServerURL: "http://127.0.0.1:9/mcp",
		Transport: TransportConfig{Mode: "dev_plaintext"},
		Sources: []SourceConfig{
			{Source: "arm-power-net", Kind: SourceKindArmPowerNet},
			{Source: "arm-cron", Kind: SourceKindArmCron},
		},
	}
	cfg.ApplyDefaults()
	if cfg.Sources[0].IntervalMs != DefaultArmPowerNetIntervalMs || cfg.Sources[1].IntervalMs != DefaultArmCronIntervalMs {
		t.Fatalf("arm source defaults mismatch: %+v", cfg.Sources)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("arm sources must validate: %v", err)
	}
	bad := SourceConfig{Source: "arm-cron", Kind: SourceKindArmCron, IntervalMs: -5}
	if err := validateArmSource(bad); err == nil {
		t.Fatal("negative interval must fail")
	}
}

func TestArmPowerNetPollSampleAndChange(t *testing.T) {
	dir := t.TempDir()
	sysRoot := filepath.Join(dir, "sys")
	netDev := filepath.Join(dir, "netdev")
	writeFile(t, path.Join(sysRoot, "class/power_supply/battery/status"), "Discharging\n")
	writeFile(t, path.Join(sysRoot, "class/power_supply/battery/capacity"), "53\n")
	writeFile(t, path.Join(sysRoot, "class/power_supply/battery/temp"), "300\n")
	writeFile(t, path.Join(sysRoot, "class/power_supply/dc/online"), "0\n")
	writeFile(t, path.Join(sysRoot, "class/power_supply/usb/online"), "0\n")
	writeFile(t, path.Join(sysRoot, "class/net/wlan0/operstate"), "up\n")
	writeFile(t, path.Join(sysRoot, "class/net/tun0/operstate"), "unknown\n")
	writeFile(t, netDev, "Inter-| Receive\n wlan0: 1000 1 0 0 0 0 0 0 2000 2 0 0 0 0 0 0\n tun0: 3000 1 0 0 0 0 0 0 4000 2 0 0 0 0 0 0\n")
	withArmPaths(t, sysRoot, netDev, nil, "")
	now := time.UnixMilli(1_800_000_000_000)
	src := SourceConfig{Source: "arm-power-net", Kind: SourceKindArmPowerNet, SchemaID: "os.power.net", SchemaVersion: "1", PriorityDefault: "NORMAL", Sensitivity: "S1", IntervalMs: 30000}
	tp, _ := newOSTestTouchpoint(t, []SourceConfig{src}, now)
	src = tp.cfg.Sources[0]
	tp.pollArmPowerNetSource(t.Context(), src)
	events, err := tp.store.UnackedEvents()
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].EventType != EventTypeArmPowerNetSample || events[0].EntityId != ArmEntityPowerNet || events[0].SchemaId != "os.power.net" {
		t.Fatalf("first sample event mismatch: %+v", events)
	}
	payload := unackedPayload(t, events[0].Payload)
	if payload["battery_status"] != "Discharging" || payload["battery_capacity_pct"] != float64(53) || payload["wlan0_operstate"] != "up" {
		t.Fatalf("sample payload mismatch: %+v", payload)
	}
	tp.pollArmPowerNetSource(t.Context(), src)
	events, _ = tp.store.UnackedEvents()
	if len(events) != 1 {
		t.Fatalf("same state must not re-emit, got %d", len(events))
	}
	writeFile(t, path.Join(sysRoot, "class/power_supply/battery/status"), "Charging\n")
	tp.pollArmPowerNetSource(t.Context(), src)
	events, _ = tp.store.UnackedEvents()
	if len(events) != 2 || events[1].EventType != EventTypeArmPowerNetChanged {
		t.Fatalf("state change must emit changed event: %+v", events)
	}
}

func TestArmCronPollStateAndChange(t *testing.T) {
	dir := t.TempDir()
	fileA := filepath.Join(dir, "root")
	fileB := filepath.Join(dir, "crontab")
	cronDir := filepath.Join(dir, "cron.d")
	writeFile(t, fileA, "0 * * * * echo hi\n")
	writeFile(t, fileB, "17 * * * * /bin/true\n")
	writeFile(t, path.Join(cronDir, "agentos"), "@reboot echo boot\n")
	writeFile(t, path.Join(cronDir, ".placeholder"), "ignored\n")
	withArmPaths(t, "/nonexistent-sys", "/nonexistent-netdev", []string{fileB, fileA}, cronDir)
	digest, count, ok := armCronDigest(armCronFiles, armCronDirPath)
	if !ok || count != 3 || len(digest) != len("sha256:")+64 {
		t.Fatalf("digest mismatch: %s %d %v", digest, count, ok)
	}
	now := time.UnixMilli(1_800_000_000_000)
	src := SourceConfig{Source: "arm-cron", Kind: SourceKindArmCron, SchemaID: "os.cron", SchemaVersion: "1", PriorityDefault: "NORMAL", Sensitivity: "S1", IntervalMs: 60000}
	tp, _ := newOSTestTouchpoint(t, []SourceConfig{src}, now)
	src = tp.cfg.Sources[0]
	tp.pollArmCronSource(t.Context(), src)
	events, _ := tp.store.UnackedEvents()
	if len(events) != 1 || events[0].EventType != EventTypeArmCronState || events[0].EntityId != ArmEntityCron {
		t.Fatalf("cron state event mismatch: %+v", events)
	}
	payload := unackedPayload(t, events[0].Payload)
	if payload["cron_file_count"] != float64(3) || payload["state_digest"] != digest {
		t.Fatalf("cron state payload mismatch: %+v", payload)
	}
	tp.pollArmCronSource(t.Context(), src)
	events, _ = tp.store.UnackedEvents()
	if len(events) != 1 {
		t.Fatalf("unchanged cron must not re-emit: %d", len(events))
	}
	writeFile(t, fileA, "1 * * * * echo changed\n")
	tp.pollArmCronSource(t.Context(), src)
	events, _ = tp.store.UnackedEvents()
	if len(events) != 2 || events[1].EventType != EventTypeArmCronChanged {
		t.Fatalf("cron change must emit changed event: %+v", events)
	}
	if newDigest, _ := unackedPayload(t, events[1].Payload)["state_digest"].(string); newDigest == "" || newDigest == digest {
		t.Fatal("changed payload must carry a new digest")
	}
	if _, _, ok := armCronDigest([]string{filepath.Join(dir, "missing")}, ""); ok {
		t.Fatal("no readable cron files must fail closed")
	}
}
