package scaffold

const generatedCLIProcWindowsGo = `package anchor

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

func cliApplyProcessAttrs(cmd *exec.Cmd, caps []uintptr) error {
	if len(caps) > 0 {
		return errors.New("capability_unsupported")
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= 0x00000200
	return nil
}

func cliKillProcessTree(p *os.Process) error {
	if p == nil {
		return nil
	}
	kill := exec.Command("taskkill", "/PID", strconv.Itoa(p.Pid), "/T", "/F")
	kill.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := kill.Run(); err != nil {
		_ = p.Kill()
		return err
	}
	return nil
}

func cliSudoSupported() bool {
	return false
}

func cliCapsSupported() bool {
	return false
}
`

const generatedCLIProcLinuxGo = `package anchor

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

func cliApplyProcessAttrs(cmd *exec.Cmd, caps []uintptr) error {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	if len(caps) > 0 {
		cmd.SysProcAttr.AmbientCaps = append([]uintptr(nil), caps...)
	}
	return nil
}

func cliKillProcessTree(p *os.Process) error {
	if p == nil {
		return nil
	}
	err := syscall.Kill(-p.Pid, syscall.SIGKILL)
	killErr := p.Kill()
	if err != nil && killErr != nil {
		return errors.New("kill_failed")
	}
	return nil
}

func cliSudoSupported() bool {
	return true
}

func cliCapsSupported() bool {
	return true
}
`

const generatedCLIProcDarwinGo = `package anchor

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

func cliApplyProcessAttrs(cmd *exec.Cmd, caps []uintptr) error {
	if len(caps) > 0 {
		return errors.New("capability_unsupported")
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	return nil
}

func cliKillProcessTree(p *os.Process) error {
	if p == nil {
		return nil
	}
	err := syscall.Kill(-p.Pid, syscall.SIGKILL)
	killErr := p.Kill()
	if err != nil && killErr != nil {
		return errors.New("kill_failed")
	}
	return nil
}

func cliSudoSupported() bool {
	return true
}

func cliCapsSupported() bool {
	return false
}
`
