package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"syscall"
	"time"

	"agentos/shared/temporalcli"
)

type manifest struct {
	Namespace        string          `json:"namespace"`
	TaskQueue        string          `json:"task_queue"`
	FrontendPort     int             `json:"frontend_port"`
	UIPort           int             `json:"ui_port"`
	HTTPPort         int             `json:"http_port"`
	MetricsPort      int             `json:"metrics_port"`
	WorkerDeployment string          `json:"worker_deployment"`
	DynamicConfig    map[string]bool `json:"dynamic_config"`
}

func main() {
	if code := run(); code != 0 {
		os.Exit(code)
	}
}

func run() int {
	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "temporal-prod:", err)
		return 1
	}
	manifestPath := flag.String("manifest", filepath.Join("deploy", "temporal", "deployment.json"), "deployment manifest path")
	port := flag.Int("port", 0, "frontend port override")
	uiPort := flag.Int("ui-port", 0, "ui port override")
	httpPort := flag.Int("http-port", 0, "http api port override")
	metricsPort := flag.Int("metrics-port", 0, "metrics port override")
	dbFile := flag.String("db-file", "", "sqlite persistence file")
	smoke := flag.Bool("smoke", false, "start, verify namespace, then exit")
	flag.Parse()
	raw, err := os.ReadFile(*manifestPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "temporal-prod: read manifest:", err)
		return 1
	}
	var mf manifest
	if err := json.Unmarshal(raw, &mf); err != nil {
		fmt.Fprintln(os.Stderr, "temporal-prod: parse manifest:", err)
		return 1
	}
	if mf.FrontendPort == 0 {
		mf.FrontendPort = 7233
	}
	if mf.UIPort == 0 {
		mf.UIPort = mf.FrontendPort + 1000
	}
	if mf.HTTPPort == 0 {
		mf.HTTPPort = mf.FrontendPort + 10
	}
	if mf.MetricsPort == 0 {
		mf.MetricsPort = mf.FrontendPort + 11
	}
	if *port > 0 {
		mf.FrontendPort = *port
	}
	if *uiPort > 0 {
		mf.UIPort = *uiPort
	}
	if *httpPort > 0 {
		mf.HTTPPort = *httpPort
	}
	if *metricsPort > 0 {
		mf.MetricsPort = *metricsPort
	}
	bin, err := temporalcli.Locate(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "temporal-prod:", err)
		return 1
	}
	dbPath := *dbFile
	if dbPath == "" {
		if *smoke {
			dir, derr := os.MkdirTemp(filepath.Join(root, "var"), "temporal-prod-smoke-")
			if derr != nil {
				fmt.Fprintln(os.Stderr, "temporal-prod:", derr)
				return 1
			}
			defer os.RemoveAll(dir)
			dbPath = filepath.Join(dir, "temporal.db")
		} else {
			dbPath = filepath.Join(root, "var", "temporal-prod", "temporal.db")
		}
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "temporal-prod:", err)
		return 1
	}
	args := []string{
		"server", "start-dev", "--headless", "--ip", "127.0.0.1",
		"--port", fmt.Sprint(mf.FrontendPort),
		"--ui-port", fmt.Sprint(mf.UIPort),
		"--http-port", fmt.Sprint(mf.HTTPPort),
		"--metrics-port", fmt.Sprint(mf.MetricsPort),
		"--db-filename", dbPath,
		"--namespace", mf.Namespace,
	}
	keys := make([]string, 0, len(mf.DynamicConfig))
	for k := range mf.DynamicConfig {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "--dynamic-config-value", fmt.Sprintf("%s=%v", k, mf.DynamicConfig[k]))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cmd := exec.CommandContext(ctx, bin, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "temporal-prod: start temporal:", err)
		return 1
	}
	addr := fmt.Sprintf("127.0.0.1:%d", mf.FrontendPort)
	ready := false
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		conn, derr := net.DialTimeout("tcp", addr, 250*time.Millisecond)
		if derr == nil {
			_ = conn.Close()
			ready = true
			break
		}
		select {
		case <-ctx.Done():
			break
		case <-time.After(150 * time.Millisecond):
		}
	}
	if !ready {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
		fmt.Fprintln(os.Stderr, "temporal-prod: temporal not ready at", addr)
		fmt.Fprintln(os.Stderr, out.String())
		return 1
	}
	desc := exec.CommandContext(ctx, bin, "operator", "namespace", "describe", "--namespace", mf.Namespace, "--address", addr)
	descOut, derr := desc.CombinedOutput()
	if derr != nil {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
		fmt.Fprintln(os.Stderr, "temporal-prod: namespace describe failed:", derr, string(descOut))
		return 1
	}
	fmt.Printf("TEMPORAL_PROD_READY namespace=%s task_queue=%s deployment=%s address=%s ui=http://127.0.0.1:%d metrics=http://127.0.0.1:%d\n",
		mf.Namespace, mf.TaskQueue, mf.WorkerDeployment, addr, mf.UIPort, mf.MetricsPort)
	fmt.Print(string(descOut))
	if *smoke {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
		return 0
	}
	<-ctx.Done()
	_ = cmd.Process.Kill()
	_, _ = cmd.Process.Wait()
	return 0
}
