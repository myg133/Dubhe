package touchpoint

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func (t *Touchpoint) watchSkillSource(ctx context.Context) {
	interval := time.Duration(t.cfg.Skills.WatchIntervalMs) * time.Millisecond
	if interval <= 0 {
		return
	}
	last := t.skillSourceFingerprint()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			fp := t.skillSourceFingerprint()
			if fp == last {
				continue
			}
			last = fp
			if _, _, err := t.PublishSkills(ctx, nil); err != nil {
				log.Printf("[touchpoint %s] skill source reload failed: %v", t.cfg.TouchpointID, err)
			}
		}
	}
}

func (t *Touchpoint) skillSourceFingerprint() string {
	var b strings.Builder
	root := t.cfg.Skills.SourceDir
	if root == "" {
		return ""
	}
	skills, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	for _, s := range skills {
		if !s.IsDir() {
			continue
		}
		vers, err := os.ReadDir(filepath.Join(root, s.Name()))
		if err != nil {
			continue
		}
		for _, v := range vers {
			if !v.IsDir() {
				continue
			}
			files, err := os.ReadDir(filepath.Join(root, s.Name(), v.Name()))
			if err != nil {
				continue
			}
			for _, f := range files {
				info, err := f.Info()
				if err != nil {
					continue
				}
				b.WriteString(s.Name() + "/" + v.Name() + "/" + f.Name() + "|" + strconv.FormatInt(info.ModTime().UnixNano(), 10) + "|" + strconv.FormatInt(info.Size(), 10) + "\n")
			}
		}
	}
	return b.String()
}

func (t *Touchpoint) PublishSkills(ctx context.Context, currentUpdates map[string]string) (string, string, error) {
	oldManifest := t.manifestSnapshot()
	oldVersion := ""
	if oldManifest != nil {
		oldVersion = oldManifest.ManifestVersion
	}
	current := map[string]string{}
	for k, v := range t.cfg.Skills.Current {
		current[k] = v
	}
	for k, v := range currentUpdates {
		current[k] = v
	}
	if err := t.skills.LoadFromSource(t.cfg.Skills.SourceDir, current); err != nil {
		return oldVersion, oldVersion, err
	}
	t.cfg.Skills.Current = current
	if err := t.BuildManifest(ctx); err != nil {
		return oldVersion, oldVersion, err
	}
	newManifest := t.manifestSnapshot()
	newVersion := ""
	if newManifest != nil {
		newVersion = newManifest.ManifestVersion
	}
	if newVersion == oldVersion || newManifest == nil {
		return oldVersion, newVersion, nil
	}
	changed := diffManifests(oldManifest, newManifest)
	msg := &pb.TouchpointMessage{ProtocolVersion: ProtocolVersion, Body: &pb.TouchpointMessage_ManifestChanged{
		ManifestChanged: &pb.CapabilityManifestChanged{
			ManifestVersion: newManifest.ManifestVersion,
			Added:           changed.Added,
			Removed:         changed.Removed,
			Changed:         changed.Changed,
			Manifest:        newManifest,
		},
	}}
	if err := t.sendMsg(msg); err == nil {
		t.counters.ManifestChangesSent.Add(1)
	} else {
		log.Printf("[touchpoint %s] manifest changed send skipped: %v", t.cfg.TouchpointID, err)
	}
	return oldVersion, newVersion, nil
}

type manifestDiff struct {
	Added   []string
	Removed []string
	Changed []string
}

func diffManifests(oldM, newM *pb.CapabilityManifest) manifestDiff {
	var d manifestDiff
	oldTools := map[string]string{}
	oldSkills := map[string]string{}
	oldEvents := map[string]string{}
	if oldM != nil {
		for _, x := range oldM.Tools {
			oldTools[x.Name] = toolDiffKey(x)
		}
		for _, x := range oldM.Skills {
			oldSkills[x.SkillId] = skillDiffKey(x)
		}
		for _, x := range oldM.Events {
			oldEvents[x.Source] = x.SchemaId + "|" + x.SchemaVersion
		}
	}
	newTools := map[string]string{}
	for _, x := range newM.Tools {
		newTools[x.Name] = toolDiffKey(x)
		if prev, ok := oldTools[x.Name]; !ok {
			d.Added = append(d.Added, "tool:"+x.Name)
		} else if prev != newTools[x.Name] {
			d.Changed = append(d.Changed, "tool:"+x.Name)
		}
	}
	for name := range oldTools {
		if _, ok := newTools[name]; !ok {
			d.Removed = append(d.Removed, "tool:"+name)
		}
	}
	for _, x := range newM.Skills {
		cur := skillDiffKey(x)
		if prev, ok := oldSkills[x.SkillId]; !ok {
			d.Added = append(d.Added, "skill:"+x.SkillId)
		} else if prev != cur {
			d.Changed = append(d.Changed, "skill:"+x.SkillId)
		}
	}
	for id := range oldSkills {
		if !hasSkill(newM, id) {
			d.Removed = append(d.Removed, "skill:"+id)
		}
	}
	for _, x := range newM.Events {
		cur := x.SchemaId + "|" + x.SchemaVersion
		if prev, ok := oldEvents[x.Source]; !ok {
			d.Added = append(d.Added, "source:"+x.Source)
		} else if prev != cur {
			d.Changed = append(d.Changed, "source:"+x.Source)
		}
	}
	for name := range oldEvents {
		if !hasSource(newM, name) {
			d.Removed = append(d.Removed, "source:"+name)
		}
	}
	sort.Strings(d.Added)
	sort.Strings(d.Removed)
	sort.Strings(d.Changed)
	return d
}

func toolDiffKey(x *pb.ToolContract) string {
	return x.SideEffect.String() + "|" + x.Sensitivity + "|" + x.InputSchema + "|" + x.ToolVersion + "|" + strings.Join(x.Tags, "\x1f")
}

func skillDiffKey(x *pb.SkillIndex) string {
	return x.Version + "|" + x.Digest + "|" + x.Category + "|" + strings.Join(x.Tags, "\x1f") + "|" + strings.Join(x.Triggers, "\x1f") + "|" + x.ExecutionMode
}

func hasSkill(m *pb.CapabilityManifest, id string) bool {
	for _, x := range m.Skills {
		if x.SkillId == id {
			return true
		}
	}
	return false
}

func hasSource(m *pb.CapabilityManifest, name string) bool {
	for _, x := range m.Events {
		if x.Source == name {
			return true
		}
	}
	return false
}

func (t *Touchpoint) BuildManifest(ctx context.Context) error {
	mcpTools, err := t.mcp.ListTools(ctx)
	if err != nil {
		return fmt.Errorf("mcp tools/list: %w", err)
	}
	if len(mcpTools) == 0 {
		return errors.New("mcp server returned no tools")
	}
	contracts := map[string]*pb.ToolContract{}
	manifests := t.skills.CurrentManifests()
	sorted := append([]MCPTool(nil), mcpTools...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	sorted = filterMCPTools(sorted, internalExcludedTools(manifests))
	toolList := make([]*pb.ToolContract, 0, len(sorted)+len(manifests))
	for _, mt := range sorted {
		cc := t.cfg.ToolContracts[mt.Name]
		se := sideEffectFromContract(cc.SideEffect, mt.Annotations)
		idem := true
		if cc.Idempotent != nil {
			idem = *cc.Idempotent
		} else if v, ok := mt.Annotations["idempotentHint"].(bool); ok {
			idem = v
		}
		sens := cc.Sensitivity
		if sens == "" {
			sens = defaultToolSensitivity
		}
		rollback := cc.Rollback
		if rollback == "" {
			rollback = defaultToolRollback
		}
		compTool := cc.CompensationTool
		if err := validateToolMetadata(cc.ToolVersion, cc.Tags); err != nil {
			return fmt.Errorf("tool %s: %w", mt.Name, err)
		}
		c := &pb.ToolContract{
			Name:             mt.Name,
			Description:      mt.Description,
			InputSchema:      compactInputSchema(mt.InputSchema),
			SideEffect:       se,
			Permissions:      append([]string(nil), cc.Permissions...),
			Sensitivity:      sens,
			Idempotent:       idem,
			Rollback:         rollback,
			McpServer:        t.cfg.MCPServerName,
			McpToolName:      mt.Name,
			CompensationTool: compTool,
			ToolVersion:      cc.ToolVersion,
			Tags:             append([]string(nil), cc.Tags...),
		}
		contracts[c.Name] = c
		toolList = append(toolList, c)
	}
	scriptTools := map[string]ScriptPackage{}
	scripts := t.skills.Scripts()
	for _, sp := range scripts {
		if _, exists := contracts[sp.ToolName]; exists {
			return fmt.Errorf("script tool %s conflicts with mcp tool", sp.ToolName)
		}
		se := sideEffectFromContract(sp.SideEffect, map[string]any{})
		sens := sp.Sensitivity
		if sens == "" {
			sens = defaultToolSensitivity
		}
		c := &pb.ToolContract{
			Name: sp.ToolName, Description: "sandboxed skill script " + sp.SkillID + "@" + sp.Version,
			InputSchema: `{"type":"object"}`, OutputSchema: `{"type":"object"}`,
			SideEffect: se, Permissions: append([]string(nil), sp.Permissions...), Sensitivity: sens,
			Idempotent: true, Rollback: defaultToolRollback, McpServer: "wasm-sandbox", McpToolName: sp.ToolName,
		}
		contracts[c.Name] = c
		toolList = append(toolList, c)
		scriptTools[sp.ToolName] = sp
	}
	internalTools, err := appendLoopContracts(manifests, contracts, &toolList)
	if err != nil {
		return err
	}
	events := make([]*pb.EventSource, 0, len(t.cfg.Sources))
	for _, s := range t.cfg.Sources {
		events = append(events, &pb.EventSource{
			Source: s.Source, SchemaId: s.SchemaID, SchemaVersion: s.SchemaVersion,
			Description: eventSourceDescription(s), PriorityDefault: s.PriorityDefault,
			SensitivityDefault: s.Sensitivity, EstimatedEventsPerMin: int64(s.QuotaPerMin),
			LocalProcessing: eventSourceLocalProcessing(s),
		})
	}
	manifest := &pb.CapabilityManifest{
		TouchpointId:    t.cfg.TouchpointID,
		OwnerDept:       t.cfg.OwnerDept,
		Scope:           t.cfg.Scope,
		ProtocolVersion: ProtocolVersion,
		Description:     "agentos v0.1 touchpoint",
		Tools:           toolList,
		Skills:          t.skills.Index(),
		Events:          events,
		Connection: &pb.ConnectionInfo{
			Transport:             "grpc-bidi-stream",
			Endpoint:              t.cfg.CoreAddr,
			Sla:                   "demo",
			EstimatedEventsPerMin: int64(totalQuota(t.cfg.Sources)),
		},
		GeneratedAtMs: t.now().UnixMilli(),
	}
	if err := sign.PrepareManifest(t.kp, manifest); err != nil {
		return err
	}
	t.manifestMu.Lock()
	t.manifest = manifest
	t.tools = contracts
	t.scriptTools = scriptTools
	t.internalTools = internalTools
	t.manifestMu.Unlock()
	return nil
}

func (t *Touchpoint) isInternalTool(name string) bool {
	t.manifestMu.RLock()
	defer t.manifestMu.RUnlock()
	return t.internalTools[name]
}

func (t *Touchpoint) skillBindsPrimitive(skillRef, toolName string) bool {
	mf, ok := t.skills.ManifestBySkillID(skillIDFromRef(skillRef))
	if !ok || mf.ExecutionMode != "bounded_loop" {
		return !t.isInternalTool(toolName)
	}
	for _, b := range effectiveBoundTools(mf) {
		if b == toolName {
			return true
		}
	}
	return false
}

func (t *Touchpoint) scriptBinding(tool string) (ScriptPackage, bool) {
	t.manifestMu.RLock()
	defer t.manifestMu.RUnlock()
	sp, ok := t.scriptTools[tool]
	return sp, ok
}

func totalQuota(srcs []SourceConfig) int {
	n := 0
	for _, s := range srcs {
		n += s.QuotaPerMin
	}
	return n
}

func sideEffectFromContract(override string, ann map[string]any) pb.ToolContract_SideEffect {
	switch override {
	case "read_only":
		return pb.ToolContract_READ_ONLY
	case "reversible_write":
		return pb.ToolContract_REVERSIBLE_WRITE
	case "irreversible_write":
		return pb.ToolContract_IRREVERSIBLE_WRITE
	}
	ro, _ := ann["readOnlyHint"].(bool)
	de, _ := ann["destructiveHint"].(bool)
	if ro {
		return pb.ToolContract_READ_ONLY
	}
	if de {
		return pb.ToolContract_IRREVERSIBLE_WRITE
	}
	return pb.ToolContract_REVERSIBLE_WRITE
}

func (t *Touchpoint) manifestSnapshot() *pb.CapabilityManifest {
	t.manifestMu.RLock()
	defer t.manifestMu.RUnlock()
	if t.manifest == nil {
		return nil
	}
	return proto.Clone(t.manifest).(*pb.CapabilityManifest)
}

func (t *Touchpoint) toolContracts() map[string]*pb.ToolContract {
	t.manifestMu.RLock()
	defer t.manifestMu.RUnlock()
	out := make(map[string]*pb.ToolContract, len(t.tools))
	for k, v := range t.tools {
		out[k] = v
	}
	return out
}

func (t *Touchpoint) toolSchemaMap() map[string]*pb.ToolSchema {
	t.manifestMu.RLock()
	defer t.manifestMu.RUnlock()
	out := make(map[string]*pb.ToolSchema, len(t.tools))
	for name, c := range t.tools {
		out[name] = &pb.ToolSchema{
			Name: c.Name, Description: c.Description, InputSchema: c.InputSchema, OutputSchema: c.OutputSchema,
			SideEffect: c.SideEffect.String(), Permissions: append([]string(nil), c.Permissions...),
			Sensitivity: c.Sensitivity, Idempotent: c.Idempotent, Rollback: c.Rollback,
			CompensationTool: c.CompensationTool,
		}
	}
	return out
}

func (t *Touchpoint) setCorePublicKey(pub ed25519.PublicKey) {
	t.keyMu.Lock()
	t.corePub = append(ed25519.PublicKey(nil), pub...)
	t.keyMu.Unlock()
}

func (t *Touchpoint) corePublicKey() ed25519.PublicKey {
	t.keyMu.RLock()
	defer t.keyMu.RUnlock()
	return t.corePub
}
