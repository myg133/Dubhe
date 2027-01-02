package touchpoint

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"agentos/anchor/skillpack"
	"agentos/ir"
	"agentos/tool"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func hasIRBlock(pkg *SkillPackage) bool {
	if pkg == nil {
		return false
	}
	trimmed := bytes.TrimSpace(pkg.Manifest.IR)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func irOptions(cfg *Config) ir.Options {
	return ir.Options{
		HostAllowlist:    append([]string(nil), cfg.IRTools.HostAllowlist...),
		AllowedPaths:     append([]string(nil), cfg.IRTools.AllowedPaths...),
		TimeoutMs:        cfg.IRTools.TimeoutMs,
		MaxSteps:         cfg.IRTools.MaxSteps,
		MaxResponseBytes: cfg.IRTools.MaxResponseBytes,
		MaxOutputBytes:   cfg.IRTools.MaxOutputBytes,
		DefaultTimeoutMs: cfg.MCPTimeoutMs,
	}
}

func verifySkillPack(cfg *Config, pkg *SkillPackage, nowMs int64) error {
	if pkg == nil {
		return errors.New("skill package is nil")
	}
	if cfg.IRTools.TrustFile == "" {
		return errors.New("ir_tools.trust_file is required")
	}
	res, err := skillpack.Verify(skillpack.VerifyOptions{
		Path: pkg.Dir, TrustFile: cfg.IRTools.TrustFile, NowMs: nowMs,
	})
	if err != nil {
		return fmt.Errorf("skill pack verify failed: %w", err)
	}
	if res == nil || !res.OK || !res.Trusted || res.StructuralOnly || res.Draft {
		return errors.New("skill pack is not a trusted signed package")
	}
	return nil
}

func validateSkillIRPackage(cfg *Config, pkg *SkillPackage, nowMs int64) error {
	if cfg == nil || !cfg.IRTools.Enabled || !hasIRBlock(pkg) {
		return nil
	}
	if err := verifySkillPack(cfg, pkg, nowMs); err != nil {
		return err
	}
	if _, err := ir.LoadPackage(pkg.Dir, pkg.Manifest.IR, irOptions(cfg)); err != nil {
		return fmt.Errorf("load ir tools: %w", err)
	}
	return nil
}

func (t *Touchpoint) validateIRToolContracts(nowMs int64) error {
	if !t.cfg.IRTools.Enabled {
		return nil
	}
	for _, pkg := range t.skills.CurrentPackages() {
		if !hasIRBlock(pkg) {
			continue
		}
		if err := verifySkillPack(t.cfg, pkg, nowMs); err != nil {
			return fmt.Errorf("skill %s@%s: %w", pkg.Manifest.SkillID, pkg.Manifest.Version, err)
		}
		loaded, err := ir.LoadPackage(pkg.Dir, pkg.Manifest.IR, irOptions(t.cfg))
		if err != nil {
			return fmt.Errorf("skill %s@%s: %w", pkg.Manifest.SkillID, pkg.Manifest.Version, err)
		}
		for _, irTool := range loaded.Tools {
			if _, err := t.buildIRContract(irTool); err != nil {
				return fmt.Errorf("ir tool %s: %w", irTool.Name, err)
			}
		}
	}
	return nil
}

func (t *Touchpoint) credentialResolver() ir.CredentialResolver {
	return func(ctx context.Context, connection, name string) (string, error) {
		cred, err := t.ResolveCredential(ctx, CredentialRequest{
			DeptID: t.cfg.OwnerDept, Connection: connection, Name: name,
		})
		if err != nil {
			return "", err
		}
		return cred.Value, nil
	}
}

func (t *Touchpoint) buildIRTools(reg *tool.Registry, contracts map[string]*pb.ToolContract, toolList *[]*pb.ToolContract) error {
	if !t.cfg.IRTools.Enabled {
		return nil
	}
	resolver := t.credentialResolver()
	for _, pkg := range t.skills.CurrentPackages() {
		if !hasIRBlock(pkg) {
			continue
		}
		if err := verifySkillPack(t.cfg, pkg, t.now().UnixMilli()); err != nil {
			return fmt.Errorf("skill %s@%s: %w", pkg.Manifest.SkillID, pkg.Manifest.Version, err)
		}
		loaded, err := ir.LoadPackage(pkg.Dir, pkg.Manifest.IR, irOptions(t.cfg))
		if err != nil {
			return fmt.Errorf("skill %s@%s: %w", pkg.Manifest.SkillID, pkg.Manifest.Version, err)
		}
		for _, irTool := range loaded.Tools {
			c, cerr := t.buildIRContract(irTool)
			if cerr != nil {
				return fmt.Errorf("ir tool %s: %w", irTool.Name, cerr)
			}
			if _, exists := contracts[c.Name]; exists {
				return toolSourceError("ir tool %s conflicts with existing tool", c.Name)
			}
			src := tool.Source{Kind: tool.SourceIR, Name: tool.SourceNameIR}
			entry := toolEntryFromContract(src, c, irTool.Handler(resolver), irTool.TimeoutMs)
			if rerr := reg.Register(entry); rerr != nil {
				return toolSourceError("ir tool %s: %v", c.Name, rerr)
			}
			contracts[c.Name] = c
			*toolList = append(*toolList, c)
		}
	}
	return nil
}

func (t *Touchpoint) buildIRContract(it *ir.Tool) (*pb.ToolContract, error) {
	cc := t.cfg.ToolContracts[it.Name]
	if err := validateToolMetadata(cc.ToolVersion, cc.Tags); err != nil {
		return nil, err
	}
	if !validSensitivityLabel(it.Sensitivity) {
		return nil, fmt.Errorf("invalid ir sensitivity %q", it.Sensitivity)
	}
	baseSE, err := parseSideEffectLabel(it.SideEffect)
	if err != nil {
		return nil, err
	}
	se, sens, err := tightenIRContract(it, cc, baseSE)
	if err != nil {
		return nil, err
	}
	idem, err := resolveIRIdempotent(it, cc)
	if err != nil {
		return nil, err
	}
	rollback, err := resolveIRRollback(it, cc)
	if err != nil {
		return nil, err
	}
	perms, err := resolveIRPermissions(it, cc)
	if err != nil {
		return nil, err
	}
	tags, err := resolveIRTags(it, cc)
	if err != nil {
		return nil, err
	}
	version, err := resolveIRToolVersion(it, cc)
	if err != nil {
		return nil, err
	}
	return &pb.ToolContract{
		Name:             it.Name,
		Description:      it.Description,
		InputSchema:      it.InputSchema,
		OutputSchema:     `{"type":"object"}`,
		SideEffect:       se,
		Permissions:      perms,
		Sensitivity:      sens,
		Idempotent:       idem,
		Rollback:         rollback,
		McpServer:        tool.SourceNameIR,
		McpToolName:      it.Name,
		CompensationTool: cc.CompensationTool,
		ToolVersion:      version,
		Tags:             tags,
	}, nil
}

func resolveIRIdempotent(it *ir.Tool, cc ToolContractConfig) (bool, error) {
	if cc.Idempotent == nil {
		return it.Idempotent, nil
	}
	if !it.Idempotent && *cc.Idempotent {
		return false, fmt.Errorf("tool_contracts cannot relax idempotent from false to true for %s", it.Name)
	}
	return *cc.Idempotent, nil
}

func normalizeRollbackValue(s string) string {
	return strings.TrimSpace(s)
}

func rollbackIsNone(s string) bool {
	v := normalizeRollbackValue(s)
	return v == "" || strings.EqualFold(v, "none")
}

func resolveIRRollback(it *ir.Tool, cc ToolContractConfig) (string, error) {
	base := it.Rollback
	if base == "" {
		base = defaultToolRollback
	}
	if cc.Rollback == "" {
		return base, nil
	}
	if strings.TrimSpace(cc.Rollback) == "" || (!rollbackIsNone(base) && rollbackIsNone(cc.Rollback)) {
		return "", fmt.Errorf("tool_contracts cannot weaken or clear rollback for %s", it.Name)
	}
	return cc.Rollback, nil
}

func validIRPermissionToken(p string) bool {
	return validMetadataToken(p) && !strings.ContainsAny(p, "*?")
}

func resolveIRPermissions(it *ir.Tool, cc ToolContractConfig) ([]string, error) {
	base := append([]string(nil), it.Permissions...)
	if len(cc.Permissions) == 0 {
		return base, nil
	}
	seenConfig := map[string]bool{}
	for _, p := range cc.Permissions {
		if !validIRPermissionToken(p) || seenConfig[p] {
			return nil, fmt.Errorf("tool_contracts permissions invalid for %s", it.Name)
		}
		seenConfig[p] = true
	}
	seenBase := map[string]bool{}
	for _, p := range base {
		seenBase[p] = true
		if !seenConfig[p] {
			return nil, fmt.Errorf("tool_contracts permissions cannot drop IR permission for %s", it.Name)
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

func resolveIRTags(it *ir.Tool, cc ToolContractConfig) ([]string, error) {
	base := append([]string(nil), it.Tags...)
	if len(cc.Tags) == 0 {
		return base, nil
	}
	seenConfig := map[string]bool{}
	for _, tag := range cc.Tags {
		if seenConfig[tag] {
			return nil, fmt.Errorf("tool_contracts tags contain duplicate for %s", it.Name)
		}
		seenConfig[tag] = true
	}
	seenBase := map[string]bool{}
	for _, tag := range base {
		seenBase[tag] = true
		if !seenConfig[tag] {
			return nil, fmt.Errorf("tool_contracts tags cannot remove IR tag for %s", it.Name)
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

func resolveIRToolVersion(it *ir.Tool, cc ToolContractConfig) (string, error) {
	if it.ToolVersion != "" {
		if cc.ToolVersion == "" {
			return it.ToolVersion, nil
		}
		if cc.ToolVersion != it.ToolVersion {
			return "", fmt.Errorf("tool_contracts cannot change tool_version for %s", it.Name)
		}
		return it.ToolVersion, nil
	}
	return cc.ToolVersion, nil
}

func tightenIRContract(it *ir.Tool, cc ToolContractConfig, baseSE pb.ToolContract_SideEffect) (pb.ToolContract_SideEffect, string, error) {
	se := baseSE
	if cc.SideEffect != "" {
		override, err := parseSideEffectLabel(cc.SideEffect)
		if err != nil {
			return se, "", err
		}
		if sideEffectRank(override) < sideEffectRank(baseSE) {
			return se, "", fmt.Errorf("tool_contracts cannot relax side_effect below %s", it.SideEffect)
		}
		se = override
	}
	sens := it.Sensitivity
	if cc.Sensitivity != "" {
		if !validSensitivityLabel(cc.Sensitivity) {
			return se, "", fmt.Errorf("invalid sensitivity %q", cc.Sensitivity)
		}
		if sensitivityRank(cc.Sensitivity) < sensitivityRank(it.Sensitivity) {
			return se, "", fmt.Errorf("tool_contracts cannot lower sensitivity below %s", it.Sensitivity)
		}
		sens = cc.Sensitivity
	}
	return se, sens, nil
}
