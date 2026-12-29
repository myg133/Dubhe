package governance

import (
	"errors"

	"github.com/google/uuid"

	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type TokenClaims struct {
	Subject        string
	DeptID         string
	Scope          []string
	MaxSensitivity string
	TaskID         string
	RunID          string
	TouchpointID   string
	TTLMs          int64
	TokenID        string
	ActChain       []string
}

func (g *Governance) IssueRequesterToken(c TokenClaims) (*pb.RequesterToken, error) {
	if c.Subject == "" || c.TouchpointID == "" {
		return nil, errors.New("token requires subject and audience")
	}
	ttl := c.TTLMs
	if ttl <= 0 {
		ttl = g.cfg.Command.TokenTTLMs
	}
	if capMs := g.cfg.EffectiveTokenTTLMaxMs(); capMs > 0 && ttl > capMs {
		ttl = capMs
	}
	now := g.now().UnixMilli()
	tokenID := c.TokenID
	if tokenID == "" {
		tokenID = uuid.NewString()
	}
	tok := &pb.RequesterToken{
		TokenId:        tokenID,
		Sub:            c.Subject,
		Act:            CoreActor,
		DeptId:         c.DeptID,
		Scope:          append([]string(nil), c.Scope...),
		Audience:       c.TouchpointID,
		IssuedAtMs:     now,
		ExpiresAtMs:    now + ttl,
		TaskId:         c.TaskID,
		RunId:          c.RunID,
		MaxSensitivity: c.MaxSensitivity,
	}
	if err := sign.SignToken(g.kp, tok); err != nil {
		return nil, err
	}
	return tok, nil
}
