package bridge

import (
	"crypto/ed25519"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func (b *Bridge) corePub() ed25519.PublicKey {
	if b.gov == nil || b.gov.KeyPair() == nil {
		return nil
	}
	return b.gov.KeyPair().Public
}

func (b *Bridge) HandleCoreMessage(msg *pb.CoreMessage) {
	if msg == nil {
		return
	}
	switch m := msg.Body.(type) {
	case *pb.CoreMessage_Command:
		if m.Command != nil {
			b.handleCommand(m.Command)
		}
	case *pb.CoreMessage_DescribeSkill:
		if m.DescribeSkill != nil {
			b.handleDescribeSkill(m.DescribeSkill)
		}
	case *pb.CoreMessage_FetchSkill:
		if m.FetchSkill != nil {
			b.handleFetchSkill(m.FetchSkill)
		}
	default:
	}
}

func (b *Bridge) handleDescribeSkill(req *pb.DescribeSkill) {
	def := b.lookupSkill(req.GetSkillId(), req.GetVersion())
	var out *pb.SkillSummary
	if def == nil {
		out = &pb.SkillSummary{RequestId: req.GetRequestId(), SkillId: req.GetSkillId(), Version: req.GetVersion(), Found: false, Error: "skill not found"}
	} else {
		cp := proto.Clone(def.Summary).(*pb.SkillSummary)
		cp.RequestId = req.GetRequestId()
		cp.Found = true
		out = cp
	}
	if err := sign.SignSkillSummary(b.keyPair(), out); err == nil {
		_ = b.gw.PublishBuiltinMessage(b.bc.TouchpointID, &pb.TouchpointMessage{ProtocolVersion: "tp.v1", Body: &pb.TouchpointMessage_SkillSummary{SkillSummary: out}})
	}
}

func (b *Bridge) handleFetchSkill(req *pb.FetchSkill) {
	def := b.lookupSkill(req.GetSkillId(), req.GetVersion())
	var out *pb.SkillDocument
	if def == nil {
		out = &pb.SkillDocument{RequestId: req.GetRequestId(), SkillId: req.GetSkillId(), Version: req.GetVersion(), Found: false, Error: "skill not found"}
	} else if req.GetExpectedDigest() != "" && req.GetExpectedDigest() != def.Doc.Digest {
		out = &pb.SkillDocument{RequestId: req.GetRequestId(), SkillId: req.GetSkillId(), Version: req.GetVersion(), Found: false, Error: "digest mismatch"}
	} else {
		cp := proto.Clone(def.Doc).(*pb.SkillDocument)
		cp.RequestId = req.GetRequestId()
		cp.Found = true
		out = cp
	}
	if err := sign.SignSkillDocument(b.keyPair(), out); err == nil {
		_ = b.gw.PublishBuiltinMessage(b.bc.TouchpointID, &pb.TouchpointMessage{ProtocolVersion: "tp.v1", Body: &pb.TouchpointMessage_SkillDocument{SkillDocument: out}})
	}
}

func (b *Bridge) lookupSkill(id, version string) *skillDef {
	if version != "" {
		if d := b.skillsByID[id][version]; d != nil {
			return d
		}
	}
	return b.skills[id]
}

func (b *Bridge) handleCommand(cmd *pb.Command) {
	if cmd == nil {
		return
	}
	_ = b.gw.PublishBuiltinMessage(b.bc.TouchpointID, &pb.TouchpointMessage{
		ProtocolVersion: "tp.v1",
		Body: &pb.TouchpointMessage_Ack{Ack: &pb.Ack{
			AckedCommandSeq: cmd.CommandSeq, AckedCommandIds: []string{cmd.CommandId}, TimestampMs: b.nowMs(),
		}},
	})
	go func() {
		var receipt *pb.Receipt
		switch cmd.Action {
		case "tool_call", "read", "write":
			receipt = b.pepExecute(cmd)
		case "reconcile":
			receipt = b.handleReconcile(cmd)
		case "cancel":
			receipt = b.handleCancel(cmd)
		default:
			receipt = b.rejectReceipt(cmd, "command", "denied", "failed", "unsupported_action")
		}
		if receipt != nil {
			_ = b.gw.DeliverBuiltinReceipt(b.bc.TouchpointID, receipt)
		}
	}()
}

func (b *Bridge) rejectReceipt(cmd *pb.Command, kind, decision, outcome, reason string) *pb.Receipt {
	r := &pb.Receipt{
		ReceiptId: "rcpt-bridge-" + uuid.NewString()[:12], CommandId: cmd.CommandId, TaskId: cmd.TaskId,
		RunId: cmd.RunId, StepId: cmd.StepId, IdempotencyKey: cmd.IdempotencyKey, Decision: decision,
		Outcome: outcome, Reason: reason, PolicyVersion: "bridge.v1", Kind: kind, ToolName: cmd.ToolName,
		StartedAtMs: b.nowMs(), FinishedAtMs: b.nowMs(), TraceId: cmd.TraceId, TouchpointId: b.bc.TouchpointID,
		ArgsDigest: cmd.GetApproval().GetArgsDigest(),
	}
	_ = sign.SignReceipt(b.keyPair(), r)
	return r
}

func (b *Bridge) validateToken(tok *pb.RequesterToken) (string, bool) {
	if tok == nil {
		return "missing requester token", false
	}
	pub := b.corePub()
	if len(pub) != ed25519.PublicKeySize {
		return "core public key not available", false
	}
	if err := sign.VerifyTokenSignature(pub, tok); err != nil {
		return "token signature invalid", false
	}
	nowMs := b.nowMs()
	if tok.Audience != b.bc.TouchpointID {
		return "token audience mismatch", false
	}
	if tok.Act != CoreActor {
		return "token act mismatch", false
	}
	if tok.Sub == "" || tok.DeptId == "" {
		return "token missing sub/dept_id", false
	}
	if tok.ExpiresAtMs <= nowMs {
		return "token expired", false
	}
	if tok.IssuedAtMs > nowMs+5*60_000 {
		return "token issued in the future", false
	}
	return "", true
}

func (b *Bridge) validateApproval(cmd *pb.Command, tool *pb.ToolContract, argsDigest string) (string, bool) {
	cred := cmd.Approval
	if cred == nil {
		return "approval_credential_missing", false
	}
	pub := b.corePub()
	if len(pub) != ed25519.PublicKeySize {
		return "core public key not available", false
	}
	if err := sign.VerifyApprovalCredential(pub, cred); err != nil {
		return "approval_signature_invalid", false
	}
	if cred.ToolName != cmd.ToolName {
		return "approval_tool_mismatch", false
	}
	if cred.ArgsDigest != argsDigest {
		return "approval_args_mismatch", false
	}
	if cred.IdempotencyKey != cmd.IdempotencyKey {
		return "approval_idempotency_mismatch", false
	}
	if cred.TaskId != cmd.TaskId || cred.RunId != cmd.RunId || cred.StepId != cmd.StepId {
		return "approval_binding_mismatch", false
	}
	if cred.ExpiresAtMs <= b.nowMs() {
		return "approval_expired", false
	}
	required := 1
	if tool.SideEffect == pb.ToolContract_IRREVERSIBLE_WRITE {
		required = 2
	}
	distinct := map[string]bool{}
	for _, approver := range cred.Approvers {
		if strings.TrimSpace(approver) != "" {
			distinct[approver] = true
		}
	}
	if len(distinct) < required {
		return "approval_insufficient_approvers", false
	}
	for approver := range distinct {
		if approver == cmd.Requester.GetSub() {
			return "self_approval_forbidden", false
		}
	}
	return "", true
}

func scopeCovers(scope []string, required []string) bool {
	has := func(p string) bool {
		for _, s := range scope {
			if s == p || s == "*" {
				return true
			}
		}
		return false
	}
	if len(required) == 0 {
		return has("*")
	}
	for _, r := range required {
		if !has(r) {
			return false
		}
	}
	return true
}

func sensitivityCovers(max, required string) bool {
	rank := func(v string) (int, bool) {
		s := strings.ToUpper(strings.TrimSpace(v))
		if !strings.HasPrefix(s, "S") {
			return 0, false
		}
		n, err := strconv.Atoi(strings.TrimPrefix(s, "S"))
		if err != nil {
			return 0, false
		}
		return n, true
	}
	mr, ok1 := rank(max)
	rr, ok2 := rank(required)
	if !ok1 || !ok2 {
		return false
	}
	return rr <= mr
}
