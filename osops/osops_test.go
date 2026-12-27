package osops

import (
	"strings"
	"testing"
)

func TestRestartWhitelistIsHardCoded(t *testing.T) {
	if !IsRestartAllowed("cron.service") || !IsRestartAllowed("rsyslog.service") {
		t.Fatal("cron.service and rsyslog.service must be whitelisted")
	}
	for _, unit := range []string{"ssh.service", "cron", "cron.service ", "../cron.service", "-cron.service", ""} {
		if IsRestartAllowed(unit) {
			t.Fatalf("unit %q must not be whitelisted", unit)
		}
	}
	if got := strings.Join(RestartWhitelist(), ","); got != "cron.service,rsyslog.service" {
		t.Fatalf("whitelist mismatch: %s", got)
	}
}

func TestValidUnitNameAndIdempotencyKey(t *testing.T) {
	if !ValidUnitName("cron.service") || !ValidUnitName("user@1000.service") || !ValidUnitName("rsyslog.service") {
		t.Fatal("valid unit names rejected")
	}
	for _, s := range []string{"", "-cron.service", "cron service", "cron.service;reboot", "a/b", strings.Repeat("a", 129)} {
		if ValidUnitName(s) {
			t.Fatalf("invalid unit name accepted: %q", s)
		}
	}
	if !ValidIdempotencyKey("idem-123") || ValidIdempotencyKey("bad key") || ValidIdempotencyKey("") {
		t.Fatal("idempotency key validation mismatch")
	}
}

func TestParseFailedUnits(t *testing.T) {
	out := "cron.service loaded failed failed Regular background program processing daemon\n" +
		"● ssh.service loaded failed failed OpenSSH server daemon\n" +
		"0 loaded units listed.\n"
	units := ParseFailedUnits(out)
	if len(units) != 1 {
		t.Fatalf("expected 1 parsed unit, got %d: %+v", len(units), units)
	}
	if units[0].Unit != "cron.service" || units[0].ActiveState != "failed" || units[0].Description == "" {
		t.Fatalf("unexpected parsed failed unit: %+v", units[0])
	}
}

func TestParseShowOutput(t *testing.T) {
	props := ParseShowOutput("LoadState=loaded\nActiveState=inactive\nSubState=dead\nExecMainPID=0\n")
	if props["LoadState"] != "loaded" || props["ActiveState"] != "inactive" || props["SubState"] != "dead" || props["ExecMainPID"] != "0" {
		t.Fatalf("unexpected show props: %+v", props)
	}
}

func TestParseJournalRecords(t *testing.T) {
	stdout := `{"__CURSOR":"c1","__REALTIME_TIMESTAMP":"1798369501902313","_SYSTEMD_UNIT":"cron.service","_COMM":"CRON","_PID":"3789","SYSLOG_IDENTIFIER":"CRON","PRIORITY":"6","MESSAGE":"pam_unix(cron:session): session closed for user root"}` + "\n" +
		`{"__CURSOR":"c2","__REALTIME_TIMESTAMP":"1798369502000000","UNIT":"cron.service","_SYSTEMD_UNIT":"init.scope","_COMM":"systemd","_PID":"1","SYSLOG_IDENTIFIER":"systemd","PRIORITY":"6","MESSAGE":"Stopped cron.service."}` + "\n" +
		`{"__CURSOR":"c3","__REALTIME_TIMESTAMP":"1798369503000000","_SYSTEMD_UNIT":"cron.service","MESSAGE":[104,105]}` + "\n"
	recs := ParseJournalRecords(stdout)
	if len(recs) != 3 {
		t.Fatalf("expected 3 records, got %d", len(recs))
	}
	if recs[0].TimestampMs != 1798369501902 || recs[0].Unit != "cron.service" || recs[0].Comm != "CRON" {
		t.Fatalf("unexpected first record: %+v", recs[0])
	}
	if recs[1].Unit != "cron.service" || recs[1].Comm != "systemd" || recs[1].PID != "1" || recs[1].Message != "Stopped cron.service." {
		t.Fatalf("unexpected systemd record: %+v", recs[1])
	}
	if recs[2].Message != "hi" {
		t.Fatalf("message byte array decode mismatch: %q", recs[2].Message)
	}
}

func TestParseHostStatus(t *testing.T) {
	df := "Filesystem      Size  Used Avail Use% Mounted on\n/dev/vda2        30G  4.8G   24G  17% /\n"
	disk := ParseDFRoot(df)
	if disk["filesystem"] != "/dev/vda2" || disk["size"] != "30G" || disk["use_percent"] != "17%" || disk["mounted_on"] != "/" {
		t.Fatalf("unexpected disk parse: %+v", disk)
	}
	free := "               total        used        free      shared  buff/cache   available\nMem:         2014832      338800     1522380        1000      304536     1676032\nSwap:        2097148           0     2097148\n"
	mem := ParseFreeOutput(free)
	if mem["total_kib"] != "2014832" || mem["available_kib"] != "1676032" || mem["swap_total_kib"] != "2097148" {
		t.Fatalf("unexpected memory parse: %+v", mem)
	}
}

func TestTruncateText(t *testing.T) {
	s := TruncateText("abcdef", 3)
	if s != "abc…" {
		t.Fatalf("truncate mismatch: %q", s)
	}
	if TruncateText("abc", 3) != "abc" {
		t.Fatal("short text must be unchanged")
	}
}
