package anchorloop

import (
	"crypto/ed25519"
	"errors"

	"google.golang.org/protobuf/proto"

	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func GrantSigningBytes(g *pb.BoundedExecutionGrant) ([]byte, error) {
	if g == nil {
		return nil, errors.New("bounded grant is nil")
	}
	c := proto.Clone(g).(*pb.BoundedExecutionGrant)
	c.Signature = nil
	return proto.MarshalOptions{Deterministic: true}.Marshal(c)
}

func SignGrant(kp *sign.KeyPair, g *pb.BoundedExecutionGrant) error {
	b, err := GrantSigningBytes(g)
	if err != nil {
		return err
	}
	if kp == nil {
		return errors.New("signing keypair is nil")
	}
	g.Signature = kp.Sign(b)
	return nil
}

func VerifyGrant(pub ed25519.PublicKey, g *pb.BoundedExecutionGrant) error {
	if g == nil {
		return errors.New("bounded grant is nil")
	}
	b, err := GrantSigningBytes(g)
	if err != nil {
		return err
	}
	if !sign.Verify(pub, b, g.Signature) {
		return errors.New("bounded grant signature invalid")
	}
	return nil
}

func GrantActionAllowed(g *pb.BoundedExecutionGrant, action string) bool {
	if !ValidAction(action) {
		return false
	}
	for _, a := range g.GetAllowedActions() {
		if a == action {
			return true
		}
	}
	return false
}

func GrantTargetProcess(g *pb.BoundedExecutionGrant, id string) bool {
	if g == nil || id == "" {
		return false
	}
	for _, p := range g.GetAllowedProcesses() {
		if p.GetId() == id {
			return true
		}
	}
	return false
}
