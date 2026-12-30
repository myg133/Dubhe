package osops

import "testing"

func TestParseServiceUnits(t *testing.T) {
	out := ParseServiceUnits("sshd.service loaded active running OpenSSH Daemon\ncups.service loaded inactive dead CUPS Scheduler\nnoise line\nbad unit loaded active running X\n")
	if len(out) != 2 {
		t.Fatalf("expected 2 service units, got %d: %+v", len(out), out)
	}
	if out[0].Unit != "sshd.service" || out[0].ActiveState != "active" || out[0].Description != "OpenSSH Daemon" {
		t.Fatalf("first unit mismatch: %+v", out[0])
	}
	if out[1].Unit != "cups.service" || out[1].SubState != "dead" {
		t.Fatalf("second unit mismatch: %+v", out[1])
	}
}

func TestParsePacmanOutputs(t *testing.T) {
	installed := ParsePacmanInstalled("linux 6.12.1-1\nzlib 1.3-1\nbroken\n")
	if len(installed) != 2 || installed[0].Name != "linux" || installed[1].Version != "1.3-1" {
		t.Fatalf("installed parse mismatch: %+v", installed)
	}
	search := ParsePacmanSearch("local/zlib 1.3-1\n    Compression library\nlocal/zlib-ng 2.0-1\n    Fork of zlib\nnoise\n")
	if len(search) != 2 || search[1].Name != "zlib-ng" || search[1].Description != "Fork of zlib" {
		t.Fatalf("search parse mismatch: %+v", search)
	}
	info := ParsePacmanInfo("Name            : zlib\nVersion         : 1.3-1\nDescription     : Compression library\nOptional Deps   : none\n    libfoo: ignored continuation\n")
	if len(info) != 3 || info["Name"] != "zlib" || info["Version"] != "1.3-1" || info["Optional Deps"] != "" {
		t.Fatalf("info parse whitelist mismatch: %+v", info)
	}
	upgrades := ParsePacmanUpgrades("zlib 1.3-1 -> 1.3-2\nlinux 6.12.1-1 -> 6.12.2-1\nnoise\n")
	if len(upgrades) != 2 || upgrades[1].Name != "linux" || upgrades[1].Available != "6.12.2-1" {
		t.Fatalf("upgrades parse mismatch: %+v", upgrades)
	}
}

func TestParseTopProcessesAndValidation(t *testing.T) {
	procs := ParseTopProcesses(" 4854 myg133 1463304 18.2 v2rayN\n 5007 root 87588 1.1 xray worker\n\nbad line\n", 10)
	if len(procs) != 2 || procs[0].PID != 4854 || procs[0].RSSKiB != 1463304 || procs[0].MemPct != 18.2 || procs[0].Comm != "v2rayN" {
		t.Fatalf("top processes parse mismatch: %+v", procs)
	}
	if procs[1].Comm != "xray worker" {
		t.Fatalf("comm with spaces mismatch: %+v", procs[1])
	}
	capped := ParseTopProcesses("1 root 10 0.1 a\n2 root 20 0.2 b\n3 root 30 0.3 c\n", 2)
	if len(capped) != 2 {
		t.Fatalf("top limit not applied: %+v", capped)
	}
	if ValidPackageName("--help") || ValidPackageName("-x") || ValidPackageName("a b") || !ValidPackageName("linux-firmware") || !ValidPackageName("gcc-libs") {
		t.Fatal("package name validation mismatch")
	}
	if ValidPackageQuery("-x") || !ValidPackageQuery("zlib") {
		t.Fatal("package query validation mismatch")
	}
	if UsedPct(8028896, 1834244) != 77.2 || PercentOf(1834244, 8028896) != 22.8 || UsedPct(0, 10) != 0 || PercentOf(20, 10) != 100 {
		t.Fatal("percent helpers mismatch")
	}
}
