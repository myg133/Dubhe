package main

import (
	"flag"
	"log"
	"net/http"
	"os"

	"agentos/demo/mcpserver"
	"agentos/shared/obs"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:18081", "listen address")
	demoURL := flag.String("demo-url", "http://127.0.0.1:18080", "demo system base URL")
	flag.Parse()
	obs.Configure(obs.Config{
		ServiceName:      "agentos-mcp-server",
		OTLPEndpoint:     os.Getenv("AGENTOS_OBSERVABILITY_OTLP_ENDPOINT"),
		ExportIntervalMs: 500,
		LogFile:          os.Getenv("AGENTOS_OBSERVABILITY_LOG_FILE"),
		TraceSampleRate:  1,
	}, "mcp-server")
	srv := mcpserver.New(*demoURL)
	httpSrv := &http.Server{Addr: *addr, Handler: srv.Handler()}
	log.Printf("[mcp-server] listening on http://%s/mcp -> %s", *addr, *demoURL)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("mcp-server: %v", err)
	}
}
