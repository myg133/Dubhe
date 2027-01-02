package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	_ "agentos/builtin/simcloudgroup"
	"agentos/desktop"
	"agentos/shared/obs"
	"agentos/touchpoint"
)

func main() {
	cfgPath := flag.String("config", "", "path to touchpoint config JSON")
	flag.Parse()
	if *cfgPath == "" {
		log.Fatal("usage: touchpointd -config <touchpoint.json>")
	}
	if err := desktop.EnsureLeastPrivilege(); err != nil {
		log.Fatalf("touchpointd: %v", err)
	}
	cfg, err := touchpoint.Load(*cfgPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	tp, err := touchpoint.New(cfg)
	if err != nil {
		log.Fatalf("init touchpoint: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		cancel()
	}()
	log.Printf("[touchpointd] starting touchpoint %s -> core %s (mcp %s)", cfg.TouchpointID, cfg.CoreAddr, cfg.MCPServerURL)
	err = tp.Run(ctx)
	_ = tp.Close()
	obs.Shutdown()
	if err != nil && ctx.Err() == nil {
		log.Fatalf("touchpoint run: %v", err)
	}
}
