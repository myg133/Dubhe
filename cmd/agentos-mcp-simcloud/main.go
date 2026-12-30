package main

import (
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"agentos/shared/obs"
	"agentos/simcloud"
	"agentos/simcloud/mcpserver"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:18083", "listen address")
	statePath := flag.String("state", "", "path to simcloud state JSON file (empty = in-memory)")
	flag.Parse()
	obs.Configure(obs.Config{
		ServiceName:      "agentos-mcp-simcloud",
		OTLPEndpoint:     os.Getenv("AGENTOS_OBSERVABILITY_OTLP_ENDPOINT"),
		ExportIntervalMs: 500,
		LogFile:          os.Getenv("AGENTOS_OBSERVABILITY_LOG_FILE"),
		TraceSampleRate:  1,
	}, "mcp-server")
	cloud, err := simcloud.New(*statePath)
	if err != nil {
		log.Fatalf("init simcloud: %v", err)
	}
	srv := mcpserver.New(cloud)
	httpSrv := &http.Server{Addr: *addr, Handler: srv.Handler()}
	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
		<-sigCh
		_ = httpSrv.Close()
	}()
	log.Printf("[agentos-mcp-simcloud] listening on http://%s/mcp backend=%s state=%s", *addr, cloud.Backend(), cloud.StatePath())
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("agentos-mcp-simcloud: %v", err)
	}
	obs.Shutdown()
}
