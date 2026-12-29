package selfanchor

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func defaultProcessProbe(name string) (bool, int) {
	bin := name
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(bin), ".exe") {
		bin += ".exe"
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("tasklist", "/FI", "IMAGENAME eq "+bin, "/FO", "CSV", "/NH")
	} else {
		cmd = exec.Command("pgrep", "-x", name)
	}
	out, err := cmd.Output()
	if err != nil {
		return false, 0
	}
	text := string(out)
	if runtime.GOOS == "windows" {
		lower := strings.ToLower(text)
		if !strings.Contains(lower, strings.ToLower(bin)) {
			return false, 0
		}
		line := strings.Split(strings.TrimSpace(text), "\n")[0]
		fields := strings.Split(line, `","`)
		if len(fields) >= 2 {
			pid, _ := strconv.Atoi(strings.Trim(strings.TrimSpace(fields[1]), `"`))
			return true, pid
		}
		return true, 0
	}
	line := strings.Split(strings.TrimSpace(text), "\n")[0]
	pid, _ := strconv.Atoi(strings.TrimSpace(line))
	return pid > 0, pid
}

func defaultDiskFree(path string) (uint64, uint64, error) {
	if runtime.GOOS == "windows" {
		vol := filepath.VolumeName(path)
		if vol == "" {
			abs, err := filepath.Abs(path)
			if err == nil {
				vol = filepath.VolumeName(abs)
			}
		}
		vol = strings.TrimSuffix(vol, ":")
		if vol == "" {
			return 0, 0, errors.New("cannot resolve volume for path")
		}
		cmd := exec.Command("powershell", "-NoProfile", "-Command", fmt.Sprintf("$p=Get-PSDrive -Name '%s'; Write-Output (($p.Used+$p.Free).ToString()+' '+$p.Free.ToString())", strings.ReplaceAll(vol, "'", "")))
		out, err := cmd.Output()
		if err != nil {
			return 0, 0, err
		}
		fields := strings.Fields(strings.TrimSpace(string(out)))
		if len(fields) < 2 {
			return 0, 0, errors.New("disk stats unavailable")
		}
		total, _ := strconv.ParseUint(fields[0], 10, 64)
		free, _ := strconv.ParseUint(fields[1], 10, 64)
		return total, free, nil
	}
	out, err := exec.Command("df", "-k", path).Output()
	if err != nil {
		return 0, 0, err
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 2 {
		return 0, 0, errors.New("disk stats unavailable")
	}
	fields := strings.Fields(lines[len(lines)-1])
	if len(fields) < 4 {
		return 0, 0, errors.New("disk stats unavailable")
	}
	totalK, _ := strconv.ParseUint(fields[1], 10, 64)
	freeK, _ := strconv.ParseUint(fields[3], 10, 64)
	return totalK * 1024, freeK * 1024, nil
}

func defaultProbe(network, address string, timeout time.Duration) error {
	if network == "tcp-tls" {
		d := &net.Dialer{Timeout: timeout}
		conn, err := tls.DialWithDialer(d, "tcp", address, &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true})
		if err != nil {
			return err
		}
		_ = conn.Close()
		return nil
	}
	conn, err := net.DialTimeout("tcp", address, timeout)
	if err != nil {
		return err
	}
	_ = conn.Close()
	return nil
}

func processAlivePID(pid int) bool {
	if pid <= 0 {
		return false
	}
	if runtime.GOOS == "windows" {
		out, err := exec.Command("tasklist", "/FI", fmt.Sprintf("PID eq %d", pid), "/FO", "CSV", "/NH").Output()
		if err != nil {
			return false
		}
		return strings.Contains(string(out), strconv.Itoa(pid))
	}
	_, err := os.Stat(fmt.Sprintf("/proc/%d", pid))
	return err == nil
}

func pidProbeForRelay(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !processAlivePID(pid) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return !processAlivePID(pid)
}
