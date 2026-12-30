package touchpoint

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"

	"agentos/desktop"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type desktopTerritory interface {
	Precheck(tool string, rawArgs map[string]any) error
}

type desktopGate struct {
	cfg          desktop.Config
	svc          *desktop.Service
	territory    desktopTerritory
	limiter      *desktop.RateLimiter
	audit        *desktop.AuditLog
	touchpointID string
	shadow       map[string]ShadowConfig
	now          func() time.Time
}

func newDesktopGate(cfg *Config, now func() time.Time) (*desktopGate, error) {
	dcfg, err := cfg.Desktop.Normalize()
	if err != nil {
		return nil, err
	}
	if !dcfg.Enabled {
		return nil, nil
	}
	if now == nil {
		now = time.Now
	}
	svc, err := desktop.NewService(dcfg, desktop.Options{Now: now})
	if err != nil {
		return nil, err
	}
	g := newDesktopGateWithTerritory(dcfg, svc, cfg.TouchpointID, cfg.Skills.Shadow, now, desktop.NewAuditLog(dcfg.AuditFile))
	g.svc = svc
	return g, nil
}

func newDesktopGateWithTerritory(dcfg desktop.Config, territory desktopTerritory, touchpointID string, shadow map[string]ShadowConfig, now func() time.Time, audit *desktop.AuditLog) *desktopGate {
	if now == nil {
		now = time.Now
	}
	return &desktopGate{
		cfg: dcfg, territory: territory, limiter: desktop.NewRateLimiter(dcfg.LocalRateLimit.PerMinute),
		audit: audit, touchpointID: touchpointID, shadow: shadow, now: now,
	}
}

func (g *desktopGate) service() *desktop.Service {
	if g == nil {
		return nil
	}
	return g.svc
}

func (g *desktopGate) Handles(toolName string) bool {
	if g == nil {
		return false
	}
	return strings.HasPrefix(toolName, "desktop.")
}

func (g *desktopGate) Check(cmd *pb.Command, tool *pb.ToolContract, argsDigest string) (string, bool) {
	if g == nil {
		return "", true
	}
	if desktop.EstopLatched(g.cfg.DesktopEstop.LatchFile) {
		return g.deny(cmd, tool.Name, desktop.ReasonLocalEstop, argsDigest, nil)
	}
	if tool.SideEffect != pb.ToolContract_READ_ONLY && !desktop.ShadowAllowsWrite(g.shadowStage(skillIDFromRef(cmd.SkillRef))) {
		return g.deny(cmd, tool.Name, desktop.ReasonShadowModeReadOnly, argsDigest, nil)
	}
	args, err := decodeArgsMap(cmd.Params)
	if err != nil {
		return g.deny(cmd, tool.Name, desktop.ReasonInvalidParams, argsDigest, nil)
	}
	if !g.limiter.Allow(g.now()) {
		return g.deny(cmd, tool.Name, desktop.ReasonLocalRateLimited, argsDigest, map[string]any{"window_id": windowIDArg(args)})
	}
	if g.territory != nil {
		if perr := g.territory.Precheck(tool.Name, args); perr != nil {
			return g.deny(cmd, tool.Name, desktop.ReasonCode(perr), argsDigest, map[string]any{"window_id": windowIDArg(args)})
		}
	}
	if err := g.record(cmd, tool.Name, "allowed", "precheck_passed", "", argsDigest, map[string]any{"window_id": windowIDArg(args)}); err != nil {
		return desktop.ReasonLocalAuditFailed, false
	}
	return "", true
}

func (g *desktopGate) deny(cmd *pb.Command, toolName, reason, argsDigest string, extra map[string]any) (string, bool) {
	_ = g.record(cmd, toolName, "denied", "denied", reason, argsDigest, extra)
	return reason, false
}

func (g *desktopGate) record(cmd *pb.Command, toolName, decision, outcome, reason, argsDigest string, extra map[string]any) error {
	if g.audit == nil {
		return nil
	}
	rec := map[string]any{
		"component": "touchpointd", "touchpoint_id": g.touchpointID, "tool": toolName,
		"decision": decision, "outcome": outcome, "reason": reason, "args_digest": argsDigest,
		"task_id": cmd.TaskId, "run_id": cmd.RunId, "step_id": cmd.StepId, "idempotency_key": cmd.IdempotencyKey,
		"skill_ref": cmd.SkillRef, "ts_ms": g.now().UnixMilli(),
	}
	for k, v := range extra {
		if s, ok := v.(string); ok && s == "" {
			continue
		}
		if v != nil {
			rec[k] = v
		}
	}
	return g.audit.Append(rec)
}

func (g *desktopGate) shadowStage(skillID string) string {
	if g.shadow == nil || skillID == "" {
		return ""
	}
	return g.shadow[skillID].Stage
}

func skillIDFromRef(ref string) string {
	s := strings.TrimSpace(ref)
	if s == "" {
		return ""
	}
	if i := strings.Index(s, "#"); i >= 0 {
		s = s[:i]
	}
	if i := strings.Index(s, "@"); i >= 0 {
		s = s[:i]
	}
	if i := strings.LastIndex(s, "/"); i >= 0 {
		s = s[i+1:]
	}
	return s
}

func decodeArgsMap(params []byte) (map[string]any, error) {
	if len(bytes.TrimSpace(params)) == 0 {
		return map[string]any{}, nil
	}
	var args map[string]any
	if err := json.Unmarshal(params, &args); err != nil {
		return nil, err
	}
	if args == nil {
		args = map[string]any{}
	}
	return args, nil
}

func windowIDArg(args map[string]any) string {
	if s, ok := args["window_id"].(string); ok {
		return s
	}
	return ""
}
