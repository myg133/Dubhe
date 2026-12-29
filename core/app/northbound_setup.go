package app

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agentos/core/callback"
	"agentos/core/config"
	"agentos/core/hub"
	"agentos/core/notify"
	"agentos/core/orchestration"
	"agentos/core/registry"
	"agentos/northbound"
	"agentos/northbound/adapters/a2a"
	"agentos/northbound/adapters/console"
	"agentos/northbound/adapters/im"
	"agentos/northbound/adapters/onboarding"
	"agentos/northbound/adapters/web"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func buildRegistry(cfg *config.Config) (*registry.Registry, error) {
	if strings.EqualFold(strings.TrimSpace(cfg.Registry.Driver), "redis") {
		addr := strings.TrimSpace(os.Getenv(cfg.Registry.Redis.AddrEnv))
		if addr == "" {
			return nil, fmt.Errorf("registry: redis driver requires env %s", cfg.Registry.Redis.AddrEnv)
		}
		password := ""
		if cfg.Registry.Redis.PasswordEnv != "" {
			password = os.Getenv(cfg.Registry.Redis.PasswordEnv)
		}
		return registry.NewRedis(addr, password, cfg.Registry.Redis.DB, cfg.Registry.Redis.Prefix, time.Duration(cfg.Registry.Redis.LeaseTTLMs)*time.Millisecond)
	}
	return registry.New(), nil
}

func (a *App) buildNotifyAndCallback(cfg *config.Config) (*notify.Service, *callback.Service, error) {
	var notifier *notify.Service
	if cfg.Approvals.Notify.Enabled {
		n, err := buildNotifier(cfg, a.imOutbound)
		if err != nil {
			return nil, nil, err
		}
		notifier = n
	}
	cbSvc, err := callback.New(callback.Options{
		Cfg: cfg.Security.CallbackPush, CoreID: cfg.CoreID, Store: a.Store, Audit: a.Audit,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("callback push: %w", err)
	}
	return notifier, cbSvc, nil
}

func wireCallbackTaskBuilder(cbSvc *callback.Service, hs *hub.Service, adapter *a2a.Adapter) {
	cbSvc.SetTaskBuilder(func(ctx context.Context, ident hub.Identity, taskID, contextID string) (map[string]any, bool) {
		task, herr := hs.QueryTask(ctx, ident, taskID)
		if herr != nil {
			return nil, false
		}
		return adapter.BuildTask(task, contextID), true
	})
}

func buildNotifier(cfg *config.Config, sender im.Outbound) (*notify.Service, error) {
	n := cfg.Approvals.Notify
	if !n.Enabled {
		return nil, nil
	}
	webhookURL := strings.TrimSpace(n.WebhookURL)
	secret := ""
	if webhookURL != "" {
		envName := strings.TrimSpace(n.WebhookSecretEnv)
		if envName == "" {
			envName = "AGENTOS_NOTIFY_WEBHOOK_SECRET"
		}
		secret = strings.TrimSpace(os.Getenv(envName))
		if secret == "" {
			return nil, fmt.Errorf("notify: webhook requires secret env %s", envName)
		}
	}
	opts := notify.Options{
		WebhookURL: webhookURL, WebhookSecret: secret, IMTargets: append([]string(nil), n.IMTargets...),
		MaxAttempts: n.MaxAttempts, BackoffMs: n.BackoffMs, TimeoutMs: n.TimeoutMs,
	}
	if sender != nil {
		opts.IMSender = sender
	}
	return notify.New(opts), nil
}

func (a *App) startNorthbound() error {
	cfg := a.Cfg
	lis, err := net.Listen("tcp", cfg.NorthboundListen)
	if err != nil {
		return fmt.Errorf("northbound listen %s: %w", cfg.NorthboundListen, err)
	}
	scheme := "http"
	withTLS := cfg.NorthboundTLSCertFile != "" && cfg.NorthboundTLSKeyFile != ""
	if withTLS {
		cert, cerr := tls.LoadX509KeyPair(cfg.NorthboundTLSCertFile, cfg.NorthboundTLSKeyFile)
		if cerr != nil {
			_ = lis.Close()
			return fmt.Errorf("northbound load tls certificate: %w", cerr)
		}
		lis = tls.NewListener(lis, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}})
		scheme = "https"
	}
	a.northAddr = lis.Addr().String()
	baseURL := cfg.NorthboundBaseURL
	if baseURL == "" {
		baseURL = scheme + "://" + a.northAddr
	}
	notifier, cbSvc, nerr := a.buildNotifyAndCallback(cfg)
	if nerr != nil {
		_ = lis.Close()
		return nerr
	}
	if notifier != nil {
		a.northStop = append(a.northStop, notifier.Close)
	}
	deps := hub.Deps{
		Cfg: cfg, Gov: a.Gov, State: a.State, Audit: a.Audit, Store: a.Store,
		Reg: a.Registry, Funnel: a.Funnel, Starter: a.Starter,
		HasOrchestrator: a.Orchestrator != nil,
		CancelTask:      a.RequestCancel,
		SignalApproval: func(ctx context.Context, taskID string, sig orchestration.ApprovalSignal) error {
			if a.Orchestrator == nil {
				return fmt.Errorf("orchestrator unavailable")
			}
			return a.Orchestrator.SignalApproval(ctx, taskID, sig)
		},
		SignalInput: a.SignalInput,
		SignalTakeover: func(ctx context.Context, taskID string, sig orchestration.TakeoverSignal) error {
			if a.Orchestrator == nil {
				return nil
			}
			return a.Orchestrator.SignalTakeover(ctx, taskID, sig)
		},
		NotifyEstop: func(ctx context.Context, scope, target, reason string) int {
			if a.Orchestrator == nil {
				return 0
			}
			return a.Orchestrator.NotifyEstop(ctx, scope, target, reason)
		},
		SendCommand: func(ctx context.Context, cmd *pb.Command) (*pb.Receipt, error) {
			if a.Gateway == nil {
				return nil, fmt.Errorf("gateway unavailable")
			}
			return a.Gateway.SendCommandAndWaitReceipt(ctx, cmd)
		},
		RuntimeStatus: func() map[string]any {
			if a.Gateway == nil {
				return map[string]any{}
			}
			raw, err := json.Marshal(a.Gateway.Status())
			if err != nil {
				return map[string]any{}
			}
			out := map[string]any{}
			_ = json.Unmarshal(raw, &out)
			return out
		},
		GovernanceStatus: a.GovernanceStatus,
		ResolveUnknown:   a.ResolveUnknown,
		Situation:        a.Situation,
		Memory:           a.Memory,
		TerminalHook:     a.RecordTerminalTask,
		BaseURL:          baseURL,
		Notifier:         notifier,
		BridgeStatus: func() map[string]any {
			if a.Bridge == nil {
				return nil
			}
			return a.Bridge.Status()
		},
	}
	hs := hub.NewService(deps)
	a.Hub = hs
	if a.Bridge != nil {
		a.Bridge.SetSubmitIntent(hs.SubmitIntent)
		a.Bridge.SetCancelTask(a.RequestCancel)
	}
	if notifier != nil && cfg.Approval.RemindBeforeMs > 0 {
		interval := time.Duration(cfg.Approvals.Notify.ReminderIntervalMs) * time.Millisecond
		go hs.ReminderLoop(a.ctx, interval)
	}
	a.northStop = append(a.northStop, cbSvc.Stop)
	srv := northbound.NewServer(northbound.Options{
		Backend: hs, Callback: cbSvc, BaseURL: baseURL, UploadDir: filepath.Join(cfg.DataDir, "hub_uploads"),
	})
	a2aAdapter := a2a.New(srv)
	srv.SetA2A(a2aAdapter)
	wireCallbackTaskBuilder(cbSvc, hs, a2aAdapter)
	if a.Bridge != nil {
		srv.SetBridge(a.Bridge.Handler())
		srv.SetBridgeAdmin(a.Bridge)
	}
	srv.SetTestPage(web.Handler())
	consoleDir := strings.TrimSpace(cfg.ConsoleDir)
	if consoleDir == "" {
		consoleDir = filepath.Join("web", "console")
	}
	srv.SetConsole(console.Handler(consoleDir))
	onboardingDir := strings.TrimSpace(cfg.OnboardingDir)
	if onboardingDir == "" {
		onboardingDir = filepath.Join("docs", "onboarding")
	}
	srv.SetOnboarding(onboarding.Handler(onboardingDir))
	bridge := im.NewBridge(baseURL, a.imOutbound)
	srv.SetIMWebhook(bridge)
	a.northStop = append(a.northStop, bridge.Close)
	a.Northbound = srv
	a.northSrv = &http.Server{Handler: srv}
	go func() {
		if err := a.northSrv.Serve(lis); err != nil && err != http.ErrServerClosed {
		}
	}()
	return nil
}
