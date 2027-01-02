package osops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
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

type testJournalRecord struct {
	TsMs    int64
	Unit    string
	Comm    string
	PID     string
	Message string
}

func jsonStringField(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if v, ok := m[key].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func decodeJournalMessageValue(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		buf := make([]byte, 0, len(t))
		for _, item := range t {
			if f, ok := item.(float64); ok {
				buf = append(buf, byte(f))
			}
		}
		return string(buf)
	default:
		return ""
	}
}

func truncateJournalMessage(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max]) + "…"
}

func journalctlJSONRecords(t *testing.T, unit string, sinceMs, untilMs int64, windowed bool) []testJournalRecord {
	t.Helper()
	args := []string{"--no-pager", "-q", "--output", "json"}
	if unit != "" {
		args = append(args, "-u", unit)
	}
	if windowed {
		args = append(args, "--since", "@"+strconv.FormatInt(sinceMs/1000, 10), "--until", "@"+strconv.FormatInt((untilMs+999)/1000, 10))
	}
	out, err := exec.Command("/usr/sbin/journalctl", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("journalctl %v failed: %v: %s", args, err, out)
	}
	records := make([]testJournalRecord, 0)
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			t.Fatalf("journalctl json parse: %v line=%s", err, line)
		}
		ts, _ := strconv.ParseInt(jsonStringField(obj, "__REALTIME_TIMESTAMP"), 10, 64)
		record := testJournalRecord{
			TsMs: ts / 1000,
			Unit: jsonStringField(obj, "UNIT", "_SYSTEMD_UNIT"),
			Comm: jsonStringField(obj, "_COMM"),
			PID:  jsonStringField(obj, "_PID"),
		}
		if v, ok := obj["MESSAGE"]; ok {
			record.Message = truncateJournalMessage(decodeJournalMessageValue(v), MaxJournalMessageRunes)
		}
		records = append(records, record)
	}
	return records
}

func recordsKey(tsMs int64, unit, comm, pid, message string) string {
	return fmt.Sprintf("%d|%s|%s|%s|%s", tsMs, unit, comm, pid, message)
}

func compareJournalRecords(t *testing.T, label string, got []JournalRecord, want []testJournalRecord) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s count mismatch: parsed=%d journalctl=%d", label, len(got), len(want))
	}
	gotKeys := make([]string, 0, len(got))
	for _, rec := range got {
		gotKeys = append(gotKeys, recordsKey(rec.TimestampMs, rec.Unit, rec.Comm, rec.PID, rec.Message))
	}
	wantKeys := make([]string, 0, len(want))
	for _, rec := range want {
		wantKeys = append(wantKeys, recordsKey(rec.TsMs, rec.Unit, rec.Comm, rec.PID, rec.Message))
	}
	sort.Strings(gotKeys)
	sort.Strings(wantKeys)
	for i := range gotKeys {
		if gotKeys[i] != wantKeys[i] {
			t.Fatalf("%s key field mismatch at %d:\nparsed:   %s\njournalctl: %s", label, i, gotKeys[i], wantKeys[i])
		}
	}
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
	compareJournalRecords(t, "last-6h systemd-journald", recs, journalctlJSONRecords(t, "systemd-journald.service", sinceMs, untilMs, true))
	dayStart := time.Date(2026, 12, 27, 0, 0, 0, 0, time.Local)
	histSince := dayStart.UnixMilli()
	histUntil := dayStart.Add(24 * time.Hour).UnixMilli()
	histRecs, err := sys.QueryJournal(ctx, JournalQuery{Unit: "systemd-journald.service", SinceMs: histSince, UntilMs: histUntil})
	if err != nil {
		t.Fatalf("real historical archive window query failed: %v", err)
	}
	histWant := journalctlJSONRecords(t, "systemd-journald.service", histSince, histUntil, true)
	if len(histWant) == 0 {
		t.Fatal("expected historical archive entries for systemd-journald.service on 2026-12-27")
	}
	compareJournalRecords(t, "archive-day systemd-journald", histRecs, histWant)
	allRecs, err := sys.QueryJournal(ctx, JournalQuery{Unit: "systemd-journald.service"})
	if err != nil {
		t.Fatalf("real full unit journal query failed: %v", err)
	}
	allWant := journalctlJSONRecords(t, "systemd-journald.service", 0, 0, false)
	if len(allRecs) <= len(recs) {
		t.Fatalf("full unit query must include archived entries: full=%d recent=%d", len(allRecs), len(recs))
	}
	compareJournalRecords(t, "full-history systemd-journald", allRecs, allWant)
	if _, err := sys.QueryJournal(ctx, JournalQuery{
		Unit: "systemd-journald.service", SinceMs: 4_000_000_000_000, UntilMs: 4_000_000_001_000,
	}); err == nil || !strings.Contains(err.Error(), "no files covering") {
		t.Fatalf("uncovered historical window must return explicit error: %v", err)
	}
}

func countTrustAnchorRecords(records []JournalRecord) int {
	count := 0
	for _, rec := range records {
		if strings.HasPrefix(rec.Message, "Negative trust anchors:") {
			count++
		}
	}
	return count
}

func TestRealHostJournalCompressedMatchesJournalctl(t *testing.T) {
	requireRealSystem(t)
	ctx := context.Background()
	sys := NewLocalSystem(OSFS{}, &DBusSystemd{}, nil)
	cutoffMs := (time.Now().Unix() - 10) * 1000
	resolvedRecs, err := sys.QueryJournal(ctx, JournalQuery{Unit: "systemd-resolved.service", UntilMs: cutoffMs})
	if err != nil {
		t.Fatalf("real compressed unit journal query failed: %v", err)
	}
	resolvedWant := journalctlJSONRecords(t, "systemd-resolved.service", 0, cutoffMs, true)
	if len(resolvedWant) == 0 {
		t.Fatal("expected systemd-resolved entries on real host")
	}
	compareJournalRecords(t, "full-history systemd-resolved compressed", resolvedRecs, resolvedWant)
	if countTrustAnchorRecords(resolvedRecs) == 0 {
		t.Fatal("expected decoded compressed trust anchors entries for systemd-resolved")
	}
	allRecs, err := sys.QueryJournal(ctx, JournalQuery{UntilMs: cutoffMs})
	if err != nil {
		t.Fatalf("real all-units journal query failed: %v", err)
	}
	compareJournalRecords(t, "full-history all-units compressed", allRecs, journalctlJSONRecords(t, "", 0, cutoffMs, true))
	dayStart := time.Date(2026, 3, 5, 0, 0, 0, 0, time.Local)
	histSince := dayStart.UnixMilli()
	histUntil := dayStart.Add(24 * time.Hour).UnixMilli()
	histRecs, err := sys.QueryJournal(ctx, JournalQuery{SinceMs: histSince, UntilMs: histUntil})
	if err != nil {
		t.Fatalf("real historical compressed window query failed: %v", err)
	}
	compareJournalRecords(t, "archive-day all-units compressed", histRecs, journalctlJSONRecords(t, "", histSince, histUntil, true))
	if countTrustAnchorRecords(histRecs) == 0 {
		t.Fatal("expected decoded compressed archive entry in historical window")
	}
}

func TestRealHostJournalWindowSemantics(t *testing.T) {
	requireRealSystem(t)
	ctx := context.Background()
	sys := NewLocalSystem(OSFS{}, &DBusSystemd{}, nil)
	matches, err := filepath.Glob("/var/log/journal/*/system.journal")
	if err != nil || len(matches) == 0 {
		t.Skip("active system journal unavailable")
	}
	f, err := OSFS{}.Open(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	hdr, err := readJournalHeader(f, st.Size())
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	quietBase := time.UnixMilli(int64(hdr.tailRealtimeUs / 1000)).Add(30 * time.Minute)
	quietSys := *sys
	quietSys.Now = func() time.Time { return quietBase }
	quietSince := quietBase.Add(-15 * time.Minute).UnixMilli()
	quietUntil := quietBase.UnixMilli()
	quietRecs, err := quietSys.QueryJournal(ctx, JournalQuery{
		Unit: "systemd-journald.service", SinceMs: quietSince, UntilMs: quietUntil,
	})
	if err != nil || len(quietRecs) != 0 {
		t.Fatalf("quiet window after active tail must return empty nil: len=%d err=%v", len(quietRecs), err)
	}
	dayStart := time.Date(2026, 12, 27, 0, 0, 0, 0, time.Local)
	gapSince := dayStart.Add(5 * time.Hour).UnixMilli()
	gapUntil := dayStart.Add(6 * time.Hour).UnixMilli()
	if wantGap := journalctlJSONRecords(t, "", gapSince, gapUntil, true); len(wantGap) != 0 {
		t.Fatalf("expected historical gap window to have 0 journalctl entries, got %d", len(wantGap))
	}
	gapRecs, err := sys.QueryJournal(ctx, JournalQuery{SinceMs: gapSince, UntilMs: gapUntil})
	if err != nil || len(gapRecs) != 0 {
		t.Fatalf("historical gap window must return empty nil: len=%d err=%v", len(gapRecs), err)
	}
	earlySince := time.Date(2000, 1, 1, 0, 0, 0, 0, time.Local).UnixMilli()
	earlyUntil := earlySince + 3600*1000
	if wantEarly := journalctlJSONRecords(t, "", earlySince, earlyUntil, true); len(wantEarly) != 0 {
		t.Fatalf("expected pre-history window to have 0 journalctl entries, got %d", len(wantEarly))
	}
	earlyRecs, err := sys.QueryJournal(ctx, JournalQuery{SinceMs: earlySince, UntilMs: earlyUntil})
	if err != nil || len(earlyRecs) != 0 {
		t.Fatalf("window before earliest journal must return empty nil: len=%d err=%v", len(earlyRecs), err)
	}
	nowMs := time.Now().UnixMilli()
	if _, err := sys.QueryJournal(ctx, JournalQuery{SinceMs: nowMs + 3600*1000, UntilMs: nowMs + 7200*1000}); err == nil || !strings.Contains(err.Error(), "no files covering") {
		t.Fatalf("future window must return explicit error: %v", err)
	}
	activeTailGap := nowMs - int64(hdr.tailRealtimeUs/1000)
	if activeTailGap > 15*60*1000 {
		defaultRecs, err := sys.QueryJournal(ctx, JournalQuery{Unit: "systemd-journald.service", SinceMs: nowMs - 15*60*1000, UntilMs: nowMs})
		if err != nil || len(defaultRecs) != 0 {
			t.Fatalf("idle default window must return empty nil: len=%d err=%v", len(defaultRecs), err)
		}
		if idleWant := journalctlJSONRecords(t, "systemd-journald.service", nowMs-15*60*1000, nowMs, true); len(idleWant) != 0 {
			t.Fatalf("expected idle default window 0 journalctl entries, got %d", len(idleWant))
		}
	}
	firstTs := histFirstTs(t, sys)
	boundaryRecs, err := sys.QueryJournal(ctx, JournalQuery{Unit: "systemd-journald.service", SinceMs: firstTs, UntilMs: firstTs})
	if err != nil || len(boundaryRecs) == 0 {
		t.Fatalf("single-ms boundary query must include matching record: len=%d err=%v", len(boundaryRecs), err)
	}
	for _, rec := range boundaryRecs {
		if rec.TimestampMs != firstTs {
			t.Fatalf("boundary query returned out-of-window record: %+v", rec)
		}
	}
}

func histFirstTs(t *testing.T, sys *LocalSystem) int64 {
	t.Helper()
	dayStart := time.Date(2026, 12, 27, 0, 0, 0, 0, time.Local)
	recs, err := sys.QueryJournal(context.Background(), JournalQuery{
		Unit: "systemd-journald.service", SinceMs: dayStart.UnixMilli(), UntilMs: dayStart.Add(24 * time.Hour).UnixMilli(),
	})
	if err != nil || len(recs) == 0 {
		t.Fatalf("historical window query failed: len=%d err=%v", len(recs), err)
	}
	return recs[0].TimestampMs
}

func TestRealHostJournalRotationKeepsUnread(t *testing.T) {
	requireRealSystem(t)
	matches, err := filepath.Glob("/var/log/journal/*/system.journal")
	if err != nil || len(matches) == 0 {
		t.Skip("active system journal unavailable")
	}
	src, err := os.Open(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	tmp := t.TempDir()
	dstPath := filepath.Join(tmp, "system.journal")
	dst, err := os.Create(dstPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		t.Fatal(err)
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
	sys := &LocalSystem{FS: OSFS{}, Systemd: &DBusSystemd{}, JournalDirs: []string{tmp}}
	ctx := context.Background()
	before, err := sys.QueryJournal(ctx, JournalQuery{Unit: "systemd-journald.service"})
	if err != nil || len(before) < 2 {
		t.Fatalf("active journal query mismatch: len=%d err=%v", len(before), err)
	}
	resolvedBefore, err := sys.QueryJournal(ctx, JournalQuery{Unit: "systemd-resolved.service"})
	if err != nil || len(resolvedBefore) == 0 {
		t.Fatalf("active compressed journal query mismatch: len=%d err=%v", len(resolvedBefore), err)
	}
	cursor := before[0].Cursor
	unread := len(before) - 1
	if err := os.Rename(dstPath, dstPath+"~"); err != nil {
		t.Fatal(err)
	}
	after, err := sys.QueryJournal(ctx, JournalQuery{Unit: "systemd-journald.service", AfterCursor: cursor})
	if err != nil || len(after) != unread {
		t.Fatalf("rotation lost unread entries: want=%d got=%d err=%v", unread, len(after), err)
	}
	all, err := sys.QueryJournal(ctx, JournalQuery{Unit: "systemd-journald.service"})
	if err != nil || len(all) != len(before) {
		t.Fatalf("rotated archive not fully included: before=%d after=%d err=%v", len(before), len(all), err)
	}
	resolvedAfter, err := sys.QueryJournal(ctx, JournalQuery{Unit: "systemd-resolved.service"})
	if err != nil || len(resolvedAfter) != len(resolvedBefore) {
		t.Fatalf("rotated compressed archive mismatch: before=%d after=%d err=%v", len(resolvedBefore), len(resolvedAfter), err)
	}
	for i := range resolvedBefore {
		if resolvedAfter[i].Cursor != resolvedBefore[i].Cursor || resolvedAfter[i].Message != resolvedBefore[i].Message {
			t.Fatalf("rotated compressed record mismatch at %d: before=%+v after=%+v", i, resolvedBefore[i], resolvedAfter[i])
		}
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
