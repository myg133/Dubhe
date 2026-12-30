package hub

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/funnel"
	"agentos/core/governance"
	"agentos/core/memory"
	"agentos/core/orchestration"
	"agentos/core/registry"
	"agentos/core/situation"
	"agentos/core/store"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type Deps struct {
	Cfg              *config.Config
	Gov              *governance.Governance
	State            *orchestration.StateStore
	Audit            *audit.Logger
	Store            *store.Store
	Reg              *registry.Registry
	Funnel           *funnel.Evaluator
	Starter          funnel.TaskStarter
	HasOrchestrator  bool
	CancelTask       func(ctx context.Context, taskID, actor, reason string) (string, error)
	SignalApproval   func(ctx context.Context, taskID string, sig orchestration.ApprovalSignal) error
	SignalInput      func(ctx context.Context, taskID, text, actor string) error
	SignalTakeover   func(ctx context.Context, taskID string, sig orchestration.TakeoverSignal) error
	NotifyEstop      func(ctx context.Context, scope, target, reason string) int
	SendCommand      func(ctx context.Context, cmd *pb.Command) (*pb.Receipt, error)
	RuntimeStatus    func() map[string]any
	GovernanceStatus func() map[string]any
	ResolveUnknown   func(ctx context.Context, in orchestration.ResolveUnknownInput) (*orchestration.UnknownRecord, error)
	Now              func() time.Time
	Situation        *situation.Service
	Memory           *memory.Service
	TerminalHook     func(task *orchestration.TaskState)
	BaseURL          string
	Notifier         ApprovalNotifier
	BridgeStatus     func() map[string]any
}

type Service struct {
	d Deps

	feedMu     sync.Mutex
	feedReady  bool
	feedSeq    int64
	events     []Event
	taskHashes map[string]string
	apprHashes map[string]string
	funnelSnap map[string]int64
	auditSeq   uint64
	situation  map[string]string
	pollHashes map[string]string
	sitRev     uint64
}

func NewService(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	s := &Service{
		d:          d,
		taskHashes: map[string]string{},
		apprHashes: map[string]string{},
		funnelSnap: map[string]int64{},
		situation:  map[string]string{},
		pollHashes: map[string]string{},
	}
	if s.d.Notifier != nil && s.d.Gov != nil {
		s.d.Gov.SetApprovalCreatedHook(s.onApprovalCreated)
	}
	return s
}

func (s *Service) nowMs() int64 { return s.d.Now().UnixMilli() }

func (s *Service) auditRecord(ident Identity, rec audit.Record) {
	if s.d.Audit == nil {
		return
	}
	if rec.DeptID == "" {
		rec.DeptID = ident.DeptID
	}
	if rec.RequesterID == "" {
		rec.RequesterID = ident.Subject
	}
	if rec.Principal == nil {
		rec.Principal = &audit.Principal{UserID: ident.Subject, ClientID: ident.ClientID, AgentID: "northbound"}
	}
	if rec.TokenID == "" {
		rec.TokenID = ident.JTI
	}
	if len(rec.ActChain) == 0 {
		rec.ActChain = append([]string(nil), ident.ActChain...)
	}
	if rec.CorrelationID == "" {
		rec.CorrelationID = ident.CorrelationID
	}
	if rec.OriginTaskRef == nil && ident.OriginTaskRef != nil {
		rec.OriginTaskRef = ident.OriginTaskRef
	}
	_, _ = s.d.Audit.Append(rec)
}

var _ = uuid.NewString
