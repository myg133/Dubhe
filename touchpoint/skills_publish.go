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
	"unicode"

	"google.golang.org/protobuf/proto"

	"agentos/builtin"
	"agentos/shared/sign"
	"agentos/tool"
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
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return nil
		}
		b.WriteString(filepath.ToSlash(rel) + "|" + strconv.FormatInt(info.ModTime().UnixNano(), 10) + "|" + strconv.FormatInt(info.Size(), 10) + "\n")
		return nil
	})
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
	oldCurrent := cloneStringMap(t.cfg.Skills.Current)
	snapshot := t.skills.snapshot()
	if err := t.skills.LoadFromSourceChecked(t.cfg.Skills.SourceDir, current, func(pkg *SkillPackage) error {
		if !t.cfg.IRTools.Enabled {
			return nil
		}
		return validateSkillIRPackage(t.cfg, pkg, t.now().UnixMilli())
	}); err != nil {
		t.skills.restore(snapshot)
		return oldVersion, oldVersion, err
	}
	t.cfg.Skills.Current = current
	if err := t.BuildManifest(ctx); err != nil {
		t.skills.restore(snapshot)
		t.cfg.Skills.Current = oldCurrent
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

func cloneStringMap(in map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (t *Touchpoint) BuildManifest(ctx context.Context) error {
	contracts := map[string]*pb.ToolContract{}
	manifests := t.skills.CurrentManifests()
	reg := tool.NewRegistry()
	toolList := make([]*pb.ToolContract, 0, len(manifests))
	if err := t.buildBuiltinTools(reg, contracts, &toolList); err != nil {
		return err
	}
	if err := t.buildIRTools(reg, contracts, &toolList); err != nil {
		return err
	}
	if len(t.upstreams) > 0 {
		if err := t.registerUpstreamTools(ctx, reg, contracts, &toolList, manifests); err != nil {
			return err
		}
	}
	scriptTools, err := t.appendScriptTools(reg, contracts, &toolList)
	if err != nil {
		return err
	}
	internalTools, err := appendLoopContracts(manifests, contracts, &toolList, reg)
	if err != nil {
		return err
	}
	if len(toolList) == 0 {
		return errors.New("touchpoint: no tools available")
	}
	manifest := t.buildManifestProto(toolList)
	if err := sign.PrepareManifest(t.kp, manifest); err != nil {
		return err
	}
	t.manifestMu.Lock()
	t.manifest = manifest
	t.tools = contracts
	t.scriptTools = scriptTools
	t.internalTools = internalTools
	t.registry = reg
	t.manifestMu.Unlock()
	return nil
}

func (t *Touchpoint) registerUpstreamTools(ctx context.Context, reg *tool.Registry, contracts map[string]*pb.ToolContract, toolList *[]*pb.ToolContract, manifests []SkillManifest) error {
	allTools, err := t.listUpstreamTools(ctx)
	if err != nil {
		return err
	}
	for _, ut := range filterUpstreamTools(allTools, internalExcludedTools(manifests)) {
		if err := t.registerUpstreamTool(reg, contracts, toolList, ut); err != nil {
			return err
		}
	}
	return nil
}

func (t *Touchpoint) registerUpstreamTool(reg *tool.Registry, contracts map[string]*pb.ToolContract, toolList *[]*pb.ToolContract, ut mcpUpstreamTool) error {
	if !toolNamePattern.MatchString(ut.tool.Name) || strings.TrimSpace(ut.tool.Name) != ut.tool.Name {
		return toolSourceError("mcp upstream %s returned invalid tool name", ut.source.Name)
	}
	c, cerr := t.buildUpstreamContract(ut)
	if cerr != nil {
		if isToolSourceConfigError(cerr) {
			return cerr
		}
		return toolSourceError("mcp upstream %s tool %s: %v", ut.source.Name, ut.tool.Name, cerr)
	}
	src := tool.Source{Kind: tool.SourceUpstream, Name: ut.source.Name}
	entry := toolEntryFromContract(src, c, t.upstreamHandler(ut.source), ut.source.TimeoutMs)
	if rerr := reg.Register(entry); rerr != nil {
		return toolSourceError("mcp upstream %s: %v", ut.source.Name, rerr)
	}
	contracts[c.Name] = c
	*toolList = append(*toolList, c)
	return nil
}

func classifyUpstreamStartupError(stage string, u upstreamSource, err error) error {
	if isToolSourceConfigError(err) {
		return err
	}
	if isRetryableMCPError(err) {
		return fmt.Errorf("%s (%s): %w", stage, u.Name, err)
	}
	return toolSourceError("%s (%s): %v", stage, u.Name, err)
}

func (t *Touchpoint) listUpstreamTools(ctx context.Context) ([]mcpUpstreamTool, error) {
	if len(t.upstreams) == 0 {
		return nil, errors.New("touchpoint: no enabled tool source")
	}
	var all []mcpUpstreamTool
	for _, u := range t.upstreams {
		client := u.mcpClient(t)
		if client == nil {
			return nil, toolSourceError("mcp upstream %s client not configured", u.Name)
		}
		if _, err := client.Discover(ctx); err != nil {
			return nil, classifyUpstreamStartupError("mcp discover", u, err)
		}
		tools, err := client.ListTools(ctx)
		if err != nil {
			return nil, classifyUpstreamStartupError("mcp tools/list", u, err)
		}
		if len(tools) == 0 {
			if u.Legacy && len(t.upstreams) == 1 {
				return nil, errors.New("mcp server returned no tools")
			}
			return nil, toolSourceError("mcp server %s returned no tools", u.Name)
		}
		for _, mt := range tools {
			all = append(all, mcpUpstreamTool{source: u, tool: mt})
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].tool.Name != all[j].tool.Name {
			return all[i].tool.Name < all[j].tool.Name
		}
		return all[i].source.Name < all[j].source.Name
	})
	return all, nil
}

func filterUpstreamTools(in []mcpUpstreamTool, excluded map[string]bool) []mcpUpstreamTool {
	out := make([]mcpUpstreamTool, 0, len(in))
	for _, ut := range in {
		if excluded[ut.tool.Name] {
			continue
		}
		out = append(out, ut)
	}
	return out
}

type upstreamBaseContract struct {
	Sensitivity string
	SideEffect  pb.ToolContract_SideEffect
	Idempotent  bool
	Rollback    string
	Permissions []string
	Tags        []string
	ToolVersion string
}

func annotationStringList(ann map[string]any, key string) ([]string, bool) {
	if ann == nil {
		return nil, true
	}
	v, exists := ann[key]
	if !exists || v == nil {
		return nil, true
	}
	out, ok := stringSliceFromAny(v)
	if !ok {
		return nil, false
	}
	return out, true
}

func upstreamSideEffect(ann map[string]any) pb.ToolContract_SideEffect {
	destructive, hasDestructive := ann["destructiveHint"].(bool)
	if !hasDestructive || destructive {
		return pb.ToolContract_IRREVERSIBLE_WRITE
	}
	if readOnly, _ := ann["readOnlyHint"].(bool); readOnly {
		return pb.ToolContract_READ_ONLY
	}
	return pb.ToolContract_REVERSIBLE_WRITE
}

func upstreamIdempotent(ann map[string]any) bool {
	v, ok := ann["idempotentHint"].(bool)
	return ok && v
}

func annotationOptionalString(ann map[string]any, key string) (string, bool) {
	if ann == nil {
		return "", true
	}
	v, exists := ann[key]
	if !exists || v == nil {
		return "", true
	}
	s, ok := v.(string)
	if !ok {
		return "", false
	}
	return s, true
}

func validUpstreamToolVersion(v string) bool {
	return len(v) <= 64 && toolVersionPattern.MatchString(v)
}

func validUpstreamRollback(v string) bool {
	if v == "" || len(v) > 128 || strings.TrimSpace(v) != v {
		return false
	}
	for _, r := range v {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

func upstreamBaseContractFromTool(mt MCPTool) (upstreamBaseContract, error) {
	version, ok := annotationOptionalString(mt.Annotations, "tool_version")
	if !ok {
		return upstreamBaseContract{}, errors.New("invalid upstream tool_version annotation")
	}
	if version == "" {
		version, ok = annotationOptionalString(mt.Annotations, "toolVersion")
		if !ok {
			return upstreamBaseContract{}, errors.New("invalid upstream tool_version annotation")
		}
	}
	rollback, ok := annotationOptionalString(mt.Annotations, "rollback")
	if !ok {
		return upstreamBaseContract{}, errors.New("invalid upstream rollback annotation")
	}
	base := upstreamBaseContract{
		Sensitivity: defaultToolSensitivity,
		SideEffect:  upstreamSideEffect(mt.Annotations),
		Idempotent:  upstreamIdempotent(mt.Annotations),
		Rollback:    defaultToolRollback,
		ToolVersion: version,
	}
	if base.ToolVersion != "" && !validUpstreamToolVersion(base.ToolVersion) {
		return base, errors.New("invalid upstream tool_version annotation")
	}
	if rollback != "" {
		base.Rollback = rollback
	}
	if !validUpstreamRollback(base.Rollback) {
		return base, errors.New("invalid upstream rollback annotation")
	}
	perms, ok := annotationStringList(mt.Annotations, "permissions")
	if !ok {
		return base, errors.New("invalid upstream permissions annotation")
	}
	tags, ok := annotationStringList(mt.Annotations, "tags")
	if !ok {
		return base, errors.New("invalid upstream tags annotation")
	}
	for _, p := range perms {
		if !validIRPermissionToken(p) {
			return base, errors.New("invalid upstream permission annotation")
		}
	}
	for _, tag := range tags {
		if !validMetadataToken(tag) {
			return base, errors.New("invalid upstream tag annotation")
		}
	}
	base.Permissions = append([]string(nil), perms...)
	base.Tags = append([]string(nil), tags...)
	return base, nil
}

func tightenUpstreamContract(base upstreamBaseContract, cc ToolContractConfig) (pb.ToolContract_SideEffect, string, error) {
	se := base.SideEffect
	if cc.SideEffect != "" {
		override, err := parseSideEffectLabel(cc.SideEffect)
		if err != nil {
			return se, "", err
		}
		if sideEffectRank(override) < sideEffectRank(base.SideEffect) {
			return se, "", fmt.Errorf("tool_contracts cannot relax side_effect below %s", sideEffectLabel(base.SideEffect))
		}
		se = override
	}
	sens := base.Sensitivity
	if cc.Sensitivity != "" {
		if !validSensitivityLabel(cc.Sensitivity) {
			return se, "", fmt.Errorf("invalid sensitivity %q", cc.Sensitivity)
		}
		if sensitivityRank(cc.Sensitivity) < sensitivityRank(base.Sensitivity) {
			return se, "", fmt.Errorf("tool_contracts cannot lower sensitivity below %s", base.Sensitivity)
		}
		sens = cc.Sensitivity
	}
	return se, sens, nil
}

func resolveUpstreamIdempotent(base upstreamBaseContract, cc ToolContractConfig) (bool, error) {
	if cc.Idempotent == nil {
		return base.Idempotent, nil
	}
	if !base.Idempotent && *cc.Idempotent {
		return false, errors.New("tool_contracts cannot relax idempotent from false to true")
	}
	return *cc.Idempotent, nil
}

func resolveUpstreamRollback(base upstreamBaseContract, cc ToolContractConfig) (string, error) {
	if cc.Rollback == "" {
		return base.Rollback, nil
	}
	if strings.TrimSpace(cc.Rollback) == "" || (!rollbackIsNone(base.Rollback) && rollbackIsNone(cc.Rollback)) {
		return "", errors.New("tool_contracts cannot weaken or clear rollback")
	}
	if !validUpstreamRollback(cc.Rollback) {
		return "", errors.New("invalid rollback for upstream tool")
	}
	return cc.Rollback, nil
}

func resolveUpstreamPermissions(base upstreamBaseContract, cc ToolContractConfig) ([]string, error) {
	out := append([]string(nil), base.Permissions...)
	if len(cc.Permissions) == 0 {
		return out, nil
	}
	seenConfig := map[string]bool{}
	for _, p := range cc.Permissions {
		if !validIRPermissionToken(p) || seenConfig[p] {
			return nil, errors.New("tool_contracts permissions invalid")
		}
		seenConfig[p] = true
	}
	seenBase := map[string]bool{}
	for _, p := range base.Permissions {
		seenBase[p] = true
		if !seenConfig[p] {
			return nil, errors.New("tool_contracts permissions cannot drop upstream permission")
		}
	}
	for _, p := range cc.Permissions {
		if !seenBase[p] {
			out = append(out, p)
			seenBase[p] = true
		}
	}
	return out, nil
}

func resolveUpstreamTags(base upstreamBaseContract, cc ToolContractConfig) ([]string, error) {
	out := append([]string(nil), base.Tags...)
	if len(cc.Tags) == 0 {
		return out, nil
	}
	seenConfig := map[string]bool{}
	for _, tag := range cc.Tags {
		if !validMetadataToken(tag) || seenConfig[tag] {
			return nil, errors.New("tool_contracts tags invalid")
		}
		seenConfig[tag] = true
	}
	seenBase := map[string]bool{}
	for _, tag := range base.Tags {
		seenBase[tag] = true
		if !seenConfig[tag] {
			return nil, errors.New("tool_contracts tags cannot remove upstream tag")
		}
	}
	for _, tag := range cc.Tags {
		if !seenBase[tag] {
			out = append(out, tag)
			seenBase[tag] = true
		}
	}
	return out, nil
}

func resolveUpstreamToolVersion(base upstreamBaseContract, cc ToolContractConfig) (string, error) {
	if base.ToolVersion != "" {
		if cc.ToolVersion == "" {
			return base.ToolVersion, nil
		}
		if cc.ToolVersion != base.ToolVersion {
			return "", errors.New("tool_contracts cannot change tool_version for upstream")
		}
		return base.ToolVersion, nil
	}
	return cc.ToolVersion, nil
}

func (t *Touchpoint) buildLegacyUpstreamContract(ut mcpUpstreamTool) (*pb.ToolContract, error) {
	mt := ut.tool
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
	if err := validateToolMetadata(cc.ToolVersion, cc.Tags); err != nil {
		return nil, fmt.Errorf("tool %s: %w", mt.Name, err)
	}
	return &pb.ToolContract{
		Name:             mt.Name,
		Description:      mt.Description,
		InputSchema:      compactInputSchema(mt.InputSchema),
		SideEffect:       se,
		Permissions:      append([]string(nil), cc.Permissions...),
		Sensitivity:      sens,
		Idempotent:       idem,
		Rollback:         rollback,
		McpServer:        ut.source.Name,
		McpToolName:      mt.Name,
		CompensationTool: cc.CompensationTool,
		ToolVersion:      cc.ToolVersion,
		Tags:             append([]string(nil), cc.Tags...),
	}, nil
}

func (t *Touchpoint) buildStrictUpstreamContract(ut mcpUpstreamTool) (*pb.ToolContract, error) {
	mt := ut.tool
	cc := t.cfg.ToolContracts[mt.Name]
	if err := validateToolMetadata(cc.ToolVersion, cc.Tags); err != nil {
		return nil, fmt.Errorf("tool %s: %w", mt.Name, err)
	}
	base, err := upstreamBaseContractFromTool(mt)
	if err != nil {
		return nil, err
	}
	se, sens, err := tightenUpstreamContract(base, cc)
	if err != nil {
		return nil, err
	}
	idem, err := resolveUpstreamIdempotent(base, cc)
	if err != nil {
		return nil, err
	}
	rollback, err := resolveUpstreamRollback(base, cc)
	if err != nil {
		return nil, err
	}
	perms, err := resolveUpstreamPermissions(base, cc)
	if err != nil {
		return nil, err
	}
	tags, err := resolveUpstreamTags(base, cc)
	if err != nil {
		return nil, err
	}
	version, err := resolveUpstreamToolVersion(base, cc)
	if err != nil {
		return nil, err
	}
	return &pb.ToolContract{
		Name:             mt.Name,
		Description:      mt.Description,
		InputSchema:      compactInputSchema(mt.InputSchema),
		SideEffect:       se,
		Permissions:      perms,
		Sensitivity:      sens,
		Idempotent:       idem,
		Rollback:         rollback,
		McpServer:        ut.source.Name,
		McpToolName:      mt.Name,
		CompensationTool: cc.CompensationTool,
		ToolVersion:      version,
		Tags:             tags,
	}, nil
}

func (t *Touchpoint) buildUpstreamContract(ut mcpUpstreamTool) (*pb.ToolContract, error) {
	if ut.source.Legacy {
		return t.buildLegacyUpstreamContract(ut)
	}
	return t.buildStrictUpstreamContract(ut)
}

func (t *Touchpoint) builtinGroupConfig(g BuiltinToolGroupConfig) builtin.GroupConfig {
	gc := toBuiltinGroupConfig(g)
	gc.Desktop = t.cfg.Desktop
	if t.desktopGate != nil {
		gc.DesktopService = t.desktopGate.service()
	}
	gc.OSSystem = t.osSystem
	gc.Runner = t.osRunner
	gc.KV = t.store
	gc.RuntimeKey = builtinRuntimeKey(t.cfg)
	return gc
}

func (t *Touchpoint) buildBuiltinTools(reg *tool.Registry, contracts map[string]*pb.ToolContract, toolList *[]*pb.ToolContract) error {
	names := make([]string, 0, len(t.cfg.BuiltinTools))
	for name, g := range t.cfg.BuiltinTools {
		if g.Enabled {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		g := t.cfg.BuiltinTools[name]
		if !tool.BuiltinGroupRegistered(name) || !builtin.Registered(name) {
			return fmt.Errorf("builtin_tools.%s is not supported on this platform or build", name)
		}
		gc := t.builtinGroupConfig(g)
		entries, err := builtin.Build(name, gc)
		if err != nil {
			return fmt.Errorf("builtin_tools.%s: %w", name, err)
		}
		for _, e := range entries {
			c, cerr := t.buildBuiltinContract(e)
			if cerr != nil {
				return fmt.Errorf("builtin tool %s: %w", e.Name, cerr)
			}
			if _, exists := contracts[c.Name]; exists {
				return toolSourceError("builtin tool %s conflicts with existing tool", c.Name)
			}
			entry := toolEntryFromContract(e.Source, c, e.Handler, e.TimeoutMs)
			if rerr := reg.Register(entry); rerr != nil {
				return toolSourceError("builtin tool %s: %v", name, rerr)
			}
			contracts[c.Name] = c
			*toolList = append(*toolList, c)
		}
	}
	return nil
}

func sideEffectRank(se pb.ToolContract_SideEffect) int {
	switch se {
	case pb.ToolContract_READ_ONLY:
		return 0
	case pb.ToolContract_REVERSIBLE_WRITE:
		return 1
	case pb.ToolContract_IRREVERSIBLE_WRITE:
		return 2
	default:
		return 3
	}
}

func parseSideEffectLabel(label string) (pb.ToolContract_SideEffect, error) {
	switch label {
	case tool.SideEffectReadOnly:
		return pb.ToolContract_READ_ONLY, nil
	case tool.SideEffectReversibleWrite:
		return pb.ToolContract_REVERSIBLE_WRITE, nil
	case tool.SideEffectIrreversibleWrite:
		return pb.ToolContract_IRREVERSIBLE_WRITE, nil
	default:
		return pb.ToolContract_READ_ONLY, fmt.Errorf("unknown side_effect %q", label)
	}
}

func validSensitivityLabel(s string) bool {
	switch s {
	case "S1", "S2", "S3":
		return true
	default:
		return false
	}
}

func tightenBuiltinContract(e tool.Entry, cc ToolContractConfig, baseSE pb.ToolContract_SideEffect) (pb.ToolContract_SideEffect, string, error) {
	se := baseSE
	if cc.SideEffect != "" {
		override, perr := parseSideEffectLabel(cc.SideEffect)
		if perr != nil {
			return se, "", perr
		}
		if sideEffectRank(override) < sideEffectRank(baseSE) {
			return se, "", fmt.Errorf("tool_contracts cannot relax side_effect below %s", e.SideEffect)
		}
		se = override
	}
	sens := e.Sensitivity
	if cc.Sensitivity != "" {
		if cc.Sensitivity == "S0" {
			if e.Sensitivity != "S0" {
				return se, "", fmt.Errorf("invalid sensitivity %q", cc.Sensitivity)
			}
			sens = "S0"
		} else {
			if !validSensitivityLabel(cc.Sensitivity) {
				return se, "", fmt.Errorf("invalid sensitivity %q", cc.Sensitivity)
			}
			if sensitivityRank(cc.Sensitivity) < sensitivityRank(e.Sensitivity) {
				return se, "", fmt.Errorf("tool_contracts cannot lower sensitivity below %s", e.Sensitivity)
			}
			sens = cc.Sensitivity
		}
	}
	return se, sens, nil
}

func resolveBuiltinIdempotent(e tool.Entry, cc ToolContractConfig) (bool, error) {
	if cc.Idempotent == nil {
		return e.Idempotent, nil
	}
	if !e.Idempotent && *cc.Idempotent {
		return false, fmt.Errorf("tool_contracts cannot relax idempotent from false to true for %s", e.Name)
	}
	return *cc.Idempotent, nil
}

func resolveBuiltinRollback(e tool.Entry, cc ToolContractConfig) (string, error) {
	base := e.Rollback
	if base == "" {
		base = defaultToolRollback
	}
	if cc.Rollback == "" {
		return base, nil
	}
	if strings.TrimSpace(cc.Rollback) == "" || (!rollbackIsNone(base) && rollbackIsNone(cc.Rollback)) {
		return "", fmt.Errorf("tool_contracts cannot weaken or clear rollback for %s", e.Name)
	}
	return cc.Rollback, nil
}

func resolveBuiltinPermissions(e tool.Entry, cc ToolContractConfig, group string) ([]string, error) {
	base := append([]string(nil), e.Permissions...)
	if len(cc.Permissions) == 0 {
		return base, nil
	}
	seenConfig := map[string]bool{}
	for _, p := range cc.Permissions {
		if !validMetadataToken(p) || strings.ContainsAny(p, "*?") || seenConfig[p] {
			return nil, fmt.Errorf("tool_contracts permissions invalid for %s", e.Name)
		}
		seenConfig[p] = true
	}
	seenBase := map[string]bool{}
	for _, p := range base {
		seenBase[p] = true
		if !seenConfig[p] {
			return nil, fmt.Errorf("tool_contracts permissions cannot drop %s permission for %s", group, e.Name)
		}
	}
	out := append([]string(nil), base...)
	for _, p := range cc.Permissions {
		if !seenBase[p] {
			out = append(out, p)
			seenBase[p] = true
		}
	}
	return out, nil
}

func resolveBuiltinTags(e tool.Entry, cc ToolContractConfig, group string) ([]string, error) {
	base := append([]string(nil), e.Tags...)
	if len(cc.Tags) == 0 {
		return base, nil
	}
	seenConfig := map[string]bool{}
	for _, tag := range cc.Tags {
		if seenConfig[tag] {
			return nil, fmt.Errorf("tool_contracts tags contain duplicate for %s", e.Name)
		}
		seenConfig[tag] = true
	}
	seenBase := map[string]bool{}
	for _, tag := range base {
		seenBase[tag] = true
		if !seenConfig[tag] {
			return nil, fmt.Errorf("tool_contracts tags cannot remove %s tag for %s", group, e.Name)
		}
	}
	out := append([]string(nil), base...)
	for _, tag := range cc.Tags {
		if !seenBase[tag] {
			out = append(out, tag)
			seenBase[tag] = true
		}
	}
	return out, nil
}

func resolveBuiltinToolVersion(e tool.Entry, cc ToolContractConfig) (string, error) {
	if e.ToolVersion != "" {
		if cc.ToolVersion == "" {
			return e.ToolVersion, nil
		}
		if cc.ToolVersion != e.ToolVersion {
			return "", fmt.Errorf("tool_contracts cannot change tool_version for %s", e.Name)
		}
		return e.ToolVersion, nil
	}
	return cc.ToolVersion, nil
}

func (t *Touchpoint) buildBuiltinContract(e tool.Entry) (*pb.ToolContract, error) {
	cc := t.cfg.ToolContracts[e.Name]
	if err := validateToolMetadata(cc.ToolVersion, cc.Tags); err != nil {
		return nil, err
	}
	if !validSensitivityLabel(e.Sensitivity) && e.Sensitivity != "S0" {
		return nil, fmt.Errorf("invalid builtin sensitivity %q", e.Sensitivity)
	}
	baseSE, err := parseSideEffectLabel(e.SideEffect)
	if err != nil {
		return nil, err
	}
	se, sens, err := tightenBuiltinContract(e, cc, baseSE)
	if err != nil {
		return nil, err
	}
	idem, err := resolveBuiltinIdempotent(e, cc)
	if err != nil {
		return nil, err
	}
	rollback, err := resolveBuiltinRollback(e, cc)
	if err != nil {
		return nil, err
	}
	group := e.Source.MCPServer()
	perms, err := resolveBuiltinPermissions(e, cc, group)
	if err != nil {
		return nil, err
	}
	tags, err := resolveBuiltinTags(e, cc, group)
	if err != nil {
		return nil, err
	}
	version, err := resolveBuiltinToolVersion(e, cc)
	if err != nil {
		return nil, err
	}
	return &pb.ToolContract{
		Name:             e.Name,
		Description:      e.Description,
		InputSchema:      e.InputSchema,
		OutputSchema:     e.OutputSchema,
		SideEffect:       se,
		Permissions:      perms,
		Sensitivity:      sens,
		Idempotent:       idem,
		Rollback:         rollback,
		McpServer:        group,
		McpToolName:      e.Name,
		CompensationTool: cc.CompensationTool,
		ToolVersion:      version,
		Tags:             tags,
	}, nil
}

func (t *Touchpoint) appendScriptTools(reg *tool.Registry, contracts map[string]*pb.ToolContract, toolList *[]*pb.ToolContract) (map[string]ScriptPackage, error) {
	scriptTools := map[string]ScriptPackage{}
	for _, sp := range t.skills.Scripts() {
		if _, exists := contracts[sp.ToolName]; exists {
			return nil, toolSourceError("script tool %s conflicts with existing tool", sp.ToolName)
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
		src := tool.Source{Kind: tool.SourceWasmSandbox, Name: tool.SourceNameWasmSandbox}
		if err := reg.Register(toolEntryFromContract(src, c, nil, 0)); err != nil {
			return nil, toolSourceError("script tool %s: %v", sp.ToolName, err)
		}
		contracts[c.Name] = c
		*toolList = append(*toolList, c)
		scriptTools[sp.ToolName] = sp
	}
	return scriptTools, nil
}

func (t *Touchpoint) buildManifestProto(toolList []*pb.ToolContract) *pb.CapabilityManifest {
	events := make([]*pb.EventSource, 0, len(t.cfg.Sources))
	for _, s := range t.cfg.Sources {
		events = append(events, &pb.EventSource{
			Source: s.Source, SchemaId: s.SchemaID, SchemaVersion: s.SchemaVersion,
			Description: eventSourceDescription(s), PriorityDefault: s.PriorityDefault,
			SensitivityDefault: s.Sensitivity, EstimatedEventsPerMin: int64(s.QuotaPerMin),
			LocalProcessing: eventSourceLocalProcessing(s),
		})
	}
	return &pb.CapabilityManifest{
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

func (t *Touchpoint) ManifestSnapshot() *pb.CapabilityManifest {
	return t.manifestSnapshot()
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
