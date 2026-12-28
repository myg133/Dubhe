package main

import (
	"flag"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"agentos/core/app"
	"agentos/core/config"
)

func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	if runtime.GOOS == "windows" {
		out, err := exec.Command("tasklist", "/FI", "PID eq "+strconv.Itoa(pid), "/FO", "CSV", "/NH").Output()
		if err != nil {
			return false
		}
		return strings.Contains(string(out), strconv.Itoa(pid))
	}
	_, err := os.Stat("/proc/" + strconv.Itoa(pid))
	return err == nil
}

func stripRelayArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-restart-relay-parent" || a == "--restart-relay-parent" {
			i++
			continue
		}
		if strings.HasPrefix(a, "-restart-relay-parent=") || strings.HasPrefix(a, "--restart-relay-parent=") {
			continue
		}
		out = append(out, a)
	}
	return out
}

func runRelay(parentPID int) {
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if !pidAlive(parentPID) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	exe, err := os.Executable()
	if err != nil {
		log.Printf("[agentd-relay] executable unavailable: %v", err)
		return
	}
	args := stripRelayArgs(os.Args[1:])
	cmd := exec.Command(exe, args...)
	if cwd, cerr := os.Getwd(); cerr == nil {
		cmd.Dir = cwd
	}
	cmd.Env = os.Environ()
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = nil
	if err := cmd.Start(); err != nil {
		log.Printf("[agentd-relay] respawn failed: %v", err)
		return
	}
	_ = cmd.Process.Release()
}

func main() {
	relayParent := flag.Int("restart-relay-parent", 0, "internal restart relay parent pid")
	cfgPath := flag.String("config", "", "path to core config JSON")
	flag.Parse()
	if *relayParent > 0 {
		runRelay(*relayParent)
		return
	}
	if *cfgPath == "" {
		log.Fatal("usage: agentd -config <core.json>")
	}
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	a, err := app.New(cfg, app.Options{ConfigPath: *cfgPath})
	if err != nil {
		log.Fatalf("start core: %v", err)
	}
	log.Printf("[agentd] core started: core_id=%s grpc=%s control=%s temporal=%s cold_start=%v",
		cfg.CoreID, a.GRPCAddr(), a.ControlAddr(), cfg.Temporal.Address, a.Gateway.IsColdStart())

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	select {
	case sig := <-sigCh:
		log.Printf("[agentd] shutting down: signal=%v", sig)
	case <-a.RestartSignaled():
		log.Printf("[agentd] shutting down for controlled self-restart")
	}
	a.Stop()
}
