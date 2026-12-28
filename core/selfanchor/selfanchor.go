package selfanchor

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	"agentos/core/audit"
	"agentos/core/certmonitor"
	"agentos/core/config"
	"agentos/core/gateway"
	"agentos/core/governance"
	"agentos/core/store"
	"agentos/shared/obs"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

const (
	ProtocolVersion = "tp.v1"
	CoreActor       = "agentos-core"
	SkillReadID     = "self-ops"
	SkillRestartID  = "self-ops-restart"
	SkillVersion    = "1.0.0"
	ToolStatus      = "selfops.status"
	ToolProcesses   = "selfops.processes"
	ToolDisk        = "selfops.disk"
	ToolLogTail     = "selfops.log_tail"
	ToolRestart     = "selfops.restart_runtime"
	RestartTarget   = "agentd"
)

type RestartRequest struct {
	Target        string `json:"target"`
	BootIDBefore  string `json:"boot_id_before"`
	RequestedAtMs int64  `json:"requested_at_ms"`
}

type RestartPrimitive interface {
	Available() (bool, string)
	Trigger(ctx context.Context, req RestartRequest) error
}

type Options struct {
	Cfg        *config.Config
	Store      *store.Store
	Audit      *audit.Logger
	Gateway    *gateway.Gateway
	Gov        *governance.Governance
	CertReport func() certmonitor.Report
	Restart    RestartPrimitive
	Shutdown   func()
	Now        func() time.Time
	ConfigPath string
}

type skillDef struct {
	Summary *pb.SkillSummary
	Doc     *pb.SkillDocument
}

type Anchor struct {
	cfg     *config.Config
	sa      config.SelfAnchorConfig
	kp      *sign.KeyPair
	corePub ed25519.PublicKey
	st      *store.Store
	au      *audit.Logger
	gw      *gateway.Gateway
	gov     *governance.Governance
	nowFn   func() time.Time

	certReport   func() certmonitor.Report
	restart      RestartPrimitive
	shutdownFn   func()
	processProbe func(name string) (bool, int)
	diskFreeFn   func(path string) (uint64, uint64, error)
	probeAddrFn  func(network, address string, timeout time.Duration) error

	bootID      string
	startedAtMs int64
	pid         int
	connID      string
	manifest    *pb.CapabilityManifest
	tools       map[string]*pb.ToolContract
	skills      map[string]*skillDef
	skillsByID  map[string]map[string]*skillDef

	mu           sync.Mutex
	stateMu      sync.Mutex
	idemMu       sync.Mutex
	inflight     map[string]string
	pepDecisions map[string]*pb.ApprovalCredential
	lastAckedSeq int64
	ctx          context.Context
	cancel       context.CancelFunc
	stopOnce     sync.Once
	wg           sync.WaitGroup
	restartTimes []int64
	lastLog      map[string]logSample
	logStates    map[string]*entityState
	diskMu       sync.Mutex
	diskAt       int64
	diskCache    map[string]any
}

type logSample struct {
	Size   int64
	AtMs   int64
	Exists bool
}

type entityState struct {
	State           string `json:"state"`
	LastEmitMs      int64  `json:"last_emit_ms"`
	Failures        int    `json:"failures"`
	ExceededWindows int    `json:"exceeded_windows"`
	LastSize        int64  `json:"last_size"`
	LastSampleMs    int64  `json:"last_sample_ms"`
	Detail          string `json:"detail,omitempty"`
}

func New(opts Options) (*Anchor, error) {
	if opts.Cfg == nil || opts.Store == nil || opts.Audit == nil || opts.Gateway == nil || opts.Gov == nil {
		return nil, fmt.Errorf("selfanchor: required dependencies missing")
	}
	if !opts.Cfg.SelfAnchor.Enabled {
		return nil, fmt.Errorf("selfanchor: disabled")
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	kp, err := sign.LoadOrCreateKeyPair(filepath.Join(opts.Cfg.DataDir, "self_anchor.key"))
	if err != nil {
		return nil, fmt.Errorf("selfanchor: load key: %w", err)
	}
	a := &Anchor{
		cfg: opts.Cfg, sa: opts.Cfg.SelfAnchor, kp: kp, corePub: opts.Gov.KeyPair().Public,
		st: opts.Store, au: opts.Audit, gw: opts.Gateway, gov: opts.Gov, nowFn: nowFn,
		certReport: opts.CertReport, restart: opts.Restart, shutdownFn: opts.Shutdown,
		processProbe: defaultProcessProbe, diskFreeFn: defaultDiskFree, probeAddrFn: defaultProbe,
		inflight: map[string]string{}, pepDecisions: map[string]*pb.ApprovalCredential{},
		lastLog: map[string]logSample{}, logStates: map[string]*entityState{},
		bootID: "boot-" + uuid.NewString(), pid: os.Getpid(), startedAtMs: nowFn().UnixMilli(),
	}
	if a.restart == nil {
		a.restart = &ProcessRestartPrimitive{ConfigPath: opts.ConfigPath}
	}
	a.tools = a.buildTools()
	a.buildSkills()
	return a, nil
}

func (a *Anchor) Config() config.SelfAnchorConfig { return a.sa }
func (a *Anchor) TouchpointID() string            { return a.sa.TouchpointID }
func (a *Anchor) BootID() string                  { return a.bootID }
func (a *Anchor) Manifest() *pb.CapabilityManifest {
	return a.manifest
}
func (a *Anchor) Tools() map[string]*pb.ToolContract {
	out := make(map[string]*pb.ToolContract, len(a.tools))
	for k, v := range a.tools {
		out[k] = v
	}
	return out
}
func (a *Anchor) Skills() []string {
	out := make([]string, 0, len(a.skills))
	for id := range a.skills {
		out = append(out, id)
	}
	return out
}

func (a *Anchor) buildTools() map[string]*pb.ToolContract {
	ro := []string{"selfops.read"}
	wr := []string{"selfops.restart"}
	return map[string]*pb.ToolContract{
		ToolStatus: {
			Name: ToolStatus, Description: "只读查看 Agent OS 自身运行时状态、启动信息、组件健康摘要与自锚事件源状态",
			InputSchema:  `{"type":"object","properties":{},"additionalProperties":false}`,
			OutputSchema: `{"type":"object"}`, SideEffect: pb.ToolContract_READ_ONLY, Permissions: ro,
			Sensitivity: "S1", Idempotent: true, Rollback: "none", McpServer: "selfops", McpToolName: ToolStatus,
			ToolVersion: "1.0.0", Tags: []string{"self", "runtime", "read"},
		},
		ToolProcesses: {
			Name: ToolProcesses, Description: "只读列出配置的 Agent OS 运行时进程（名称、角色、存活、进程号）",
			InputSchema:  `{"type":"object","properties":{},"additionalProperties":false}`,
			OutputSchema: `{"type":"object"}`, SideEffect: pb.ToolContract_READ_ONLY, Permissions: ro,
			Sensitivity: "S1", Idempotent: true, Rollback: "none", McpServer: "selfops", McpToolName: ToolProcesses,
			ToolVersion: "1.0.0", Tags: []string{"self", "process", "read"},
		},
		ToolDisk: {
			Name: ToolDisk, Description: "只读查看承载数据目录的卷水位、var/ 与日志目录占用、存储库文件大小",
			InputSchema:  `{"type":"object","properties":{},"additionalProperties":false}`,
			OutputSchema: `{"type":"object"}`, SideEffect: pb.ToolContract_READ_ONLY, Permissions: ro,
			Sensitivity: "S1", Idempotent: true, Rollback: "none", McpServer: "selfops", McpToolName: ToolDisk,
			ToolVersion: "1.0.0", Tags: []string{"self", "disk", "read"},
		},
		ToolLogTail: {
			Name: ToolLogTail, Description: "只读读取白名单日志文件的尾部有限行，拒绝任意路径与符号链接",
			InputSchema:  `{"type":"object","properties":{"name":{"type":"string"},"lines":{"type":"integer","minimum":1,"maximum":200},"max_bytes":{"type":"integer","minimum":1,"maximum":65536}},"required":["name"],"additionalProperties":false}`,
			OutputSchema: `{"type":"object"}`, SideEffect: pb.ToolContract_READ_ONLY, Permissions: ro,
			Sensitivity: "S2", Idempotent: true, Rollback: "none", McpServer: "selfops", McpToolName: ToolLogTail,
			ToolVersion: "1.0.0", Tags: []string{"self", "log", "read"},
		},
		ToolRestart: {
			Name: ToolRestart, Description: "受控自重启 agentd：写前落盘幂等记录，重启后启动恢复补全签名回执，仅平台固定目标",
			InputSchema:  `{"type":"object","properties":{"target":{"type":"string","enum":["agentd"]},"reason":{"type":"string","maxLength":200}},"required":["target"],"additionalProperties":false}`,
			OutputSchema: `{"type":"object"}`, SideEffect: pb.ToolContract_REVERSIBLE_WRITE, Permissions: wr,
			Sensitivity: "S1", Idempotent: true,
			Rollback:  "可逆写：重启短暂中断星核运行时，在途任务由 Temporal 恢复，未闭环步骤按 MS-02 对账；失败或不明时转人工判定，不自动二次重启",
			McpServer: "selfops", McpToolName: ToolRestart, ToolVersion: "1.0.0",
			Tags: []string{"self", "runtime", "restart", "write"},
		},
	}
}

func (a *Anchor) buildManifest() *pb.CapabilityManifest {
	toolList := make([]*pb.ToolContract, 0, len(a.tools))
	for _, name := range []string{ToolLogTail, ToolProcesses, ToolRestart, ToolStatus, ToolDisk} {
		toolList = append(toolList, a.tools[name])
	}
	events := []*pb.EventSource{
		{Source: "self-process", SchemaId: "self.process.unavailable", SchemaVersion: "1", Description: "Agent OS 运行时进程存活状态迁移（unavailable/recovered）", PriorityDefault: "HIGH", SensitivityDefault: "S1", EstimatedEventsPerMin: 1, LocalProcessing: "builtin self-anchor process poller"},
		{Source: "self-port", SchemaId: "self.port.unhealthy", SchemaVersion: "1", Description: "自身南向/北向端口探活状态迁移（unhealthy/recovered）", PriorityDefault: "HIGH", SensitivityDefault: "S1", EstimatedEventsPerMin: 1, LocalProcessing: "builtin self-anchor tcp/tls probe"},
		{Source: "self-disk", SchemaId: "self.disk.watermark", SchemaVersion: "1", Description: "承载 var/ 数据目录卷水位状态迁移（warn/critical/recovered）", PriorityDefault: "NORMAL", SensitivityDefault: "S1", EstimatedEventsPerMin: 1, LocalProcessing: "builtin self-anchor filesystem stat"},
		{Source: "self-log", SchemaId: "self.log.growth_anomaly", SchemaVersion: "1", Description: "配置日志文件大小增长率异常与恢复（仅 stat 不读正文）", PriorityDefault: "NORMAL", SensitivityDefault: "S1", EstimatedEventsPerMin: 1, LocalProcessing: "builtin self-anchor log file stat diff"},
		{Source: "self-cert", SchemaId: "self.cert.expiring", SchemaVersion: "1", Description: "复用 security.cert_monitor 结果桥接证书到期/异常/恢复", PriorityDefault: "HIGH", SensitivityDefault: "S1", EstimatedEventsPerMin: 1, LocalProcessing: "builtin self-anchor certificate bridge"},
		{Source: "self-store", SchemaId: "self.store.pressure", SchemaVersion: "1", Description: "存储库可达性、大小与增长状态迁移（pressure/unavailable/recovered）", PriorityDefault: "HIGH", SensitivityDefault: "S1", EstimatedEventsPerMin: 1, LocalProcessing: "builtin self-anchor store readonly statistics"},
	}
	skills := make([]*pb.SkillIndex, 0, len(a.skills))
	for _, id := range []string{SkillReadID, SkillRestartID} {
		def := a.skills[id]
		if def == nil {
			continue
		}
		skills = append(skills, &pb.SkillIndex{
			SkillId: def.Summary.SkillId, Name: skillDisplayName(def.Summary.SkillId), Version: def.Summary.Version,
			Purpose: def.Summary.Summary, System: def.Summary.System, Permissions: def.Summary.Permissions,
			Sensitivity: def.Summary.Sensitivity, BoundMcpServer: def.Summary.BoundMcpServer,
			BoundTools: def.Summary.BoundTools, Digest: def.Summary.Digest,
			Category: "self-operations", Tags: []string{"self", "runtime"}, Triggers: def.Summary.Triggers,
		})
	}
	return &pb.CapabilityManifest{
		TouchpointId: a.sa.TouchpointID, OwnerDept: a.sa.OwnerDept, Scope: a.sa.Scope,
		ProtocolVersion: ProtocolVersion, Description: "Agent OS built-in self anchor (runtime footprint only)",
		Tools: toolList, Skills: skills, Events: events,
		Connection:    &pb.ConnectionInfo{Transport: "builtin-inproc", Endpoint: "core://self-anchor", Sla: "builtin", EstimatedEventsPerMin: 6},
		GeneratedAtMs: a.nowFn().UnixMilli(),
	}
}

func (a *Anchor) Start(ctx context.Context) error {
	a.ctx, a.cancel = context.WithCancel(ctx)
	m := a.buildManifest()
	if err := sign.PrepareManifest(a.kp, m); err != nil {
		return fmt.Errorf("selfanchor: sign manifest: %w", err)
	}
	a.manifest = m
	connID, err := a.gw.AttachBuiltin(gateway.BuiltinSpec{
		TouchpointID: a.sa.TouchpointID, OwnerDept: a.sa.OwnerDept, Scope: a.sa.Scope,
		PublicKey: a.kp.Public, Manifest: m,
	}, a)
	if err != nil {
		return fmt.Errorf("selfanchor: attach builtin: %w", err)
	}
	a.connID = connID
	if err := a.recoverPending(); err != nil {
		return fmt.Errorf("selfanchor: recover pending: %w", err)
	}
	obs.Default().Log("info", "core.selfanchor", "self_anchor_started", map[string]any{
		"touchpoint_id": a.sa.TouchpointID, "boot_id": a.bootID, "tools": len(a.tools), "skills": len(a.skills),
	})
	a.wg.Add(1)
	go func() { defer a.wg.Done(); a.runSources() }()
	return nil
}

func (a *Anchor) Stop() {
	a.stopOnce.Do(func() {
		if a.cancel != nil {
			a.cancel()
		}
		a.wg.Wait()
	})
}

func (a *Anchor) HandleCoreMessage(msg *pb.CoreMessage) {
	if msg == nil {
		return
	}
	switch b := msg.Body.(type) {
	case *pb.CoreMessage_Command:
		if b.Command != nil {
			a.handleCommand(b.Command)
		}
	case *pb.CoreMessage_DescribeSkill:
		if b.DescribeSkill != nil {
			a.handleDescribeSkill(b.DescribeSkill)
		}
	case *pb.CoreMessage_FetchSkill:
		if b.FetchSkill != nil {
			a.handleFetchSkill(b.FetchSkill)
		}
	case *pb.CoreMessage_ApprovalDecision:
		if b.ApprovalDecision != nil && b.ApprovalDecision.ApprovalId != "" && b.ApprovalDecision.Approval != nil {
			a.mu.Lock()
			a.pepDecisions[b.ApprovalDecision.ApprovalId] = b.ApprovalDecision.Approval
			a.mu.Unlock()
		}
	default:
	}
}

func (a *Anchor) handleDescribeSkill(req *pb.DescribeSkill) {
	id := req.GetSkillId()
	ver := req.GetVersion()
	def := a.lookupSkill(id, ver)
	var out *pb.SkillSummary
	if def == nil {
		out = &pb.SkillSummary{RequestId: req.GetRequestId(), SkillId: id, Version: ver, Found: false, Error: "skill not found"}
	} else {
		cp := proto.Clone(def.Summary).(*pb.SkillSummary)
		cp.RequestId = req.GetRequestId()
		cp.Found = true
		out = cp
	}
	if err := sign.SignSkillSummary(a.kp, out); err == nil {
		_ = a.gw.PublishBuiltinMessage(a.sa.TouchpointID, &pb.TouchpointMessage{ProtocolVersion: ProtocolVersion, Body: &pb.TouchpointMessage_SkillSummary{SkillSummary: out}})
	}
}

func (a *Anchor) handleFetchSkill(req *pb.FetchSkill) {
	id := req.GetSkillId()
	ver := req.GetVersion()
	def := a.lookupSkill(id, ver)
	var out *pb.SkillDocument
	if def == nil {
		out = &pb.SkillDocument{RequestId: req.GetRequestId(), SkillId: id, Version: ver, Found: false, Error: "skill not found"}
	} else if req.GetExpectedDigest() != "" && req.GetExpectedDigest() != def.Doc.Digest {
		out = &pb.SkillDocument{RequestId: req.GetRequestId(), SkillId: id, Version: ver, Found: false, Error: "digest mismatch"}
	} else {
		cp := proto.Clone(def.Doc).(*pb.SkillDocument)
		cp.RequestId = req.GetRequestId()
		cp.Found = true
		out = cp
	}
	if err := sign.SignSkillDocument(a.kp, out); err == nil {
		_ = a.gw.PublishBuiltinMessage(a.sa.TouchpointID, &pb.TouchpointMessage{ProtocolVersion: ProtocolVersion, Body: &pb.TouchpointMessage_SkillDocument{SkillDocument: out}})
	}
}

func skillDisplayName(id string) string {
	switch id {
	case SkillReadID:
		return "Agent OS 自身运行时只读巡检"
	case SkillRestartID:
		return "Agent OS 自身运行时受控自重启"
	default:
		return id
	}
}

func (a *Anchor) lookupSkill(id, version string) *skillDef {
	vers := a.skillsByID[id]
	if len(vers) == 0 {
		return nil
	}
	if version != "" {
		return vers[version]
	}
	if d := vers[SkillVersion]; d != nil {
		return d
	}
	for _, d := range vers {
		return d
	}
	return nil
}

func (a *Anchor) handleCommand(cmd *pb.Command) {
	if cmd == nil {
		return
	}
	a.mu.Lock()
	if cmd.CommandSeq > a.lastAckedSeq {
		a.lastAckedSeq = cmd.CommandSeq
	}
	seq := a.lastAckedSeq
	a.mu.Unlock()
	_ = a.gw.PublishBuiltinMessage(a.sa.TouchpointID, &pb.TouchpointMessage{ProtocolVersion: ProtocolVersion, Body: &pb.TouchpointMessage_Ack{Ack: &pb.Ack{
		AckedCommandSeq: seq, AckedCommandIds: []string{cmd.CommandId}, TimestampMs: a.nowFn().UnixMilli(),
	}}})
	var receipt *pb.Receipt
	switch cmd.Action {
	case "tool_call", "read", "write":
		receipt = a.pepExecute(cmd)
	case "reconcile":
		receipt = a.handleReconcile(cmd)
	case "cancel":
		receipt = a.handleCancel(cmd)
	default:
		receipt = a.rejectReceipt(cmd, "command", "denied", "failed", "unsupported_action")
	}
	if receipt != nil {
		_ = a.gw.DeliverBuiltinReceipt(a.sa.TouchpointID, receipt)
	}
}

func (a *Anchor) rejectReceipt(cmd *pb.Command, kind, decision, outcome, reason string) *pb.Receipt {
	r := &pb.Receipt{
		ReceiptId: "rcpt-" + uuid.NewString()[:12], CommandId: cmd.CommandId, TaskId: cmd.TaskId,
		RunId: cmd.RunId, StepId: cmd.StepId, IdempotencyKey: cmd.IdempotencyKey, Decision: decision,
		Outcome: outcome, Reason: reason, PolicyVersion: "pep.self.v1", Kind: kind,
		ToolName: cmd.ToolName, StartedAtMs: a.nowFn().UnixMilli(), TraceId: cmd.TraceId,
		TouchpointId: a.sa.TouchpointID,
	}
	r.FinishedAtMs = a.nowFn().UnixMilli()
	_ = sign.SignReceipt(a.kp, r)
	return r
}

func (a *Anchor) audit(decision, detail string) {
	_, _ = a.au.Append(audit.Record{
		EventType: audit.TypeAdmin, RequesterID: "system:self-anchor", Principal: &audit.Principal{AgentID: "self-anchor"},
		TouchpointID: a.sa.TouchpointID, Decision: decision, Detail: detail,
	})
}

func (a *Anchor) kvGet(key string) (string, bool) {
	var out string
	found := false
	_ = a.st.View(func(tx *store.Tx) error {
		if v := tx.Bucket([]byte(store.BKv)).Get([]byte(key)); v != nil {
			out = string(v)
			found = true
		}
		return nil
	})
	return out, found
}

func (a *Anchor) kvPut(key, val string) error {
	return a.st.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BKv)).Put([]byte(key), []byte(val))
	})
}

func (a *Anchor) currentState(source string) map[string]*entityState {
	out := map[string]*entityState{}
	if raw, ok := a.kvGet("self_anchor:state:" + source); ok && strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	if out == nil {
		out = map[string]*entityState{}
	}
	return out
}

func (a *Anchor) saveState(source string, st map[string]*entityState) {
	raw, err := json.Marshal(st)
	if err == nil {
		_ = a.kvPut("self_anchor:state:"+source, string(raw))
	}
}

func (a *Anchor) nextCursor(source string) int64 {
	key := "self_anchor:cursor:" + source
	raw, _ := a.kvGet(key)
	var cur int64
	if raw != "" {
		_, _ = fmt.Sscanf(raw, "%d", &cur)
	}
	cur++
	_ = a.kvPut(key, fmt.Sprintf("%d", cur))
	return cur
}

func (a *Anchor) emitEvent(source, eventType, entityID, priority, sensitivity, stateTag string, payload map[string]any) {
	nowMs := a.nowFn().UnixMilli()
	if _, ok := payload["type"]; !ok {
		payload["type"] = eventType
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		raw = []byte("{}")
	}
	prio := pb.Event_NORMAL
	switch strings.ToUpper(strings.TrimSpace(priority)) {
	case "LOW":
		prio = pb.Event_LOW
	case "HIGH":
		prio = pb.Event_HIGH
	case "CRITICAL":
		prio = pb.Event_CRITICAL
	}
	cursor := a.nextCursor(source)
	bucket := nowMs / a.sa.ReemitIntervalMs
	dedup := sign.DigestBytes([]byte(fmt.Sprintf("%s|%s|%s|%s|%d", source, entityID, eventType, stateTag, bucket)))
	ev := &pb.Event{
		EventId: "evt-" + uuid.NewString()[:12], TouchpointId: a.sa.TouchpointID, Source: source,
		SchemaId: eventType, SchemaVersion: "1", Cursor: cursor, DedupKey: dedup,
		Priority: prio, Sensitivity: sensitivity, OccurredAtMs: nowMs, Payload: raw,
		TraceId: obs.NewTraceID(), EntityId: entityID, EventType: eventType,
	}
	if err := a.gw.PublishBuiltinEvent(a.sa.TouchpointID, ev); err != nil {
		_ = a.kvPut("self_anchor:pending:"+source+":"+fmt.Sprintf("%d", cursor), string(raw))
	}
}

func (a *Anchor) shouldEmit(entityID string, st map[string]*entityState, abnormal string, level string, nowMs int64) bool {
	cur := st[entityID]
	changed := cur == nil || cur.State != abnormal || cur.Detail != level
	if changed {
		if st[entityID] == nil {
			st[entityID] = &entityState{}
		}
		st[entityID].State = abnormal
		st[entityID].Detail = level
		st[entityID].LastEmitMs = nowMs
		return true
	}
	if abnormal != "" && a.sa.ReemitIntervalMs > 0 && nowMs-cur.LastEmitMs >= a.sa.ReemitIntervalMs {
		cur.LastEmitMs = nowMs
		return true
	}
	return false
}

func (a *Anchor) restartRateCount(nowMs int64) []int64 {
	a.mu.Lock()
	times := append([]int64(nil), a.restartTimes...)
	a.mu.Unlock()
	cut := nowMs - 3600_000
	out := times[:0]
	for _, t := range times {
		if t > cut {
			out = append(out, t)
		}
	}
	return out
}

func (a *Anchor) addRestartTime(nowMs int64) {
	a.mu.Lock()
	cut := nowMs - 3600_000
	out := make([]int64, 0, len(a.restartTimes)+1)
	for _, t := range a.restartTimes {
		if t > cut {
			out = append(out, t)
		}
	}
	out = append(out, nowMs)
	a.restartTimes = out
	a.mu.Unlock()
}
