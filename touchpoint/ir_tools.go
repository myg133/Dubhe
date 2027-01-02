package touchpoint

import (
	"bytes"
	"context"
	"errors"
	"fmt"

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
				return fmt.Errorf("ir tool %s conflicts with existing tool", c.Name)
			}
			src := tool.Source{Kind: tool.SourceIR, Name: tool.SourceNameIR}
			entry := toolEntryFromContract(src, c, irTool.Handler(resolver), irTool.TimeoutMs)
			if rerr := reg.Register(entry); rerr != nil {
				return fmt.Errorf("tool source ir: %w", rerr)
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
	idem := it.Idempotent
	if cc.Idempotent != nil {
		idem = *cc.Idempotent
	}
	rollback := it.Rollback
	if cc.Rollback != "" {
		rollback = cc.Rollback
	}
	perms := append([]string(nil), it.Permissions...)
	if len(cc.Permissions) > 0 {
		perms = append([]string(nil), cc.Permissions...)
	}
	tags := append([]string(nil), it.Tags...)
	if len(cc.Tags) > 0 {
		tags = append([]string(nil), cc.Tags...)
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
		ToolVersion:      cc.ToolVersion,
		Tags:             tags,
	}, nil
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
