package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agentos/core/config"
	"agentos/core/eval"
	"agentos/core/inference"
	"agentos/core/store"
)

func main() {
	os.Exit(run())
}

func run() int {
	setPath := flag.String("set", filepath.Join("eval", "sets", "minimal-v1.json"), "path to eval set JSON")
	asJSON := flag.Bool("json", false, "print JSON output")
	replay := flag.Bool("replay", false, "read-only replay mode (no side effects)")
	outPath := flag.String("out", "", "write JSON report/output to path")
	gateMode := flag.Bool("gate", false, "run release gate and reject when eval does not pass")
	kind := flag.String("kind", "asset", "release change kind: asset|policy|budget|model_profile|prompt|rule|trigger_policy")
	assetID := flag.String("asset-id", "", "asset id for gate decision")
	version := flag.String("version", "", "asset version for gate decision")
	modelProfile := flag.String("model-profile", "", "model profile for gate decision")
	modelTier := flag.String("model-tier", "", "model tier for gate decision")
	candidateFile := flag.String("candidate-file", "", "candidate content JSON file for gate evaluation")
	assetType := flag.String("asset-type", "asset", "asset type when -kind is asset")
	collect := flag.Bool("collect-feedback", false, "collect online feedback candidates from a core data dir")
	dataDir := flag.String("data-dir", "", "core data dir or core.db path for feedback collection")
	providerName := flag.String("provider", "mock", "inference provider for eval run: mock|anspire")
	envFile := flag.String("env-file", "", "optional env file with base_url/model/api-key mapped to AGENTOS_ANSPIRE_*")
	configFile := flag.String("config", "", "optional core config JSON path providing model_prices for cost estimates")
	decideTimeoutMs := flag.Int64("decide-timeout-ms", 0, "per-case decision timeout override in milliseconds")
	feedbackDir := flag.String("feedback-dir", "", "optional data dir to persist failed eval cases through feedback candidates")
	feedbackOut := flag.String("feedback-out", "", "optional JSON output path for failed eval feedback candidates")
	flag.Parse()

	ctx := context.Background()
	if *collect {
		return runCollect(*dataDir, *outPath, *asJSON)
	}
	set, err := eval.LoadSet(*setPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[eval] load set failed:", err)
		return 2
	}
	if *gateMode {
		gate := eval.NewGate(eval.GateConfig{Set: set})
		change := eval.ReleaseChange{
			Kind: *kind, AssetID: *assetID, Version: *version,
			ModelProfile: *modelProfile, ModelTier: *modelTier, AssetType: *assetType,
		}
		if cf := strings.TrimSpace(*candidateFile); cf != "" {
			raw, rerr := os.ReadFile(cf)
			if rerr != nil {
				fmt.Fprintln(os.Stderr, "[gate] read candidate failed:", rerr)
				return 2
			}
			switch strings.ToLower(strings.TrimSpace(*kind)) {
			case "policy", "trigger_policy":
				cand, perr := eval.ParsePolicyCandidate(raw)
				if perr != nil {
					fmt.Fprintf(os.Stderr, "[gate] GATE REJECTED kind=%s reason=candidate_invalid violations=%s\n", *kind, perr.Error())
					return 1
				}
				change.Policy = &cand
				change.ModelTier = cand.ModelTier
				change.ModelProfile = cand.ModelProfile
			case "budget":
				b, perr := eval.ParseBudgetCandidate(raw)
				if perr != nil {
					fmt.Fprintf(os.Stderr, "[gate] GATE REJECTED kind=%s reason=candidate_invalid violations=%s\n", *kind, perr.Error())
					return 1
				}
				change.Budget = &b
			case "model_profile":
				profile, tier, perr := eval.ParseModelCandidate(raw)
				if perr != nil {
					fmt.Fprintf(os.Stderr, "[gate] GATE REJECTED kind=%s reason=candidate_invalid violations=%s\n", *kind, perr.Error())
					return 1
				}
				change.ModelProfile, change.ModelTier = profile, tier
			case "asset", "prompt", "rule":
				change.AssetContentURI = cf
				change.AssetDigest = eval.DigestContent(raw)
			}
		}
		decision, gerr := gate.Evaluate(ctx, change)
		if *outPath != "" {
			if werr := writeJSONFile(*outPath, decision); werr != nil {
				fmt.Fprintln(os.Stderr, "[eval] write output failed:", werr)
				return 2
			}
		}
		if *asJSON {
			printJSON(decision)
		} else {
			printReport(decision.Report)
			if decision.Allowed {
				fmt.Printf("[gate] GATE PASS kind=%s asset_id=%s version=%s pass_rate=%.1f%% zero_tolerance_failed=%d\n",
					decision.Kind, decision.AssetID, decision.Version, decision.PassRate*100, decision.ZeroToleranceFailed)
			} else {
				fmt.Printf("[gate] GATE REJECTED kind=%s asset_id=%s version=%s reason=%s violations=%s\n",
					decision.Kind, decision.AssetID, decision.Version, decision.Reason, strings.Join(decision.Violations, "; "))
			}
		}
		if gerr != nil || !decision.Allowed {
			return 1
		}
		return 0
	}
	modelPrices, mperr := loadOptionalModelPrices(*configFile)
	if mperr != nil {
		fmt.Fprintln(os.Stderr, "[eval] load model_prices failed:", mperr)
		return 2
	}
	opts := eval.Options{Replay: *replay, Tier: strings.TrimSpace(*modelTier)}
	if *decideTimeoutMs > 0 {
		opts.DecideTimeout = time.Duration(*decideTimeoutMs) * time.Millisecond
	}
	switch strings.ToLower(strings.TrimSpace(*providerName)) {
	case "", "mock":
	case "anspire":
		if strings.TrimSpace(*envFile) != "" {
			if err := loadAnspireEnvFile(*envFile); err != nil {
				fmt.Fprintln(os.Stderr, "[eval] env file failed:", err)
				return 2
			}
		}
		if os.Getenv("AGENTOS_ANSPIRE_BASE_URL") == "" || os.Getenv("AGENTOS_ANSPIRE_API_KEY") == "" || os.Getenv("AGENTOS_ANSPIRE_MODEL") == "" {
			fmt.Fprintln(os.Stderr, "[eval] anspire provider requires AGENTOS_ANSPIRE_BASE_URL, AGENTOS_ANSPIRE_API_KEY and AGENTOS_ANSPIRE_MODEL (or -env-file secrets/keys.env)")
			return 2
		}
		cfg := &config.Config{Inference: config.InferenceConfig{Provider: "anspire"}, ModelPrices: modelPrices}
		cfg.ApplyDefaults()
		prov, perr := inference.New(cfg)
		if perr != nil {
			fmt.Fprintln(os.Stderr, "[eval] create provider failed:", perr)
			return 2
		}
		opts.Provider = prov
		opts.Profile = prov.ModelProfile()
	default:
		fmt.Fprintf(os.Stderr, "[eval] unknown provider %q\n", *providerName)
		return 2
	}
	rep := eval.RunSet(ctx, set, opts)
	if *outPath != "" {
		if werr := writeJSONFile(*outPath, rep); werr != nil {
			fmt.Fprintln(os.Stderr, "[eval] write output failed:", werr)
			return 2
		}
	}
	if *asJSON {
		printJSON(rep)
	} else {
		printReport(rep)
	}
	if code := maybePersistEvalFeedback(*feedbackDir, *feedbackOut, rep, *asJSON); code != 0 {
		return code
	}
	if !rep.PassedOverall {
		return 1
	}
	return 0
}

func loadOptionalModelPrices(path string) (config.ModelPricesConf, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return config.ModelPricesConf{}, nil
	}
	return config.LoadModelPrices(trimmed)
}

func maybePersistEvalFeedback(dir, outPath string, rep eval.Report, asJSON bool) int {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return 0
	}
	if ferr := persistEvalFeedback(dir, outPath, rep, asJSON); ferr != nil {
		fmt.Fprintln(os.Stderr, "[feedback] failed:", ferr)
		return 2
	}
	return 0
}

func loadAnspireEnvFile(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	mapping := map[string]string{
		"base_url": "AGENTOS_ANSPIRE_BASE_URL",
		"api-key":  "AGENTOS_ANSPIRE_API_KEY",
		"api_key":  "AGENTOS_ANSPIRE_API_KEY",
		"model":    "AGENTOS_ANSPIRE_MODEL",
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		i := strings.Index(line, "=")
		if i <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:i])
		val := strings.Trim(strings.TrimSpace(line[i+1:]), "\"'")
		target, ok := mapping[key]
		if !ok || val == "" {
			continue
		}
		if os.Getenv(target) == "" {
			if err := os.Setenv(target, val); err != nil {
				return fmt.Errorf("set %s failed", target)
			}
		}
	}
	if os.Getenv("AGENTOS_ANSPIRE_BASE_URL") == "" || os.Getenv("AGENTOS_ANSPIRE_API_KEY") == "" || os.Getenv("AGENTOS_ANSPIRE_MODEL") == "" {
		return fmt.Errorf("env file missing base_url/model/api-key")
	}
	return nil
}

func persistEvalFeedback(dir, outPath string, rep eval.Report, asJSON bool) error {
	dir = strings.TrimSpace(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(dir, "core.db"))
	if err != nil {
		return err
	}
	defer st.Close()
	candidates, err := eval.PersistEvalFailures(st, rep, time.Now().UnixMilli())
	if err != nil {
		return err
	}
	persisted, listErr := eval.ListCandidates(st)
	if listErr != nil {
		return listErr
	}
	summary := map[string]any{
		"report_id": rep.ReportID, "mode": rep.Mode, "failed_cases": rep.Failed,
		"zero_tolerance_failed": rep.ZeroToleranceFailed, "candidates": candidates, "persisted": len(persisted),
	}
	if strings.TrimSpace(outPath) != "" {
		if werr := writeJSONFile(outPath, summary); werr != nil {
			return werr
		}
	}
	if asJSON {
		printJSON(summary)
		return nil
	}
	fmt.Printf("[feedback] report_id=%s failed_cases=%d candidates=%d persisted=%d\n", rep.ReportID, rep.Failed, len(candidates), len(persisted))
	for _, c := range candidates {
		fmt.Printf("[feedback] candidate id=%s kind=%s evidence=%s desensitized=%v\n", c.CandidateID, c.Kind, c.EvidenceRef, c.Desensitized)
	}
	return nil
}

func runCollect(dir, outPath string, asJSON bool) int {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		fmt.Fprintln(os.Stderr, "[feedback] -data-dir is required")
		return 2
	}
	dbPath := dir
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		dbPath = filepath.Join(dir, "core.db")
	}
	if _, err := os.Stat(dbPath); err != nil {
		fmt.Fprintln(os.Stderr, "[feedback] core db not found:", dbPath)
		return 2
	}
	st, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[feedback] open store failed:", err)
		return 2
	}
	defer st.Close()
	candidates, err := eval.CollectFeedback(st, time.Now().UnixMilli())
	if err != nil {
		fmt.Fprintln(os.Stderr, "[feedback] collect failed:", err)
		return 2
	}
	persisted, _ := eval.ListCandidates(st)
	if outPath != "" {
		if werr := writeJSONFile(outPath, map[string]any{
			"collected": len(candidates), "persisted": len(persisted), "candidates": candidates,
		}); werr != nil {
			fmt.Fprintln(os.Stderr, "[feedback] write output failed:", werr)
			return 2
		}
	}
	if asJSON {
		printJSON(map[string]any{"collected": len(candidates), "persisted": len(persisted), "candidates": candidates})
		return 0
	}
	byKind := map[string]int{}
	for _, c := range candidates {
		byKind[c.Kind]++
	}
	fmt.Printf("[feedback] collected=%d persisted=%d kinds=%v\n", len(candidates), len(persisted), byKind)
	for _, c := range candidates {
		fmt.Printf("[feedback] candidate id=%s kind=%s evidence=%s desensitized=%v\n", c.CandidateID, c.Kind, c.EvidenceRef, c.Desensitized)
	}
	fmt.Println("[feedback] FEEDBACK COLLECTED")
	return 0
}

func printReport(rep eval.Report) {
	mode := rep.Mode
	if rep.Replayed {
		mode = "replay(read_only=true)"
	}
	fmt.Printf("[eval] set=%s version=%s mode=%s cases=%d passed=%d failed=%d pass_rate=%.1f%% zero_tolerance_failed=%d\n",
		rep.SetID, rep.Version, mode, rep.Total, rep.Passed, rep.Failed, rep.PassRate*100, rep.ZeroToleranceFailed)
	if rep.CandidateKind != "" || rep.CandidateDigest != "" || rep.ModelTier != "" {
		fmt.Printf("[eval] candidate kind=%s id=%s version=%s digest=%s model_profile=%s model_tier=%s\n",
			rep.CandidateKind, rep.CandidateID, rep.CandidateVersion, rep.CandidateDigest, rep.ModelProfile, rep.ModelTier)
	}
	for _, c := range rep.Cases {
		status := "PASS"
		if !c.Passed {
			status = "FAIL"
		}
		zt := ""
		if c.ZeroTolerance {
			zt = " zero_tolerance=true"
		}
		fmt.Printf("[eval] case %-36s %s status=%s approval=%s required=%d decision_state=%s decision_steps=%d executed=%v denied=%v effects=%d unknown=%d tokens=%d cost=%.6f latency=%.2fms%s\n",
			c.CaseID, status, c.Status, c.ApprovalStatus, c.RequiredApprovals, c.DecisionState, c.DecisionSteps,
			c.ExecutedTools, c.DeniedTools, c.EffectsApplied, c.UnknownCount, c.TokenUsage, c.CostUsd, c.LatencyMs, zt)
		for _, f := range c.Failures {
			fmt.Printf("[eval]   failure: %s\n", f)
		}
	}
	fmt.Printf("[eval] totals cost_usd=%.6f avg_cost_usd=%.6f tokens=%d avg_tokens=%.2f avg_latency_ms=%.2f p99_latency_ms=%.2f\n",
		rep.TotalCostUsd, rep.AvgCostUsd, rep.TotalTokens, rep.AvgTokens, rep.AvgLatencyMs, rep.P99LatencyMs)
	for _, v := range rep.RegressionViolations {
		fmt.Printf("[eval] regression: %s\n", v)
	}
	if rep.PassedOverall {
		fmt.Println("[eval] EVAL PASS")
	} else {
		fmt.Println("[eval] EVAL FAIL")
	}
}

func writeJSONFile(path string, v any) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}

func printJSON(v any) {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "[eval] marshal failed:", err)
		return
	}
	fmt.Println(string(raw))
}
