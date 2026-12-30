package tests

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"

	"agentos/core/config"
	"agentos/core/registry"
	"agentos/shared/sign"
	"agentos/touchpoint"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func r03AssertField(t *testing.T, md protoreflect.MessageDescriptor, num protoreflect.FieldNumber, name string, list bool, kind protoreflect.Kind) {
	t.Helper()
	fd := md.Fields().ByNumber(num)
	if fd == nil {
		t.Fatalf("%s missing field %d", md.FullName(), num)
	}
	if string(fd.Name()) != name || fd.IsList() != list || fd.Kind() != kind {
		t.Fatalf("%s field %d = %s list=%v kind=%s, want %s list=%v kind=%s", md.FullName(), num, fd.Name(), fd.IsList(), fd.Kind(), name, list, kind)
	}
}

func TestR03FieldNumbersNoReuse(t *testing.T) {
	tool := (&pb.ToolContract{}).ProtoReflect().Descriptor()
	toolFields := []struct {
		num  protoreflect.FieldNumber
		name string
		list bool
		kind protoreflect.Kind
	}{
		{1, "name", false, protoreflect.StringKind},
		{2, "description", false, protoreflect.StringKind},
		{3, "input_schema", false, protoreflect.StringKind},
		{4, "output_schema", false, protoreflect.StringKind},
		{5, "side_effect", false, protoreflect.EnumKind},
		{6, "permissions", true, protoreflect.StringKind},
		{7, "sensitivity", false, protoreflect.StringKind},
		{8, "idempotent", false, protoreflect.BoolKind},
		{9, "rollback", false, protoreflect.StringKind},
		{10, "mcp_server", false, protoreflect.StringKind},
		{11, "mcp_tool_name", false, protoreflect.StringKind},
		{12, "compensation_tool", false, protoreflect.StringKind},
		{13, "tool_version", false, protoreflect.StringKind},
		{14, "tags", true, protoreflect.StringKind},
		{15, "execution_policy", false, protoreflect.MessageKind},
	}
	if tool.Fields().Len() != len(toolFields) {
		t.Fatalf("ToolContract field count=%d, want %d", tool.Fields().Len(), len(toolFields))
	}
	for _, f := range toolFields {
		r03AssertField(t, tool, f.num, f.name, f.list, f.kind)
	}
	if tool.Fields().ByName("qualified_id") != nil {
		t.Fatal("ToolContract must not carry qualified_id")
	}
	sideEffect := tool.Enums().ByName("SideEffect")
	if sideEffect == nil || sideEffect.Values().Len() != 4 {
		t.Fatalf("ToolContract.SideEffect enum changed: %+v", sideEffect)
	}
	for num, name := range map[protoreflect.EnumNumber]string{
		0: "SIDE_EFFECT_UNSPECIFIED", 1: "READ_ONLY", 2: "REVERSIBLE_WRITE", 3: "IRREVERSIBLE_WRITE",
	} {
		v := sideEffect.Values().ByNumber(num)
		if v == nil || string(v.Name()) != name {
			t.Fatalf("SideEffect value %d = %v, want %s", num, v, name)
		}
	}
	skill := (&pb.SkillIndex{}).ProtoReflect().Descriptor()
	skillFields := []struct {
		num  protoreflect.FieldNumber
		name string
		list bool
		kind protoreflect.Kind
	}{
		{1, "skill_id", false, protoreflect.StringKind},
		{2, "name", false, protoreflect.StringKind},
		{3, "version", false, protoreflect.StringKind},
		{4, "purpose", false, protoreflect.StringKind},
		{5, "system", false, protoreflect.StringKind},
		{6, "permissions", true, protoreflect.StringKind},
		{7, "sensitivity", false, protoreflect.StringKind},
		{8, "bound_mcp_server", false, protoreflect.StringKind},
		{9, "bound_tools", true, protoreflect.StringKind},
		{10, "digest", false, protoreflect.StringKind},
		{11, "history_versions", true, protoreflect.StringKind},
		{12, "category", false, protoreflect.StringKind},
		{13, "tags", true, protoreflect.StringKind},
		{14, "triggers", true, protoreflect.StringKind},
		{15, "execution_mode", false, protoreflect.StringKind},
		{16, "function_tools", true, protoreflect.MessageKind},
	}
	if skill.Fields().Len() != len(skillFields) {
		t.Fatalf("SkillIndex field count=%d, want %d", skill.Fields().Len(), len(skillFields))
	}
	for _, f := range skillFields {
		r03AssertField(t, skill, f.num, f.name, f.list, f.kind)
	}
	if skill.Fields().ByName("qualified_id") != nil {
		t.Fatal("SkillIndex must not carry qualified_id")
	}
	summary := (&pb.SkillSummary{}).ProtoReflect().Descriptor()
	summaryFields := []struct {
		num  protoreflect.FieldNumber
		name string
		list bool
		kind protoreflect.Kind
	}{
		{1, "request_id", false, protoreflect.StringKind},
		{2, "skill_id", false, protoreflect.StringKind},
		{3, "version", false, protoreflect.StringKind},
		{4, "summary", false, protoreflect.StringKind},
		{5, "inputs", false, protoreflect.StringKind},
		{6, "outputs", false, protoreflect.StringKind},
		{7, "side_effects", false, protoreflect.StringKind},
		{8, "bound_mcp_server", false, protoreflect.StringKind},
		{9, "bound_tools", true, protoreflect.StringKind},
		{10, "digest", false, protoreflect.StringKind},
		{11, "touchpoint_signature", false, protoreflect.BytesKind},
		{12, "found", false, protoreflect.BoolKind},
		{13, "error", false, protoreflect.StringKind},
		{14, "history_versions", true, protoreflect.StringKind},
		{15, "system", false, protoreflect.StringKind},
		{16, "permissions", true, protoreflect.StringKind},
		{17, "sensitivity", false, protoreflect.StringKind},
		{18, "category", false, protoreflect.StringKind},
		{19, "tags", true, protoreflect.StringKind},
		{20, "triggers", true, protoreflect.StringKind},
		{21, "execution_mode", false, protoreflect.StringKind},
		{22, "function_tools", true, protoreflect.MessageKind},
		{23, "evidence_types", true, protoreflect.StringKind},
	}
	if summary.Fields().Len() != len(summaryFields) {
		t.Fatalf("SkillSummary field count=%d, want %d", summary.Fields().Len(), len(summaryFields))
	}
	for _, f := range summaryFields {
		r03AssertField(t, summary, f.num, f.name, f.list, f.kind)
	}
	if summary.Fields().ByName("qualified_id") != nil {
		t.Fatal("SkillSummary must not carry qualified_id")
	}
	schema := (&pb.ToolSchema{}).ProtoReflect().Descriptor()
	if schema.Fields().ByNumber(13) != nil || schema.Fields().ByName("tool_version") != nil {
		t.Fatal("ToolSchema must stay unchanged")
	}
}

func r03Manifest(tpID string) *pb.CapabilityManifest {
	return &pb.CapabilityManifest{
		TouchpointId: tpID, OwnerDept: "it-ops", Scope: "shared", ProtocolVersion: "tp.v1",
		Description: "r03 metadata",
		Tools: []*pb.ToolContract{{
			Name: "svc.read_item", Description: "read an item", InputSchema: `{"type":"object"}`, OutputSchema: `{"type":"object"}`,
			SideEffect: pb.ToolContract_READ_ONLY, Permissions: []string{"svc.read"}, Sensitivity: "S1",
			Idempotent: true, Rollback: "none", McpServer: "svc", McpToolName: "read_item",
			ToolVersion: "1.2.3-rc.1+build.5", Tags: []string{"ticket", "ops:read", "告警"},
		}},
		Skills: []*pb.SkillIndex{{
			SkillId: "skill-1", Name: "Skill One", Version: "1.0.0", Purpose: "test", System: "svc",
			Permissions: []string{"svc.read"}, Sensitivity: "S1", BoundMcpServer: "svc",
			BoundTools: []string{"svc.read_item"}, Digest: "sha256:testskilldigest",
			Category: "incident", Tags: []string{"p1", "alert"}, Triggers: []string{"告警", "triage"},
		}},
		Events:        []*pb.EventSource{{Source: "src", SchemaId: "src.event", SchemaVersion: "1", SensitivityDefault: "S1"}},
		Connection:    &pb.ConnectionInfo{Transport: "grpc-bidi-stream"},
		GeneratedAtMs: 1700000000000,
	}
}

func TestR03ProtoRoundTripAndSignatures(t *testing.T) {
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	m := r03Manifest("tp-r03")
	if err := sign.PrepareManifest(kp, m); err != nil {
		t.Fatal(err)
	}
	if err := sign.VerifyManifest(kp.Public, m); err != nil {
		t.Fatalf("verify signed metadata manifest: %v", err)
	}
	raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var decoded pb.CapabilityManifest
	if err := proto.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(m, &decoded) {
		t.Fatal("proto round trip lost metadata fields")
	}
	if decoded.Tools[0].ToolVersion != "1.2.3-rc.1+build.5" || strings.Join(decoded.Tools[0].Tags, ",") != "ticket,ops:read,告警" {
		t.Fatalf("tool metadata round trip mismatch: %+v", decoded.Tools[0])
	}
	if decoded.Skills[0].Category != "incident" || strings.Join(decoded.Skills[0].Tags, ",") != "p1,alert" || strings.Join(decoded.Skills[0].Triggers, ",") != "告警,triage" {
		t.Fatalf("skill metadata round trip mismatch: %+v", decoded.Skills[0])
	}
	mutations := []struct {
		name   string
		mutate func(*pb.CapabilityManifest)
	}{
		{"tool_version", func(x *pb.CapabilityManifest) { x.Tools[0].ToolVersion = "1.2.4" }},
		{"tool_tags", func(x *pb.CapabilityManifest) { x.Tools[0].Tags = []string{"other"} }},
		{"skill_category", func(x *pb.CapabilityManifest) { x.Skills[0].Category = "other" }},
		{"skill_tags", func(x *pb.CapabilityManifest) { x.Skills[0].Tags = []string{"other"} }},
		{"skill_triggers", func(x *pb.CapabilityManifest) { x.Skills[0].Triggers = []string{"other"} }},
	}
	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			tampered := proto.Clone(m).(*pb.CapabilityManifest)
			tc.mutate(tampered)
			if err := sign.VerifyManifest(kp.Public, tampered); err == nil {
				t.Fatal("tampered manifest verified")
			}
			vb, err := sign.ManifestVersionBytes(tampered)
			if err != nil {
				t.Fatal(err)
			}
			tampered.ManifestVersion = sign.DigestBytes(vb)
			err = sign.VerifyManifest(kp.Public, tampered)
			if err == nil || !strings.Contains(err.Error(), "signature invalid") {
				t.Fatalf("signature must cover %s, got %v", tc.name, err)
			}
		})
	}
	sum := &pb.SkillSummary{
		RequestId: "req-r03", SkillId: "skill-1", Version: "1.0.0", Summary: "s", Found: true,
		Digest: "sha256:testskilldigest", BoundTools: []string{"svc.read_item"},
		Category: "incident", Tags: []string{"p1"}, Triggers: []string{"triage"},
	}
	if err := sign.SignSkillSummary(kp, sum); err != nil {
		t.Fatal(err)
	}
	if err := sign.VerifySkillSummary(kp.Public, sum); err != nil {
		t.Fatalf("verify signed metadata summary: %v", err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*pb.SkillSummary)
	}{
		{"category", func(s *pb.SkillSummary) { s.Category = "other" }},
		{"tags", func(s *pb.SkillSummary) { s.Tags = []string{"other"} }},
		{"triggers", func(s *pb.SkillSummary) { s.Triggers = []string{"other"} }},
	} {
		t.Run("summary_"+tc.name, func(t *testing.T) {
			tampered := proto.Clone(sum).(*pb.SkillSummary)
			tc.mutate(tampered)
			if err := sign.VerifySkillSummary(kp.Public, tampered); err == nil {
				t.Fatalf("summary signature must cover %s", tc.name)
			}
		})
	}
	legacySum := &pb.SkillSummary{RequestId: "req-old", SkillId: "skill-1", Version: "1.0.0", Found: true, BoundTools: []string{"svc.read_item"}}
	if err := sign.SignSkillSummary(kp, legacySum); err != nil {
		t.Fatal(err)
	}
	if err := sign.VerifySkillSummary(kp.Public, legacySum); err != nil {
		t.Fatalf("legacy summary verify: %v", err)
	}
}

func TestR03OldNewPeerCompatibility(t *testing.T) {
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	legacy := r03Manifest("tp-legacy")
	legacy.Tools[0].ToolVersion = ""
	legacy.Tools[0].Tags = nil
	legacy.Skills[0].Category = ""
	legacy.Skills[0].Tags = nil
	legacy.Skills[0].Triggers = nil
	if err := sign.PrepareManifest(kp, legacy); err != nil {
		t.Fatal(err)
	}
	legacyWire, err := proto.MarshalOptions{Deterministic: true}.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	var decoded pb.CapabilityManifest
	if err := proto.Unmarshal(legacyWire, &decoded); err != nil {
		t.Fatal(err)
	}
	if err := sign.VerifyManifest(kp.Public, &decoded); err != nil {
		t.Fatalf("new reader rejected legacy manifest: %v", err)
	}
	if decoded.Tools[0].ToolVersion != "" || len(decoded.Tools[0].Tags) != 0 || decoded.Skills[0].Category != "" || len(decoded.Skills[0].Tags) != 0 || len(decoded.Skills[0].Triggers) != 0 {
		t.Fatalf("new fields must stay zero for legacy manifest: tool=%+v skill=%+v", decoded.Tools[0], decoded.Skills[0])
	}
	fd := protodesc.ToFileDescriptorProto(pb.File_proto_touchpoint_v1_touchpoint_proto)
	for _, msg := range fd.MessageType {
		var drop map[int32]bool
		switch msg.GetName() {
		case "ToolContract":
			drop = map[int32]bool{13: true, 14: true, 15: true}
		case "SkillIndex":
			drop = map[int32]bool{12: true, 13: true, 14: true, 15: true, 16: true}
		case "SkillSummary":
			drop = map[int32]bool{18: true, 19: true, 20: true, 21: true, 22: true, 23: true}
		}
		if drop == nil {
			continue
		}
		kept := msg.Field[:0]
		for _, f := range msg.Field {
			if !drop[f.GetNumber()] {
				kept = append(kept, f)
			}
		}
		msg.Field = kept
	}
	oldFD, err := protodesc.NewFile(fd, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatalf("build legacy descriptor: %v", err)
	}
	m := r03Manifest("tp-r03")
	if err := sign.PrepareManifest(kp, m); err != nil {
		t.Fatal(err)
	}
	wire, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	oldMsg := dynamicpb.NewMessage(oldFD.Messages().ByName("CapabilityManifest"))
	if err := proto.Unmarshal(wire, oldMsg); err != nil {
		t.Fatalf("legacy reader failed on new manifest bytes: %v", err)
	}
	fields := oldMsg.Descriptor().Fields()
	tools := oldMsg.Get(fields.ByName("tools")).List()
	if tools.Len() != 1 {
		t.Fatalf("legacy reader tools len=%d", tools.Len())
	}
	toolMsg := tools.Get(0).Message()
	if got := toolMsg.Get(toolMsg.Descriptor().Fields().ByName("name")).String(); got != "svc.read_item" {
		t.Fatalf("legacy reader tool name=%q", got)
	}
	if toolMsg.Descriptor().Fields().ByName("tool_version") != nil {
		t.Fatal("legacy descriptor must not know tool_version")
	}
	if oldFD.Messages().ByName("SkillIndex").Fields().ByName("triggers") != nil {
		t.Fatal("legacy descriptor must not know triggers")
	}
	if oldFD.Messages().ByName("SkillSummary").Fields().ByName("tags") != nil {
		t.Fatal("legacy descriptor must not know summary tags")
	}
}

func TestR03RegistryValidationAndMetadataPreserved(t *testing.T) {
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	old := r03Manifest("tp-r03")
	old.Tools[0].ToolVersion = ""
	old.Tools[0].Tags = nil
	old.Skills[0].Category = ""
	old.Skills[0].Tags = nil
	old.Skills[0].Triggers = nil
	normOld, warningsOld, err := registry.ValidateManifest(old, "tp-r03")
	if err != nil {
		t.Fatalf("validate legacy manifest: %v", err)
	}
	if normOld.Tools[0].ToolVersion != "" || len(normOld.Tools[0].Tags) != 0 || normOld.Skills[0].Category != "" || len(normOld.Skills[0].Tags) != 0 || len(normOld.Skills[0].Triggers) != 0 {
		t.Fatalf("legacy manifest metadata not empty: %+v", normOld)
	}
	for _, w := range warningsOld {
		if strings.Contains(w, "tool_version") || strings.Contains(w, "tags") || strings.Contains(w, "category") || strings.Contains(w, "triggers") {
			t.Fatalf("legacy manifest got metadata warning: %s", w)
		}
	}
	withMeta := r03Manifest("tp-r03")
	if err := sign.PrepareManifest(kp, withMeta); err != nil {
		t.Fatal(err)
	}
	norm, warnings, err := registry.ValidateManifest(withMeta, "tp-r03")
	if err != nil {
		t.Fatalf("validate metadata manifest: %v", err)
	}
	if len(warnings) != len(warningsOld) {
		t.Fatalf("metadata changed warnings: %v vs %v", warnings, warningsOld)
	}
	if norm.Tools[0].ToolVersion != "1.2.3-rc.1+build.5" || strings.Join(norm.Tools[0].Tags, ",") != "ticket,ops:read,告警" {
		t.Fatalf("normalized tool metadata lost: %+v", norm.Tools[0])
	}
	if norm.Skills[0].Category != "incident" || strings.Join(norm.Skills[0].Tags, ",") != "p1,alert" || strings.Join(norm.Skills[0].Triggers, ",") != "告警,triage" {
		t.Fatalf("normalized skill metadata lost: %+v", norm.Skills[0])
	}
	if len(norm.Skills[0].BoundTools) != 1 || norm.Skills[0].BoundTools[0] != "svc.read_item" {
		t.Fatalf("bound_tools changed: %+v", norm.Skills[0].BoundTools)
	}
	oldWarn := proto.Clone(old).(*pb.CapabilityManifest)
	oldWarn.Tools[0].Permissions = nil
	metaWarn := proto.Clone(withMeta).(*pb.CapabilityManifest)
	metaWarn.Tools[0].Permissions = nil
	_, wo, err := registry.ValidateManifest(oldWarn, "tp-r03")
	if err != nil {
		t.Fatal(err)
	}
	_, wn, err := registry.ValidateManifest(metaWarn, "tp-r03")
	if err != nil {
		t.Fatal(err)
	}
	if len(wo) == 0 || len(wn) != len(wo) {
		t.Fatalf("optional metadata changed security warnings: old=%v meta=%v", wo, wn)
	}
	noBound := proto.Clone(withMeta).(*pb.CapabilityManifest)
	noBound.Skills[0].BoundTools = nil
	if _, _, err := registry.ValidateManifest(noBound, "tp-r03"); err == nil {
		t.Fatal("metadata must not weaken bound_tools requirement")
	}
	many := make([]string, 33)
	for i := range many {
		many[i] = "tag"
	}
	invalidCases := []struct {
		name   string
		mutate func(*pb.CapabilityManifest)
	}{
		{"tool_version_short", func(x *pb.CapabilityManifest) { x.Tools[0].ToolVersion = "1.2" }},
		{"tool_version_prefix", func(x *pb.CapabilityManifest) { x.Tools[0].ToolVersion = "v1.2.3" }},
		{"tool_version_long", func(x *pb.CapabilityManifest) { x.Tools[0].ToolVersion = "1.0.0+" + strings.Repeat("a", 60) }},
		{"tool_version_prerelease_leading_zero", func(x *pb.CapabilityManifest) { x.Tools[0].ToolVersion = "1.2.3-01" }},
		{"tool_version_missing_patch", func(x *pb.CapabilityManifest) { x.Tools[0].ToolVersion = "1.2" }},
		{"tool_tag_empty", func(x *pb.CapabilityManifest) { x.Tools[0].Tags = []string{""} }},
		{"tool_tag_space", func(x *pb.CapabilityManifest) { x.Tools[0].Tags = []string{"bad tag"} }},
		{"tool_tag_leading_sep", func(x *pb.CapabilityManifest) { x.Tools[0].Tags = []string{"-bad"} }},
		{"tool_tag_long", func(x *pb.CapabilityManifest) { x.Tools[0].Tags = []string{strings.Repeat("a", 65)} }},
		{"tool_tags_too_many", func(x *pb.CapabilityManifest) { x.Tools[0].Tags = many }},
		{"skill_category_invalid", func(x *pb.CapabilityManifest) { x.Skills[0].Category = "bad/cat" }},
		{"skill_category_long", func(x *pb.CapabilityManifest) { x.Skills[0].Category = strings.Repeat("a", 65) }},
		{"skill_tag_invalid", func(x *pb.CapabilityManifest) { x.Skills[0].Tags = []string{"bad tag"} }},
		{"skill_triggers_invalid", func(x *pb.CapabilityManifest) { x.Skills[0].Triggers = []string{"bad\ntrigger"} }},
		{"skill_triggers_too_many", func(x *pb.CapabilityManifest) { x.Skills[0].Triggers = many }},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			bad := proto.Clone(withMeta).(*pb.CapabilityManifest)
			tc.mutate(bad)
			if _, _, err := registry.ValidateManifest(bad, "tp-r03"); err == nil {
				t.Fatalf("invalid metadata accepted: %s", tc.name)
			}
		})
	}
	reg := registry.New()
	info := &registry.TouchpointInfo{
		TouchpointID: "tp-r03", OwnerDept: "it-ops", Scope: "shared", PublicKey: kp.Public,
		Manifest: norm, ManifestVersion: norm.ManifestVersion,
		Tools:        map[string]*pb.ToolContract{norm.Tools[0].Name: norm.Tools[0]},
		Skills:       norm.Skills,
		EventSources: norm.Events,
		Connected:    true, ConnectionID: "conn-r03", RegisteredAtMs: 1,
	}
	if err := reg.Register(info); err != nil {
		t.Fatal(err)
	}
	got, ok := reg.Get("tp-r03")
	if !ok || got == nil {
		t.Fatal("registered touchpoint missing")
	}
	if got.Tools["svc.read_item"].ToolVersion != "1.2.3-rc.1+build.5" || strings.Join(got.Tools["svc.read_item"].Tags, ",") != "ticket,ops:read,告警" {
		t.Fatalf("registry get lost tool metadata: %+v", got.Tools["svc.read_item"])
	}
	if got.Skills[0].Category != "incident" || strings.Join(got.Skills[0].Tags, ",") != "p1,alert" || strings.Join(got.Skills[0].Triggers, ",") != "告警,triage" {
		t.Fatalf("registry get lost skill metadata: %+v", got.Skills[0])
	}
	owner, tool, ok := reg.FindToolOn("tp-r03", "svc.read_item")
	if !ok || owner != "tp-r03" || tool.ToolVersion != "1.2.3-rc.1+build.5" || strings.Join(tool.Tags, ",") != "ticket,ops:read,告警" {
		t.Fatalf("FindToolOn lost metadata: owner=%s tool=%+v ok=%v", owner, tool, ok)
	}
	skillOwner, idx, ok := reg.FindSkill("tp-r03", "skill-1")
	if !ok || skillOwner != "tp-r03" || idx.Category != "incident" || strings.Join(idx.Tags, ",") != "p1,alert" || strings.Join(idx.Triggers, ",") != "告警,triage" {
		t.Fatalf("FindSkill lost metadata: owner=%s idx=%+v ok=%v", skillOwner, idx, ok)
	}
	qualified := registry.QualifiedToolID("tp-r03", tool)
	if qualified != "tp-r03/svc/svc.read_item" {
		t.Fatalf("qualified id=%q", qualified)
	}
	if _, _, ok := reg.FindToolOn("tp-r03", qualified); ok {
		t.Fatal("qualified_id must not participate in matching")
	}
	if _, _, ok := reg.FindToolOn("", qualified); ok {
		t.Fatal("qualified_id must not match globally")
	}
	if _, _, ok := reg.FindTool(qualified); ok {
		t.Fatal("qualified_id must not match FindTool")
	}
	bounds := registry.SkillBoundTools(idx)
	if len(bounds) != 1 || !bounds["svc.read_item"] {
		t.Fatalf("SkillBoundTools changed: %v", bounds)
	}
	if gotQualified := registry.QualifiedToolID("tp-r03", &pb.ToolContract{Name: "only"}); gotQualified != "tp-r03/only" {
		t.Fatalf("qualified id empty segment handling=%q", gotQualified)
	}
}

func TestR03SkillTriggersMetadataDoNotTriggerEvents(t *testing.T) {
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	cfg.Triggers = nil
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-fake", OwnerDept: "it-ops", Scope: "shared",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	a, rec := startCore(t, cfg)
	f := dialFakeTP(t, a.GRPCAddr(), "tp-fake", tpKeys)
	if w := f.sendHello("tp.v1"); w == nil || !w.Accepted {
		t.Fatalf("hello rejected: %v", w)
	}
	m := testManifest(t, tpKeys, "tp-fake")
	m.Skills[0].Category = "incident"
	m.Skills[0].Tags = []string{"p1"}
	m.Skills[0].Triggers = []string{"src.created", "告警"}
	if err := sign.PrepareManifest(tpKeys, m); err != nil {
		t.Fatal(err)
	}
	if ack := f.sendRegister(m); ack == nil || !ack.Accepted {
		t.Fatalf("register rejected: %v", ack)
	}
	if err := f.sendEvent(testEvent("r03-e1", "r03-dk-1", 1)); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 3*time.Second, "event passed funnel", func() bool {
		return a.Funnel.Snapshot()["l1_passed"] == 1
	})
	time.Sleep(200 * time.Millisecond)
	if rec.Count() != 0 {
		t.Fatalf("skills.triggers must not create tasks, got %d", rec.Count())
	}
	if snap := a.Funnel.Snapshot(); snap["triggered"] != 0 {
		t.Fatalf("skills.triggers must not match triggers, snapshot=%v", snap)
	}
	info, ok := a.Registry.Get("tp-fake")
	if !ok || len(info.Skills) != 1 || info.Skills[0].Category != "incident" || strings.Join(info.Skills[0].Tags, ",") != "p1" || strings.Join(info.Skills[0].Triggers, ",") != "src.created,告警" {
		t.Fatalf("registered skill metadata mismatch: %+v", info)
	}
}

func TestR03TouchpointManifestAndSkillSummaryFlow(t *testing.T) {
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "r03.key")
	if err := tpKeys.Save(keyPath); err != nil {
		t.Fatal(err)
	}
	tpID := "tp-r03"
	cfg := baseCoreConfig(t)
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: tpID, OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	a, _ := startCore(t, cfg)
	demoURL, mcpURL, _ := startDemoEnv(t)
	srcRoot := filepath.Join(t.TempDir(), "skills-src")
	copyTree(t, filepath.Join("..", "demo", "skills"), srcRoot)
	manifestPath := filepath.Join(srcRoot, "alert-triage", "1.0.0", "manifest.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var mf map[string]any
	if err := json.Unmarshal(raw, &mf); err != nil {
		t.Fatal(err)
	}
	mf["category"] = "incident"
	mf["tags"] = []string{"p1", "alert"}
	mf["triggers"] = []string{"告警", "triage"}
	updated, err := json.MarshalIndent(mf, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, updated, 0o644); err != nil {
		t.Fatal(err)
	}
	startRealTouchpoint(t, tpID, a.GRPCAddr(), demoURL, mcpURL, keyPath, func(tc *touchpoint.Config) {
		tc.Skills.SourceDir = srcRoot
		tc.Skills.WatchIntervalMs = 60000
		tc.ToolContracts["alerting.get_alert"] = touchpoint.ToolContractConfig{
			Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none",
			ToolVersion: "1.2.3", Tags: []string{"read", "alerting:demo"},
		}
	})
	waitTouchpointActive(t, a, tpID)
	info, ok := a.Registry.Get(tpID)
	if !ok || info == nil {
		t.Fatal("touchpoint not registered")
	}
	tool := info.Tools["alerting.get_alert"]
	if tool == nil || tool.ToolVersion != "1.2.3" || strings.Join(tool.Tags, ",") != "read,alerting:demo" {
		t.Fatalf("tool contract metadata not filled: %+v", tool)
	}
	oldTool := info.Tools["alerting.get_ticket"]
	if oldTool == nil || oldTool.ToolVersion != "" || len(oldTool.Tags) != 0 {
		t.Fatalf("tool without metadata changed: %+v", oldTool)
	}
	if len(info.Skills) != 1 || info.Skills[0].Category != "incident" || strings.Join(info.Skills[0].Tags, ",") != "p1,alert" || strings.Join(info.Skills[0].Triggers, ",") != "告警,triage" {
		t.Fatalf("skill index metadata not filled: %+v", info.Skills)
	}
	_, foundTool, ok := a.Registry.FindToolOn(tpID, "alerting.get_alert")
	if !ok || foundTool.ToolVersion != "1.2.3" || strings.Join(foundTool.Tags, ",") != "read,alerting:demo" {
		t.Fatalf("FindToolOn lost metadata: %+v", foundTool)
	}
	qualified := registry.QualifiedToolID(tpID, foundTool)
	if qualified != tpID+"/alerting-test/alerting.get_alert" {
		t.Fatalf("qualified id=%q", qualified)
	}
	if _, _, ok := a.Registry.FindToolOn(tpID, qualified); ok {
		t.Fatal("qualified_id must not match in registry")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sum, err := a.Gateway.DescribeSkill(ctx, tpID, "alert-triage", "", "trace-r03")
	if err != nil {
		t.Fatalf("describe skill: %v", err)
	}
	if !sum.Found || sum.Category != "incident" || strings.Join(sum.Tags, ",") != "p1,alert" || strings.Join(sum.Triggers, ",") != "告警,triage" {
		t.Fatalf("skill summary metadata not passed through: %+v", sum)
	}
	if len(sum.BoundTools) != 3 {
		t.Fatalf("summary bound tools changed: %+v", sum.BoundTools)
	}
	if err := sign.VerifySkillSummary(tpKeys.Public, sum); err != nil {
		t.Fatalf("summary signature after pass through: %v", err)
	}
	sumOld, err := a.Gateway.DescribeSkill(ctx, tpID, "alert-triage", "0.9.0", "trace-r03-old")
	if err != nil {
		t.Fatalf("describe legacy skill: %v", err)
	}
	if !sumOld.Found || sumOld.Category != "" || len(sumOld.Tags) != 0 || len(sumOld.Triggers) != 0 {
		t.Fatalf("legacy skill summary metadata not empty: %+v", sumOld)
	}
	if len(sumOld.BoundTools) != 3 {
		t.Fatalf("legacy summary bound tools changed: %+v", sumOld.BoundTools)
	}
	if err := sign.VerifySkillSummary(tpKeys.Public, sumOld); err != nil {
		t.Fatalf("legacy summary signature: %v", err)
	}
}
