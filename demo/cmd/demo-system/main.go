package main

import (
	"flag"
	"log"
	"net/http"

	sys "agentos/demo/system"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:18080", "listen address")
	flag.Parse()
	s := sys.New()
	srv := &http.Server{Addr: *addr, Handler: s.Handler()}
	log.Printf("[demo-system] listening on http://%s", *addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("demo-system: %v", err)
	}
}
