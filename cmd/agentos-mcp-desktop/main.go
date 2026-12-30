package main

import (
	"flag"
	"log"
	"net/http"
	"os"
	"time"

	"agentos/desktop"
	"agentos/desktop/mcpserver"
	"agentos/shared/obs"
)

func main() {
	cfgPath := flag.String("config", "", "path to touchpoint config JSON containing desktop section")
	addr := flag.String("addr", "127.0.0.1:18087", "listen address")
	flag.Parse()
	if *cfgPath == "" {
		log.Fatal("usage: agentos-mcp-desktop -config <touchpoint.json> [-addr 127.0.0.1:18087]")
	}
	if err := desktop.EnsureLeastPrivilege(); err != nil {
		log.Fatalf("agentos-mcp-desktop: %v", err)
	}
	cfg, err := desktop.LoadFromTouchpointFile(*cfgPath)
	if err != nil {
		log.Fatalf("agentos-mcp-desktop: load desktop config: %v", err)
	}
	audit := desktop.NewAuditLog(cfg.AuditFile)
	svc, err := desktop.NewService(cfg, desktop.Options{
		Audit: audit,
		Now:   time.Now,
	})
	if err != nil {
		log.Fatalf("agentos-mcp-desktop: init desktop service: %v", err)
	}
	obs.Configure(obs.Config{
		ServiceName:      "agentos-mcp-desktop",
		OTLPEndpoint:     os.Getenv("AGENTOS_OBSERVABILITY_OTLP_ENDPOINT"),
		ExportIntervalMs: 500,
		LogFile:          os.Getenv("AGENTOS_OBSERVABILITY_LOG_FILE"),
		TraceSampleRate:  1,
	}, "mcp-server")
	srv := mcpserver.New(svc)
	httpSrv := &http.Server{Addr: *addr, Handler: srv.Handler()}
	log.Printf("[agentos-mcp-desktop] listening on http://%s/mcp allowed_processes=%d screenshot_policy=%s", *addr, len(cfg.AllowedProcesses), cfg.Screenshot.OutsidePolicy)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("agentos-mcp-desktop: %v", err)
	}
}
