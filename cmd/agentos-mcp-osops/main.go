package main

import (
	"flag"
	"log"
	"net/http"
	"os"

	"agentos/osops/mcpserver"
	"agentos/shared/obs"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:18081", "listen address")
	readOnly := flag.Bool("readonly", false, "expose read-only tools only (shadow phase)")
	flag.Parse()
	obs.Configure(obs.Config{
		ServiceName:      "agentos-mcp-osops",
		OTLPEndpoint:     os.Getenv("AGENTOS_OBSERVABILITY_OTLP_ENDPOINT"),
		ExportIntervalMs: 500,
		LogFile:          os.Getenv("AGENTOS_OBSERVABILITY_LOG_FILE"),
		TraceSampleRate:  1,
	}, "mcp-server")
	srv := mcpserver.New(nil)
	if *readOnly {
		srv = mcpserver.NewReadOnly(nil)
	}
	httpSrv := &http.Server{Addr: *addr, Handler: srv.Handler()}
	log.Printf("[agentos-mcp-osops] listening on http://%s/mcp", *addr)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("agentos-mcp-osops: %v", err)
	}
}
