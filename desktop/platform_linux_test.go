package desktop

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestParseLinuxProcStat(t *testing.T) {
	raw := "4321 (my worker) S 100 4321 4321 0 -1 4194560 100 0 0 0 5 3 0 0 20 0 2 0 98765 123456 789 0 0 0"
	st, ok := parseLinuxProcStat(4321, raw)
	if !ok || st.pid != 4321 || st.ppid != 100 || st.pgrp != 4321 || st.sid != 4321 || st.startTicks != 98765 || st.comm != "my worker" {
		t.Fatalf("proc stat parse mismatch: ok=%v st=%+v", ok, st)
	}
	badFields := []string{"S", "1", "2", "3"}
	for len(badFields) < 19 {
		badFields = append(badFields, "0")
	}
	badFields = append(badFields, "bad")
	for _, bad := range []string{"", "1234 (short) S 1 2 3", "1234 broken", "1234 (x) " + strings.Join(badFields, " ")} {
		if _, ok := parseLinuxProcStat(1234, bad); ok {
			t.Fatalf("invalid proc stat must be rejected: %q", bad)
		}
	}
}

func TestLinuxPlatformSessionFailClosedAndProcRead(t *testing.T) {
	t.Setenv("XDG_SESSION_TYPE", "wayland")
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	t.Setenv("DISPLAY", "")
	p, ok := newLinuxPlatform().(*linuxPlatform)
	if !ok || p.mode != "wayland" || !p.SecureDesktop() {
		t.Fatalf("wayland session must select fail-closed mode: ok=%v p=%+v", ok, p)
	}
	if _, err := p.ListWindows(); ReasonCode(err) != ReasonDesktopUnavailable || !strings.Contains(err.Error(), "wayland") {
		t.Fatalf("wayland window enum must fail closed: %v", err)
	}
	if _, _, err := p.CaptureScreen(); ReasonCode(err) != ReasonDesktopUnavailable {
		t.Fatalf("wayland capture must fail closed: %v", err)
	}
	if err := p.Click(1, 1, "left", 1); ReasonCode(err) != ReasonDesktopUnavailable {
		t.Fatalf("wayland click must fail closed: %v", err)
	}
	if err := p.TypeText("abc"); ReasonCode(err) != ReasonDesktopUnavailable {
		t.Fatalf("wayland type must fail closed: %v", err)
	}
	t.Setenv("XDG_SESSION_TYPE", "x11")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("DISPLAY", ":0")
	p, ok = newLinuxPlatform().(*linuxPlatform)
	if !ok || p.mode != "x11" || p.SecureDesktop() {
		t.Fatalf("x11 session detection mismatch: ok=%v p=%+v", ok, p)
	}
	procs, err := p.Processes()
	if err != nil || len(procs) == 0 {
		t.Fatalf("x11 process list must read procfs: count=%d err=%v", len(procs), err)
	}
	detail, err := p.ProcessDetail(os.Getpid())
	if err != nil || detail.ExePath == "" || detail.StartTimeMs <= 0 {
		t.Fatalf("x11 process detail mismatch: %+v err=%v", detail, err)
	}
	if _, err := p.ListWindows(); ReasonCode(err) != ReasonDesktopUnavailable {
		t.Fatalf("x11 window enum without zero-dependency adapter must fail closed: %v", err)
	}
	if err := ValidateExePath("/usr/bin/example"); err != nil {
		t.Fatalf("linux exe path validation must accept absolute paths: %v", err)
	}
	t.Setenv("XDG_SESSION_TYPE", "")
	t.Setenv("DISPLAY", "")
	p, ok = newLinuxPlatform().(*linuxPlatform)
	if !ok || p.mode != "headless" || !p.SecureDesktop() {
		t.Fatalf("headless session detection mismatch: ok=%v p=%+v", ok, p)
	}
	if _, _, err := p.CaptureScreen(); ReasonCode(err) != ReasonDesktopUnavailable {
		t.Fatalf("headless capture must fail closed: %v", err)
	}
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(os.Getpid()) + "/stat")
	if err == nil {
		if st, ok := parseLinuxProcStat(os.Getpid(), string(raw)); !ok || st.pid != os.Getpid() {
			t.Fatalf("self proc stat parse failed: %+v", st)
		}
	}
}
