package main

import (
	"flag"
	"log"
	"net/http"
	"os"

	"agentos/armops/mcpserver"
	"agentos/shared/obs"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:18086", "listen address")
	flag.Parse()
	obs.Configure(obs.Config{
		ServiceName:      "agentos-mcp-armops",
		OTLPEndpoint:     os.Getenv("AGENTOS_OBSERVABILITY_OTLP_ENDPOINT"),
		ExportIntervalMs: 500,
		LogFile:          os.Getenv("AGENTOS_OBSERVABILITY_LOG_FILE"),
		TraceSampleRate:  1,
	}, "mcp-server")
	srv := mcpserver.New(nil, nil)
	httpSrv := &http.Server{Addr: *addr, Handler: srv.Handler()}
	log.Printf("[agentos-mcp-armops] listening on http://%s/mcp", *addr)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("agentos-mcp-armops: %v", err)
	}
}
