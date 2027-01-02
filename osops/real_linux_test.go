package osops

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func requireRealSystem(t *testing.T) {
	t.Helper()
	if os.Getenv("AGENTOS_REAL_HOST") != "1" {
		t.Skip("real host test disabled; set AGENTOS_REAL_HOST=1")
	}
	if _, err := os.Stat("/run/dbus/system_bus_socket"); err != nil {
		t.Skip("system bus socket unavailable")
	}
}

func TestRealHostDBusHelloListUnitsGetAll(t *testing.T) {
	requireRealSystem(t)
	ctx := context.Background()
	sys := NewLocalSystem(OSFS{}, &DBusSystemd{}, nil)
	units, err := sys.ServiceUnits(ctx)
	if err != nil || len(units) == 0 {
		t.Fatalf("real ListUnits failed: len=%d err=%v", len(units), err)
	}
	detail, err := sys.UnitStatus(ctx, "systemd-journald.service")
	if err != nil {
		t.Fatalf("real UnitProperties.GetAll failed: %v", err)
	}
	if detail.Unit != "systemd-journald.service" || detail.LoadState == "" || detail.ActiveState == "" || detail.SubState == "" {
		t.Fatalf("real unit detail mismatch: %+v", detail)
	}
	if detail.MainPID == "" || detail.MainPID == "0" || detail.StatusLine == "" {
		t.Fatalf("real unit properties mismatch: %+v", detail)
	}
	raw, err := (&DBusSystemd{}).ListUnits(ctx)
	if err != nil || len(raw) == 0 {
		t.Fatalf("real direct DBusSystemd.ListUnits failed: len=%d err=%v", len(raw), err)
	}
	path, err := (&DBusSystemd{}).LoadUnit(ctx, "systemd-journald.service")
	if err != nil || path == "" {
		t.Fatalf("real LoadUnit failed: path=%q err=%v", path, err)
	}
	props, err := (&DBusSystemd{}).UnitProperties(ctx, path)
	if err != nil || len(props) == 0 {
		t.Fatalf("real GetAll failed: len=%d err=%v", len(props), err)
	}
}

func journalctlJSONCount(t *testing.T, unit string, sinceMs, untilMs int64) int {
	t.Helper()
	cmd := exec.Command("/usr/sbin/journalctl",
		"-u", unit,
		"--since", "@"+strconv.FormatInt(sinceMs/1000, 10),
		"--until", "@"+strconv.FormatInt((untilMs+999)/1000, 10),
		"--no-pager", "-q", "--output", "json")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("journalctl failed: %v: %s", err, out)
	}
	count := 0
	for _, line := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	return count
}

func TestRealHostJournalMatchesJournalctl(t *testing.T) {
	requireRealSystem(t)
	nowSec := time.Now().Unix()
	sinceMs := (nowSec - 6*3600) * 1000
	untilMs := nowSec * 1000
	ctx := context.Background()
	sys := NewLocalSystem(OSFS{}, &DBusSystemd{}, nil)
	recs, err := sys.QueryJournal(ctx, JournalQuery{Unit: "systemd-journald.service", SinceMs: sinceMs, UntilMs: untilMs})
	if err != nil {
		t.Fatalf("real journal query failed: %v", err)
	}
	expected := journalctlJSONCount(t, "systemd-journald.service", sinceMs, untilMs)
	if len(recs) != expected {
		t.Fatalf("real journal count mismatch: parsed=%d journalctl=%d", len(recs), expected)
	}
	if expected == 0 {
		t.Fatal("expected systemd-journald entries in the last 6h on real host")
	}
	all, err := sys.QueryJournal(ctx, JournalQuery{Unit: "systemd-journald.service"})
	if err != nil || len(all) < len(recs) {
		t.Fatalf("real all-window journal query failed: len=%d err=%v", len(all), err)
	}
	if _, err := sys.QueryJournal(ctx, JournalQuery{Unit: "systemd-resolved.service"}); err == nil || !strings.Contains(err.Error(), "compressed") {
		t.Fatalf("real compressed journal object must return explicit error: %v", err)
	}
}

func TestRealHostPacmanMatchesPacman(t *testing.T) {
	requireRealSystem(t)
	ctx := context.Background()
	if _, err := os.Stat(PacmanSync); err != nil {
		t.Skip("pacman sync db unavailable")
	}
	sys := NewLocalSystem(OSFS{}, &DBusSystemd{}, nil)
	upgrades, err := sys.PacmanUpgrades(ctx)
	if err != nil {
		t.Fatalf("real PacmanUpgrades failed: %v", err)
	}
	cmd := exec.Command("/usr/sbin/pacman", "-Qu")
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
			t.Fatalf("pacman -Qu failed: %v", err)
		}
	}
	var pacmanSet []string
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) >= 1 {
			pacmanSet = append(pacmanSet, fields[0])
		}
	}
	if len(upgrades) != len(pacmanSet) {
		t.Fatalf("real pacman upgradable mismatch: parsed=%d pacman=%d parsed=%+v pacman=%v", len(upgrades), len(pacmanSet), upgrades, pacmanSet)
	}
	for i, up := range upgrades {
		if up.Name != pacmanSet[i] {
			t.Fatalf("real pacman upgradable name mismatch at %d: %q vs %q", i, up.Name, pacmanSet[i])
		}
	}
	installed, err := sys.PacmanInstalled(ctx)
	if err != nil || len(installed) == 0 {
		t.Fatalf("real PacmanInstalled failed: len=%d err=%v", len(installed), err)
	}
	info, err := sys.PacmanInfo(ctx, installed[0].Name)
	if err != nil || info["Name"] != installed[0].Name || info["Version"] != installed[0].Version {
		t.Fatalf("real PacmanInfo mismatch: %+v err=%v", info, err)
	}
}

func writePacmanTemp(t *testing.T, syncData []byte) *LocalSystem {
	t.Helper()
	root := t.TempDir()
	local := filepath.Join(root, "local")
	sync := filepath.Join(root, "sync")
	if err := os.MkdirAll(filepath.Join(local, "zlib-1.3-1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local, "zlib-1.3-1", "desc"), []byte("%NAME%\nzlib\n\n%VERSION%\n1.3-1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sync, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sync, "core.db"), syncData, 0o644); err != nil {
		t.Fatal(err)
	}
	return &LocalSystem{FS: OSFS{}, PacmanLocal: local, PacmanSync: sync}
}

func TestRealHostPacmanUnsupportedCompression(t *testing.T) {
	requireRealSystem(t)
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"zstd", []byte{0x28, 0xb5, 0x2f, 0xfd, 0x01, 0x02, 0x03, 0x04}},
		{"xz", []byte{0xfd, 0x37, 0x7a, 0x58, 0x5a, 0x00, 0x01, 0x02}},
	} {
		sys := writePacmanTemp(t, tc.data)
		_, err := sys.PacmanUpgrades(context.Background())
		if err == nil || !strings.Contains(err.Error(), "compression unsupported") || !strings.Contains(err.Error(), tc.name) {
			t.Fatalf("%s sync db must fail explicitly on real host: %v", tc.name, err)
		}
	}
}
