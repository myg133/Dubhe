package ir

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func startHelperTreeWithChild(t *testing.T, pidFile string) (*os.Process, string, int) {
	t.Helper()
	t.Setenv("GO_WANT_HELPER_PROCESS", "1")
	t.Setenv("HELPER_PIDFILE", pidFile)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=TestHelperProcess", "--", "--message", "spawn")
	cmd.Env = os.Environ()
	if err := applyProcessGroup(cmd); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait() }()
	identity := processIdentity(cmd.Process)
	if identity == "" {
		_ = cmd.Process.Kill()
		t.Fatal("helper root identity missing")
	}
	childPid := waitForPidFile(t, pidFile)
	return cmd.Process, identity, childPid
}

func TestKillProcessTreeRejectsUnverifiedIdentity(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	proc, identity, childPid := startHelperTreeWithChild(t, pidFile)
	t.Cleanup(func() {
		_ = killProcessTree(proc, identity)
		time.Sleep(100 * time.Millisecond)
		testKillProcess(proc.Pid)
		testKillProcess(childPid)
	})
	if err := killProcessTree(proc, "1"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if !testProcessAlive(proc.Pid) || !testProcessAlive(childPid) {
		t.Fatalf("stale identity must not kill root/child: root=%v child=%v", testProcessAlive(proc.Pid), testProcessAlive(childPid))
	}
	if err := killProcessTree(proc, ""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if !testProcessAlive(proc.Pid) || !testProcessAlive(childPid) {
		t.Fatalf("empty identity must not kill root/child: root=%v child=%v", testProcessAlive(proc.Pid), testProcessAlive(childPid))
	}
	if err := killProcessTree(proc, identity); err != nil {
		t.Fatal(err)
	}
	waitProcessDead(t, proc.Pid)
	waitProcessDead(t, childPid)
}

func TestVerifyProcGroupRejectsPidReuseAndBadMembers(t *testing.T) {
	self := os.Getpid()
	selfStat, ok := readProcStat(self)
	if !ok {
		t.Fatal("read self stat")
	}
	root := 4242
	if root == self || root == selfStat.pgrp || root == selfStat.sid {
		root = 4243
	}
	reused := []procStat{
		{pid: root, ppid: 1, pgrp: root, sid: root, start: "9000"},
		{pid: 777, ppid: root, pgrp: root, sid: root, start: "9100"},
	}
	if got := procGroupMembers(root, "555", reused); len(got) != 0 {
		t.Fatalf("reused root must not select members: %+v", got)
	}
	if verdict := verifyProcGroup(root, "555", reused); verdict.kill || len(verdict.members) != 0 {
		t.Fatalf("reused root must not allow group kill: %+v", verdict)
	}
	if got := procGroupMembers(root, "", reused); len(got) != 0 {
		t.Fatalf("empty identity must not select members: %+v", got)
	}
	alive := []procStat{
		{pid: root, ppid: 1, pgrp: root, sid: root, start: "9000"},
		{pid: 777, ppid: root, pgrp: root, sid: root, start: "9100"},
		{pid: 778, ppid: root, pgrp: root, sid: root, start: "8000"},
		{pid: 779, ppid: root, pgrp: root, sid: 9000, start: "9200"},
		{pid: 780, ppid: root, pgrp: 9000, sid: root, start: "9200"},
	}
	verdict := verifyProcGroup(root, "9000", alive)
	if verdict.kill || verdict.skipped != 3 || len(verdict.members) != 1 || verdict.members[0].pid != 777 {
		t.Fatalf("unverified members must forbid group kill: %+v", verdict)
	}
	notLeader := []procStat{{pid: root, ppid: 1, pgrp: 9000, sid: root, start: "9000"}}
	if verdict := verifyProcGroup(root, "9000", notLeader); verdict.kill || len(verdict.members) != 0 {
		t.Fatalf("non-leader root must not allow group kill: %+v", verdict)
	}
	orphan := []procStat{{pid: 777, ppid: 1, pgrp: root, sid: root, start: "9100"}}
	if verdict := verifyProcGroup(root, "9000", orphan); !verdict.kill || len(verdict.members) != 1 || verdict.members[0].pid != 777 {
		t.Fatalf("verified orphan group must remain killable: %+v", verdict)
	}
	orphanUnverified := []procStat{
		{pid: 777, ppid: 1, pgrp: root, sid: root, start: "9100"},
		{pid: 778, ppid: 1, pgrp: root, sid: 8000, start: "9200"},
	}
	if verdict := verifyProcGroup(root, "9000", orphanUnverified); verdict.kill || verdict.skipped != 1 || len(verdict.members) != 1 || verdict.members[0].pid != 777 {
		t.Fatalf("orphan group with unverified member must not allow group kill: %+v", verdict)
	}
}
