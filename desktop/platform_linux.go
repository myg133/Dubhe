package desktop

import (
	"image"
	"os"
	"strconv"
	"strings"
)

type linuxPlatform struct {
	mode string
}

func newLinuxPlatform() Platform {
	mode := os.Getenv("XDG_SESSION_TYPE")
	if strings.EqualFold(mode, "wayland") || os.Getenv("WAYLAND_DISPLAY") != "" {
		return &linuxPlatform{mode: "wayland"}
	}
	if strings.TrimSpace(os.Getenv("DISPLAY")) != "" {
		return &linuxPlatform{mode: "x11"}
	}
	return &linuxPlatform{mode: "headless"}
}

func init() {
	platformFactory = func() Platform { return newLinuxPlatform() }
	platformValidateExePath = func(string) error { return nil }
}

func (p *linuxPlatform) fail(detail string) error {
	return Err(ReasonDesktopUnavailable, p.mode+": "+detail)
}

type linuxProcStat struct {
	pid        int
	ppid       int
	pgrp       int
	sid        int
	startTicks uint64
	comm       string
}

func parseLinuxProcStat(pid int, raw string) (linuxProcStat, bool) {
	start := strings.Index(raw, "(")
	end := strings.LastIndex(raw, ")")
	if start < 0 || end <= start || end+2 > len(raw) {
		return linuxProcStat{}, false
	}
	fields := strings.Fields(raw[end+2:])
	if len(fields) < 20 {
		return linuxProcStat{}, false
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return linuxProcStat{}, false
	}
	pgrp, err := strconv.Atoi(fields[2])
	if err != nil {
		return linuxProcStat{}, false
	}
	sid, err := strconv.Atoi(fields[3])
	if err != nil {
		return linuxProcStat{}, false
	}
	startTicks, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return linuxProcStat{}, false
	}
	return linuxProcStat{pid: pid, ppid: ppid, pgrp: pgrp, sid: sid, startTicks: startTicks, comm: raw[start+1 : end]}, true
}

func readLinuxProcStat(pid int) (linuxProcStat, bool) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return linuxProcStat{}, false
	}
	return parseLinuxProcStat(pid, string(raw))
}

func (p *linuxPlatform) Processes() ([]ProcessBasic, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, p.fail("procfs unavailable")
	}
	out := make([]ProcessBasic, 0, len(entries))
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(ent.Name())
		if err != nil || pid <= 0 {
			continue
		}
		st, ok := readLinuxProcStat(pid)
		if !ok {
			continue
		}
		out = append(out, ProcessBasic{PID: st.pid, ParentPID: st.ppid, Name: st.comm})
	}
	if len(out) == 0 {
		return nil, p.fail("procfs returned no processes")
	}
	return out, nil
}

func (p *linuxPlatform) ProcessDetail(pid int) (ProcessDetail, error) {
	st, ok := readLinuxProcStat(pid)
	if !ok {
		return ProcessDetail{}, p.fail("process detail unavailable")
	}
	exe, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
	if err != nil {
		return ProcessDetail{}, p.fail("process exe unavailable")
	}
	return ProcessDetail{ExePath: exe, StartTimeMs: int64(st.startTicks) * 10, SessionID: st.sid}, nil
}

func (p *linuxPlatform) ListWindows() ([]RawWindow, error) {
	return nil, p.fail("x11 window enumeration is not available in the zero-dependency build")
}

func (p *linuxPlatform) ForegroundWindow() (uint64, error) {
	return 0, p.fail("x11 foreground window is not available in the zero-dependency build")
}

func (p *linuxPlatform) WindowAtRoot(int, int) (uint64, error) {
	return 0, p.fail("x11 hit testing is not available in the zero-dependency build")
}

func (p *linuxPlatform) CaptureScreen() (*image.RGBA, Rect, error) {
	return nil, Rect{}, p.fail("screen capture is not available in the zero-dependency build")
}

func (p *linuxPlatform) SecureDesktop() bool {
	return p.mode != "x11"
}

func (p *linuxPlatform) Click(int, int, string, int) error {
	return p.fail("input injection is disabled in the zero-dependency build")
}

func (p *linuxPlatform) TypeText(string) error {
	return p.fail("input injection is disabled in the zero-dependency build")
}

func (p *linuxPlatform) DisplayIndex(Rect) int {
	return 0
}

func (p *linuxPlatform) VirtualScreen() Rect {
	return Rect{}
}
