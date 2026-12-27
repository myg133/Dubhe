package main

import (
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"agentos/core/app"
	"agentos/core/config"
)

func main() {
	cfgPath := flag.String("config", "", "path to core config JSON")
	flag.Parse()
	if *cfgPath == "" {
		log.Fatal("usage: agentd -config <core.json>")
	}
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	a, err := app.New(cfg, app.Options{})
	if err != nil {
		log.Fatalf("start core: %v", err)
	}
	log.Printf("[agentd] core started: core_id=%s grpc=%s control=%s temporal=%s cold_start=%v",
		cfg.CoreID, a.GRPCAddr(), a.ControlAddr(), cfg.Temporal.Address, a.Gateway.IsColdStart())

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh
	log.Printf("[agentd] shutting down")
	a.Stop()
}
