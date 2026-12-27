package registry

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func TestR03RegistryRedisEncodingPreservesMetadata(t *testing.T) {
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	m := &pb.CapabilityManifest{
		TouchpointId: "tp-r03", OwnerDept: "it-ops", Scope: "shared", ProtocolVersion: "tp.v1",
		Description: "r03",
		Tools: []*pb.ToolContract{{
			Name: "svc.read_item", Description: "read", InputSchema: "{}", OutputSchema: "{}",
			SideEffect: pb.ToolContract_READ_ONLY, Permissions: []string{"svc.read"}, Sensitivity: "S1",
			Idempotent: true, Rollback: "none", McpServer: "svc", McpToolName: "read_item",
			ToolVersion: "1.2.3", Tags: []string{"read", "告警"},
		}},
		Skills: []*pb.SkillIndex{{
			SkillId: "skill-1", Version: "1.0.0", BoundTools: []string{"svc.read_item"},
			Digest: "sha256:abc", Category: "incident", Tags: []string{"p1"}, Triggers: []string{"triage"},
		}},
		Events: []*pb.EventSource{{Source: "src", SchemaId: "src.event", SchemaVersion: "1"}},
	}
	if err := sign.PrepareManifest(kp, m); err != nil {
		t.Fatal(err)
	}
	info := &TouchpointInfo{
		TouchpointID: "tp-r03", OwnerDept: "it-ops", Scope: "shared", PublicKey: kp.Public,
		Manifest: m, ManifestVersion: m.ManifestVersion,
		Tools: map[string]*pb.ToolContract{"svc.read_item": m.Tools[0]}, Skills: m.Skills,
		EventSources: m.Events, Connected: true, ConnectionID: "conn-r03", RegisteredAtMs: 1,
	}
	raw, err := encodeTouchpoint(info)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"tool_version"`) || !strings.Contains(string(raw), `"triggers"`) {
		t.Fatalf("encoded record missing metadata fields: %s", string(raw))
	}
	decoded, err := decodeTouchpoint(raw)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Tools["svc.read_item"].ToolVersion != "1.2.3" || strings.Join(decoded.Tools["svc.read_item"].Tags, ",") != "read,告警" {
		t.Fatalf("tool metadata lost: %+v", decoded.Tools["svc.read_item"])
	}
	if len(decoded.Skills) != 1 || decoded.Skills[0].Category != "incident" || strings.Join(decoded.Skills[0].Tags, ",") != "p1" || strings.Join(decoded.Skills[0].Triggers, ",") != "triage" {
		t.Fatalf("skill metadata lost: %+v", decoded.Skills)
	}
	if decoded.Manifest == nil || decoded.Manifest.Tools[0].ToolVersion != "1.2.3" || decoded.Manifest.Skills[0].Category != "incident" {
		t.Fatalf("manifest metadata lost: %+v", decoded.Manifest)
	}
	old := proto.Clone(m).(*pb.CapabilityManifest)
	old.Tools[0].ToolVersion = ""
	old.Tools[0].Tags = nil
	old.Skills[0].Category = ""
	old.Skills[0].Tags = nil
	old.Skills[0].Triggers = nil
	if err := sign.PrepareManifest(kp, old); err != nil {
		t.Fatal(err)
	}
	oldRaw, err := encodeTouchpoint(&TouchpointInfo{
		TouchpointID: "tp-old", OwnerDept: "it-ops", Manifest: old, ManifestVersion: old.ManifestVersion,
		Tools: map[string]*pb.ToolContract{"svc.read_item": old.Tools[0]}, Skills: old.Skills,
	})
	if err != nil {
		t.Fatal(err)
	}
	decodedOld, err := decodeTouchpoint(oldRaw)
	if err != nil {
		t.Fatal(err)
	}
	if decodedOld.Tools["svc.read_item"].ToolVersion != "" || len(decodedOld.Tools["svc.read_item"].Tags) != 0 {
		t.Fatalf("legacy record metadata not empty: %+v", decodedOld.Tools["svc.read_item"])
	}
	if len(decodedOld.Skills) != 1 || decodedOld.Skills[0].Category != "" || len(decodedOld.Skills[0].Tags) != 0 || len(decodedOld.Skills[0].Triggers) != 0 {
		t.Fatalf("legacy record skill metadata not empty: %+v", decodedOld.Skills)
	}
	if err := sign.VerifyManifest(kp.Public, decodedOld.Manifest); err != nil {
		t.Fatalf("legacy manifest verify after decode: %v", err)
	}
}
