package bridge

import (
	"encoding/json"
	"strings"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

const (
	idemStateInProgress = "in_progress"
	idemStateDone       = "done"
)

func idemKeyOf(key string) string { return "bridge:idem:" + key }

func delegOutKeyOf(key string) string { return "bridge:deleg_out:" + key }

func (b *Bridge) getIdemRecord(key string) (*bridgeIdemRecord, bool) {
	raw, ok := b.kvGet(idemKeyOf(key))
	if !ok || strings.TrimSpace(raw) == "" {
		return nil, false
	}
	var rec bridgeIdemRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return nil, false
	}
	return &rec, true
}

func (b *Bridge) saveIdemRecord(rec *bridgeIdemRecord) error {
	return b.kvPutJSON(idemKeyOf(rec.IdempotencyKey), rec)
}

func (b *Bridge) getOutRecord(key string) (*delegOutRecord, bool) {
	raw, ok := b.kvGet(delegOutKeyOf(key))
	if !ok || strings.TrimSpace(raw) == "" {
		return nil, false
	}
	var rec delegOutRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return nil, false
	}
	return &rec, true
}

func (b *Bridge) saveOutRecord(rec *delegOutRecord) error {
	return b.kvPutJSON(delegOutKeyOf(rec.IdempotencyKey), rec)
}

func (b *Bridge) replayReceipt(stored *pb.Receipt) *pb.Receipt {
	cp := proto.Clone(stored).(*pb.Receipt)
	cp.IdempotentReplay = true
	cp.TouchpointId = b.bc.TouchpointID
	_ = sign.SignReceipt(b.keyPair(), cp)
	return cp
}

func (b *Bridge) sendApprovalRequest(cmd *pb.Command, tool *pb.ToolContract, argsDigest, idem string) {
	nowMs := b.nowMs()
	req := &pb.ApprovalRequest{
		ApprovalId: "apr-" + uuid.NewString()[:12], CommandId: cmd.CommandId, TaskId: cmd.TaskId,
		RunId: cmd.RunId, StepId: cmd.StepId, ToolName: cmd.ToolName,
		RequestSummary: "跨核任务委托需要审批：" + tool.Name + "（发起核审批后经星桥送达目标核，由目标核本地治理与审批执行）",
		Risk:           tool.SideEffect.String(), ArgsDigest: argsDigest, IdempotencyKey: idem,
		ExpiresAtMs: nowMs + 600_000, RequestedAtMs: nowMs,
	}
	_ = b.gw.PublishBuiltinMessage(b.bc.TouchpointID, &pb.TouchpointMessage{ProtocolVersion: "tp.v1", Body: &pb.TouchpointMessage_ApprovalRequest{ApprovalRequest: req}})
}
