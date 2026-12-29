package gateway

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	pb "agentos/var/gen/proto/touchpoint/v1"
)

type skillEnvelope struct {
	summary *pb.SkillSummary
	doc     *pb.SkillDocument
}

func (g *Gateway) routeSkillMsg(conn *Conn, requestID string, env skillEnvelope) {
	if requestID == "" {
		return
	}
	conn.mu.Lock()
	ch := conn.pendingSkills[requestID]
	delete(conn.pendingSkills, requestID)
	conn.mu.Unlock()
	if ch == nil {
		return
	}
	msg := &pb.TouchpointMessage{ProtocolVersion: g.cfg.ProtocolVersion}
	if env.summary != nil {
		msg.Body = &pb.TouchpointMessage_SkillSummary{SkillSummary: env.summary}
	} else if env.doc != nil {
		msg.Body = &pb.TouchpointMessage_SkillDocument{SkillDocument: env.doc}
	}
	select {
	case ch <- msg:
	default:
	}
}

func (g *Gateway) callSkill(ctx context.Context, tpID string, requestID string, msg *pb.CoreMessage) (*pb.TouchpointMessage, error) {
	if conn := g.commandConn(tpID); conn != nil {
		return g.callSkillOnConn(ctx, conn, requestID, msg)
	}
	if g.relay != nil {
		return g.relay.callSkill(ctx, tpID, requestID, msg)
	}
	return nil, fmt.Errorf("touchpoint_unavailable: %s", tpID)
}

func (g *Gateway) callSkillOnConn(ctx context.Context, conn *Conn, requestID string, msg *pb.CoreMessage) (*pb.TouchpointMessage, error) {
	ch := make(chan *pb.TouchpointMessage, 1)
	conn.mu.Lock()
	conn.pendingSkills[requestID] = ch
	conn.mu.Unlock()
	defer func() {
		conn.mu.Lock()
		delete(conn.pendingSkills, requestID)
		conn.mu.Unlock()
	}()
	if err := conn.send(msg); err != nil {
		return nil, err
	}
	select {
	case resp := <-ch:
		return resp, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (g *Gateway) DescribeSkill(ctx context.Context, tpID, skillID, version, traceID string) (*pb.SkillSummary, error) {
	reqID := "dsl-" + uuid.NewString()
	msg := &pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_DescribeSkill{DescribeSkill: &pb.DescribeSkill{
		RequestId: reqID, SkillId: skillID, Version: version, TraceId: traceID,
	}}}
	resp, err := g.callSkill(ctx, tpID, reqID, msg)
	if err != nil {
		return nil, err
	}
	if s := resp.GetSkillSummary(); s != nil {
		return s, nil
	}
	return nil, errors.New("unexpected response to DescribeSkill")
}

func (g *Gateway) FetchSkill(ctx context.Context, tpID, skillID, version, expectedDigest, traceID string) (*pb.SkillDocument, error) {
	reqID := "fsk-" + uuid.NewString()
	msg := &pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_FetchSkill{FetchSkill: &pb.FetchSkill{
		RequestId: reqID, SkillId: skillID, Version: version, ExpectedDigest: expectedDigest, TraceId: traceID,
	}}}
	resp, err := g.callSkill(ctx, tpID, reqID, msg)
	if err != nil {
		return nil, err
	}
	if d := resp.GetSkillDocument(); d != nil {
		return d, nil
	}
	return nil, errors.New("unexpected response to FetchSkill")
}
