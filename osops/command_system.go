package osops

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

type CommandSystem struct {
	Runner Runner
}

func (c CommandSystem) runner() Runner {
	if c.Runner == nil {
		return ExecRunner
	}
	return c.Runner
}

func (c CommandSystem) QueryJournal(ctx context.Context, q JournalQuery) ([]JournalRecord, error) {
	if q.Unit != "" {
		args := []string{
			"--no-pager", "--output=json",
			"--unit", q.Unit,
			"--since", "@" + strconv.FormatInt(q.SinceMs/1000, 10),
			"--until", "@" + strconv.FormatInt((q.UntilMs+999)/1000, 10),
			"--lines", strconv.Itoa(q.Limit),
		}
		res := c.runner()(ctx, PathJournalctl, args...)
		if res.Failed() && strings.TrimSpace(res.Stdout) == "" {
			return nil, fmt.Errorf("journalctl failed: %s", res.ErrorText())
		}
		return ParseJournalRecords(res.Stdout), nil
	}
	var args []string
	if q.AfterCursor != "" {
		args = []string{"--no-pager", "--output=json", "--after-cursor=" + q.AfterCursor}
	} else {
		args = []string{"--no-pager", "--output=json", "--lines", strconv.Itoa(max(q.Limit, 1))}
	}
	for _, u := range q.Units {
		args = append(args, "--unit", u)
	}
	res := c.runner()(ctx, PathJournalctl, args...)
	if res.Failed() {
		return nil, fmt.Errorf("journalctl failed: %s", res.ErrorText())
	}
	return ParseJournalRecords(res.Stdout), nil
}

func (c CommandSystem) UnitStatus(ctx context.Context, unit string) (UnitDetail, error) {
	show := c.runner()(ctx, PathSystemctl,
		"show", unit, "--no-pager",
		"-p", "Id", "-p", "LoadState", "-p", "ActiveState", "-p", "SubState",
		"-p", "UnitFileState", "-p", "NRestarts", "-p", "ExecMainPID",
		"-p", "ActiveEnterTimestamp", "-p", "InactiveEnterTimestamp")
	if show.Failed() {
		return UnitDetail{}, fmt.Errorf("systemctl show failed: %s", show.ErrorText())
	}
	props := ParseShowOutput(show.Stdout)
	isActiveRes := c.runner()(ctx, PathSystemctl, "is-active", unit)
	isActive := strings.TrimSpace(strings.Split(isActiveRes.Stdout, "\n")[0])
	if isActive == "" {
		isActive = props["ActiveState"]
	}
	statusRes := c.runner()(ctx, PathSystemctl, "status", unit, "--no-pager", "--lines=0")
	statusLine := ""
	for _, line := range strings.Split(statusRes.Stdout, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			statusLine = TruncateText(line, MaxJournalMessageRunes)
			break
		}
	}
	return UnitDetail{
		Unit: unit, IsActive: isActive,
		LoadState: props["LoadState"], ActiveState: props["ActiveState"], SubState: props["SubState"],
		UnitFileState: props["UnitFileState"], NRestarts: props["NRestarts"], MainPID: props["ExecMainPID"],
		ActiveEnterTimestamp: props["ActiveEnterTimestamp"], InactiveEnterTimestamp: props["InactiveEnterTimestamp"],
		StatusLine: statusLine,
	}, nil
}

func (c CommandSystem) FailedUnits(ctx context.Context) ([]FailedUnit, error) {
	res := c.runner()(ctx, PathSystemctl, "list-units", "--state=failed", "--no-legend", "--plain", "--no-pager")
	if res.Failed() && strings.TrimSpace(res.Stdout) == "" {
		return nil, fmt.Errorf("systemctl list-units failed: %s", res.ErrorText())
	}
	return ParseFailedUnits(res.Stdout), nil
}

func (c CommandSystem) ServiceUnits(ctx context.Context) ([]ServiceUnit, error) {
	res := c.runner()(ctx, PathSystemctl, "list-units", "--type=service", "--all", "--no-legend", "--plain", "--no-pager")
	if res.Failed() && strings.TrimSpace(res.Stdout) == "" {
		return nil, fmt.Errorf("systemctl list-units failed: %s", res.ErrorText())
	}
	return ParseServiceUnits(res.Stdout), nil
}

func (c CommandSystem) HostDisk(ctx context.Context) (map[string]string, error) {
	res := c.runner()(ctx, PathDF, "-h", "/")
	if res.Failed() {
		return nil, fmt.Errorf("df failed: %s", res.ErrorText())
	}
	return ParseDFRoot(res.Stdout), nil
}

func (c CommandSystem) HostMemory(ctx context.Context) (MemoryInfo, error) {
	res := c.runner()(ctx, PathFree, "-k")
	if res.Failed() {
		return MemoryInfo{}, fmt.Errorf("free failed: %s", res.ErrorText())
	}
	return MemoryInfoFromFreeMap(ParseFreeOutput(res.Stdout)), nil
}

func (c CommandSystem) TopProcesses(ctx context.Context, limit int) ([]ProcessRSS, error) {
	res := c.runner()(ctx, PathPS, "-eo", "pid,user,rss,pmem,comm", "--sort=-rss", "--no-headers")
	if res.Failed() {
		return nil, fmt.Errorf("ps failed: %s", res.ErrorText())
	}
	return ParseTopProcesses(res.Stdout, limit), nil
}

func (c CommandSystem) PacmanInstalled(ctx context.Context) ([]PacmanPackage, error) {
	res := c.runner()(ctx, PathPacman, "-Q")
	if res.Failed() {
		return nil, fmt.Errorf("pacman -Q failed: %s", res.ErrorText())
	}
	return ParsePacmanInstalled(res.Stdout), nil
}

func (c CommandSystem) PacmanInfo(ctx context.Context, pkg string) (map[string]string, error) {
	res := c.runner()(ctx, PathPacman, "-Qi", pkg)
	if res.Failed() && res.ExitCode != 1 {
		return nil, fmt.Errorf("pacman -Qi failed: %s", res.ErrorText())
	}
	return ParsePacmanInfo(res.Stdout), nil
}

func (c CommandSystem) PacmanSearch(ctx context.Context, query string) ([]PacmanPackage, error) {
	res := c.runner()(ctx, PathPacman, "-Qs", query)
	if res.Failed() && res.ExitCode != 1 {
		return nil, fmt.Errorf("pacman -Qs failed: %s", res.ErrorText())
	}
	return ParsePacmanSearch(res.Stdout), nil
}

func (c CommandSystem) PacmanUpgrades(ctx context.Context) ([]PacmanUpgrade, error) {
	res := c.runner()(ctx, PathPacman, "-Qu")
	if res.Failed() && res.ExitCode != 1 {
		return nil, fmt.Errorf("pacman -Qu failed: %s", res.ErrorText())
	}
	return ParsePacmanUpgrades(res.Stdout), nil
}
