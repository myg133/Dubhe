package touchpoint

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"

	"agentos/anchor/loopcheck"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

var toolVersionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-((0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(\.(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*))?(\+([0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*))?$`)

func validMetadataToken(s string) bool {
	if s == "" {
		return false
	}
	n := 0
	for _, r := range s {
		n++
		if n > 64 {
			return false
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			continue
		}
		if n == 1 || (r != '.' && r != '_' && r != ':' && r != '-') {
			return false
		}
	}
	return n > 0
}

func validateMetadataList(field string, values []string) error {
	if len(values) > 32 {
		return fmt.Errorf("%s exceeds 32 entries", field)
	}
	for _, v := range values {
		if !validMetadataToken(v) {
			return fmt.Errorf("%s contains invalid value %q", field, v)
		}
	}
	return nil
}

func validateSkillMetadata(mf SkillManifest, dir string) error {
	if mf.Category != "" && !validMetadataToken(mf.Category) {
		return fmt.Errorf("category %q is invalid", mf.Category)
	}
	if err := validateMetadataList("tags", mf.Tags); err != nil {
		return err
	}
	if err := validateMetadataList("triggers", mf.Triggers); err != nil {
		return err
	}
	if err := validateSkillLoopManifest(mf, dir); err != nil {
		return fmt.Errorf("execution contract: %w", err)
	}
	return nil
}

func validateToolMetadata(toolVersion string, tags []string) error {
	if toolVersion != "" && (len(toolVersion) > 64 || !toolVersionPattern.MatchString(toolVersion)) {
		return fmt.Errorf("tool_version %q is not valid semver", toolVersion)
	}
	return validateMetadataList("tags", tags)
}

type SkillManifest struct {
	SkillID           string                 `json:"skill_id"`
	Version           string                 `json:"version"`
	Name              string                 `json:"name"`
	Purpose           string                 `json:"purpose"`
	Summary           string                 `json:"summary"`
	Inputs            string                 `json:"inputs"`
	Outputs           string                 `json:"outputs"`
	SideEffects       string                 `json:"side_effects"`
	System            string                 `json:"system"`
	Permissions       []string               `json:"permissions"`
	Sensitivity       string                 `json:"sensitivity"`
	BoundMCPServer    string                 `json:"bound_mcp_server"`
	BoundTools        []string               `json:"bound_tools"`
	Category          string                 `json:"category,omitempty"`
	Tags              []string               `json:"tags,omitempty"`
	Triggers          []string               `json:"triggers,omitempty"`
	ProcedureFile     string                 `json:"procedure_file"`
	ScriptFile        string                 `json:"script_file,omitempty"`
	ScriptEntrypoint  string                 `json:"script_entrypoint,omitempty"`
	ScriptTool        string                 `json:"script_tool,omitempty"`
	ScriptPermissions []string               `json:"script_permissions,omitempty"`
	ScriptSideEffect  string                 `json:"script_side_effect,omitempty"`
	ScriptSensitivity string                 `json:"script_sensitivity,omitempty"`
	ExecutionMode     string                 `json:"execution_mode,omitempty"`
	InternalTools     []string               `json:"internal_tools,omitempty"`
	FunctionTools     []FunctionToolManifest `json:"function_tools,omitempty"`
	AllowedActions    []string               `json:"allowed_actions,omitempty"`
	ModelRef          string                 `json:"model_ref,omitempty"`
	AllowedProcesses  []string               `json:"allowed_processes,omitempty"`
	AllowedRegions    []string               `json:"allowed_regions,omitempty"`
	RegionLock        json.RawMessage        `json:"region_lock,omitempty"`
	IR                json.RawMessage        `json:"ir,omitempty"`
}

type BoundsHintManifest = loopcheck.BoundsHintManifest

type FunctionToolManifest = loopcheck.FunctionToolManifest

type SkillPackage struct {
	Manifest      SkillManifest
	Files         []*pb.FileDigest
	Content       string
	ProcedureJSON string
	Script        []byte
	Digest        string
	Dir           string
}

type ScriptPackage struct {
	SkillID     string
	Version     string
	ToolName    string
	Entrypoint  string
	Permissions []string
	Sensitivity string
	SideEffect  string
	Wasm        []byte
}

type SkillManager struct {
	kp       *sign.KeyPair
	storeDir string

	mu       sync.RWMutex
	versions map[string]map[string]*SkillPackage
	current  map[string]string
}

func NewSkillManager(kp *sign.KeyPair, storeDir string) *SkillManager {
	return &SkillManager{
		kp:       kp,
		storeDir: storeDir,
		versions: map[string]map[string]*SkillPackage{},
		current:  map[string]string{},
	}
}

type skillManagerSnapshot struct {
	versions map[string]map[string]*SkillPackage
	current  map[string]string
}

func (m *SkillManager) snapshot() skillManagerSnapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := skillManagerSnapshot{versions: map[string]map[string]*SkillPackage{}, current: map[string]string{}}
	for id, vers := range m.versions {
		cp := map[string]*SkillPackage{}
		for v, pkg := range vers {
			cp[v] = pkg
		}
		s.versions[id] = cp
	}
	for id, v := range m.current {
		s.current[id] = v
	}
	return s
}

func (m *SkillManager) restore(s skillManagerSnapshot) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.versions = s.versions
	m.current = s.current
}

func (m *SkillManager) CurrentPackages() []*SkillPackage {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := make([]string, 0, len(m.current))
	for id := range m.current {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]*SkillPackage, 0, len(ids))
	for _, id := range ids {
		ver := m.current[id]
		if pkg := m.versions[id][ver]; pkg != nil {
			out = append(out, pkg)
		}
	}
	return out
}

func (m *SkillManager) LoadFromSource(srcDir string, current map[string]string) error {
	return m.LoadFromSourceChecked(srcDir, current, nil)
}

func (m *SkillManager) LoadFromSourceChecked(srcDir string, current map[string]string, check func(*SkillPackage) error) error {
	if err := m.syncSourceToStore(srcDir); err != nil {
		return err
	}
	loaded, exists, err := m.loadStorePackages(check)
	if err != nil || !exists {
		return err
	}
	return m.commitLoadedPackages(loaded, current)
}

func (m *SkillManager) syncSourceToStore(srcDir string) error {
	if srcDir == "" {
		return os.MkdirAll(m.storeDir, 0o755)
	}
	if err := os.MkdirAll(m.storeDir, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read skill source dir %s: %w", srcDir, err)
	}
	for _, skillEnt := range entries {
		if !skillEnt.IsDir() {
			continue
		}
		if err := m.installSkillSourceDir(srcDir, skillEnt.Name()); err != nil {
			return err
		}
	}
	return nil
}

func (m *SkillManager) installSkillSourceDir(srcDir, skillID string) error {
	verEntries, err := os.ReadDir(filepath.Join(srcDir, skillID))
	if err != nil {
		return err
	}
	for _, verEnt := range verEntries {
		if !verEnt.IsDir() {
			continue
		}
		version := verEnt.Name()
		target := filepath.Join(m.storeDir, skillID, version)
		if _, err := os.Stat(target); err == nil {
			continue
		}
		source := filepath.Join(srcDir, skillID, version)
		if ok, err := materializePackVersion(source, skillID, version, target); err != nil {
			return fmt.Errorf("install skill %s@%s: %w", skillID, version, err)
		} else if ok {
			continue
		}
		if err := copyDir(source, target); err != nil {
			_ = os.RemoveAll(target)
			return fmt.Errorf("install skill %s@%s: %w", skillID, version, err)
		}
	}
	return nil
}

func (m *SkillManager) loadStorePackages(check func(*SkillPackage) error) (map[string]map[string]*SkillPackage, bool, error) {
	loaded := map[string]map[string]*SkillPackage{}
	skillDirs, err := os.ReadDir(m.storeDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	for _, se := range skillDirs {
		if !se.IsDir() {
			continue
		}
		if err := m.loadSkillVersions(se.Name(), check, loaded); err != nil {
			return nil, false, err
		}
	}
	return loaded, true, nil
}

func (m *SkillManager) loadSkillVersions(skillID string, check func(*SkillPackage) error, loaded map[string]map[string]*SkillPackage) error {
	verDirs, err := os.ReadDir(filepath.Join(m.storeDir, skillID))
	if err != nil {
		return err
	}
	for _, ve := range verDirs {
		if !ve.IsDir() {
			continue
		}
		pkg, err := m.loadCheckedPackage(skillID, ve.Name(), check)
		if err != nil {
			return err
		}
		if loaded[skillID] == nil {
			loaded[skillID] = map[string]*SkillPackage{}
		}
		loaded[skillID][ve.Name()] = pkg
	}
	return nil
}

func (m *SkillManager) loadCheckedPackage(skillID, version string, check func(*SkillPackage) error) (*SkillPackage, error) {
	pkg, err := loadPackage(filepath.Join(m.storeDir, skillID, version))
	if err != nil {
		return nil, fmt.Errorf("load skill %s@%s: %w", skillID, version, err)
	}
	if pkg.Manifest.SkillID != skillID || pkg.Manifest.Version != version {
		return nil, fmt.Errorf("skill package %s@%s: manifest id/version mismatch (%s@%s)", skillID, version, pkg.Manifest.SkillID, pkg.Manifest.Version)
	}
	if check != nil {
		if cerr := check(pkg); cerr != nil {
			return nil, fmt.Errorf("skill %s@%s: %w", skillID, version, cerr)
		}
	}
	return pkg, nil
}

func (m *SkillManager) commitLoadedPackages(loaded map[string]map[string]*SkillPackage, current map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.versions = loaded
	m.current = map[string]string{}
	for skillID, ver := range current {
		if _, ok := loaded[skillID]; !ok {
			return fmt.Errorf("current skill %s not found in store", skillID)
		}
		if _, ok := loaded[skillID][ver]; !ok {
			return fmt.Errorf("current version %s@%s not found in store", skillID, ver)
		}
		m.current[skillID] = ver
	}
	for skillID, vers := range loaded {
		if _, ok := m.current[skillID]; ok {
			continue
		}
		if len(vers) == 1 {
			for v := range vers {
				m.current[skillID] = v
			}
		}
	}
	return nil
}

func resolveWithinDir(dir, relPath, suffix string) (string, error) {
	rel := filepath.Clean(filepath.FromSlash(strings.TrimSpace(relPath)))
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("escapes skill package")
	}
	if suffix != "" && !strings.HasSuffix(rel, suffix) {
		return "", fmt.Errorf("must have %s suffix", suffix)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	realDir, err := filepath.EvalSymlinks(absDir)
	if err != nil {
		return "", err
	}
	realTarget, err := filepath.EvalSymlinks(filepath.Join(realDir, rel))
	if err != nil {
		return "", err
	}
	relCheck, err := filepath.Rel(realDir, realTarget)
	if err != nil || relCheck == "." || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("escapes skill package")
	}
	return realTarget, nil
}

func loadPackage(dir string) (*SkillPackage, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("read manifest.json: %w", err)
	}
	var mf SkillManifest
	if err := json.Unmarshal(raw, &mf); err != nil {
		return nil, fmt.Errorf("parse manifest.json: %w", err)
	}
	if mf.SkillID == "" || mf.Version == "" || len(mf.BoundTools) == 0 {
		return nil, fmt.Errorf("manifest.json missing skill_id/version/bound_tools")
	}
	if err := validateSkillMetadata(mf, dir); err != nil {
		return nil, fmt.Errorf("manifest.json metadata: %w", err)
	}
	content, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		return nil, fmt.Errorf("read SKILL.md: %w", err)
	}
	procFile := strings.TrimSpace(mf.ProcedureFile)
	var proc []byte
	if procFile != "" {
		target, rerr := resolveWithinDir(dir, procFile, "")
		if rerr != nil {
			return nil, fmt.Errorf("procedure_file %s: %w", procFile, rerr)
		}
		proc, err = os.ReadFile(target)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", procFile, err)
		}
	} else {
		target, rerr := resolveWithinDir(dir, "procedure.json", "")
		if rerr != nil {
			if !errors.Is(rerr, os.ErrNotExist) {
				return nil, fmt.Errorf("procedure.json: %w", rerr)
			}
			proc = nil
		} else {
			proc, err = os.ReadFile(target)
			if err != nil {
				if !os.IsNotExist(err) {
					return nil, fmt.Errorf("read procedure.json: %w", err)
				}
				proc = nil
			}
		}
	}

	var scriptBytes []byte
	if strings.TrimSpace(mf.ScriptFile) != "" {
		if mf.ScriptTool == "" {
			mf.ScriptTool = "skill." + mf.SkillID
		}
		if mf.ScriptEntrypoint == "" {
			mf.ScriptEntrypoint = "run"
		}
		if mf.ScriptSideEffect == "" {
			mf.ScriptSideEffect = "read_only"
		}
		if len(mf.ScriptPermissions) == 0 {
			mf.ScriptPermissions = append([]string(nil), mf.Permissions...)
		}
		if mf.ScriptSensitivity == "" {
			mf.ScriptSensitivity = mf.Sensitivity
		}
		hasTool := false
		for _, bt := range mf.BoundTools {
			if bt == mf.ScriptTool {
				hasTool = true
				break
			}
		}
		if !hasTool {
			mf.BoundTools = append(mf.BoundTools, mf.ScriptTool)
		}
		target, rerr := resolveWithinDir(dir, mf.ScriptFile, ".wasm")
		if rerr != nil {
			return nil, fmt.Errorf("script_file %s: %w", mf.ScriptFile, rerr)
		}
		scriptBytes, err = os.ReadFile(target)
		if err != nil {
			return nil, fmt.Errorf("read script file %s: %w", mf.ScriptFile, err)
		}
		if len(scriptBytes) == 0 || len(scriptBytes) > 4<<20 {
			return nil, fmt.Errorf("script file %s size invalid", mf.ScriptFile)
		}
	}

	var files []*pb.FileDigest
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if !d.Type().IsRegular() {
			return fmt.Errorf("skill package entry %s is not a regular file", rel)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files = append(files, &pb.FileDigest{Path: rel, Sha256: sign.FileSHA256Hex(data), Size: int64(len(data))})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return &SkillPackage{
		Manifest:      mf,
		Files:         files,
		Content:       string(content),
		ProcedureJSON: string(proc),
		Script:        scriptBytes,
		Digest:        sign.PackageDigest(files),
		Dir:           dir,
	}, nil
}

func scriptPackageFrom(pkg *SkillPackage) ScriptPackage {
	mf := pkg.Manifest
	return ScriptPackage{
		SkillID: mf.SkillID, Version: mf.Version, ToolName: mf.ScriptTool, Entrypoint: mf.ScriptEntrypoint,
		Permissions: append([]string(nil), mf.ScriptPermissions...), Sensitivity: mf.ScriptSensitivity,
		SideEffect: mf.ScriptSideEffect, Wasm: append([]byte(nil), pkg.Script...),
	}
}

func (m *SkillManager) Scripts() []ScriptPackage {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []ScriptPackage{}
	for skillID, ver := range m.current {
		pkg := m.versions[skillID][ver]
		if pkg != nil && len(pkg.Script) > 0 {
			out = append(out, scriptPackageFrom(pkg))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ToolName < out[j].ToolName })
	return out
}

func (m *SkillManager) packageFor(skillID string) *SkillPackage {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ver, ok := m.current[skillID]
	if !ok {
		return nil
	}
	return m.versions[skillID][ver]
}

func (m *SkillManager) AllScripts() []ScriptPackage {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []ScriptPackage{}
	for _, vers := range m.versions {
		for _, pkg := range vers {
			if pkg != nil && len(pkg.Script) > 0 {
				out = append(out, scriptPackageFrom(pkg))
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ToolName == out[j].ToolName {
			return out[i].Version < out[j].Version
		}
		return out[i].ToolName < out[j].ToolName
	})
	return out
}

func (m *SkillManager) ValidateScripts(ctx context.Context, sb *Sandbox) error {
	if sb == nil {
		return nil
	}
	for _, sp := range m.AllScripts() {
		if err := sb.Validate(ctx, sp.Wasm); err != nil {
			return fmt.Errorf("skill %s@%s script: %w", sp.SkillID, sp.Version, err)
		}
	}
	return nil
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("skill package entry %s is not a regular file", filepath.ToSlash(rel))
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}

func (m *SkillManager) lookup(skillID, version string) (*SkillPackage, bool, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cur, ok := m.current[skillID]
	if !ok {
		return nil, false, false
	}
	if version == "" {
		version = cur
	}
	pkg := m.versions[skillID][version]
	if pkg == nil {
		return nil, false, false
	}
	return pkg, version != cur, true
}

func (m *SkillManager) history(skillID, currentVersion string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []string
	for v := range m.versions[skillID] {
		if v != currentVersion {
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

func (m *SkillManager) Index() []*pb.SkillIndex {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := make([]string, 0, len(m.current))
	for id := range m.current {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]*pb.SkillIndex, 0, len(ids))
	for _, id := range ids {
		cur := m.current[id]
		pkg := m.versions[id][cur]
		if pkg == nil {
			continue
		}
		mf := pkg.Manifest
		out = append(out, &pb.SkillIndex{
			SkillId:         mf.SkillID,
			Name:            mf.Name,
			Version:         mf.Version,
			Purpose:         mf.Purpose,
			System:          mf.System,
			Permissions:     append([]string(nil), mf.Permissions...),
			Sensitivity:     mf.Sensitivity,
			BoundMcpServer:  mf.BoundMCPServer,
			BoundTools:      effectiveBoundTools(mf),
			Digest:          pkg.Digest,
			HistoryVersions: m.history(id, cur),
			Category:        mf.Category,
			Tags:            append([]string(nil), mf.Tags...),
			Triggers:        append([]string(nil), mf.Triggers...),
			ExecutionMode:   mf.ExecutionMode,
			FunctionTools:   functionToolProtos(mf),
		})
	}
	return out
}

func (m *SkillManager) Describe(requestID, skillID, version string) *pb.SkillSummary {
	summary := &pb.SkillSummary{RequestId: requestID, SkillId: skillID, Version: version}
	pkg, historical, ok := m.lookup(skillID, version)
	if !ok {
		summary.Found = false
		summary.Error = fmt.Sprintf("skill %s@%s not found", skillID, version)
		_ = sign.SignSkillSummary(m.kp, summary)
		return summary
	}
	mf := pkg.Manifest
	summary.Version = mf.Version
	summary.Found = true
	summary.Summary = mf.Summary
	summary.Inputs = mf.Inputs
	summary.Outputs = mf.Outputs
	summary.SideEffects = mf.SideEffects
	summary.BoundMcpServer = mf.BoundMCPServer
	summary.BoundTools = effectiveBoundTools(mf)
	summary.Digest = pkg.Digest
	summary.HistoryVersions = m.history(skillID, mf.Version)
	summary.System = mf.System
	summary.Permissions = append([]string(nil), mf.Permissions...)
	summary.Sensitivity = mf.Sensitivity
	summary.Category = mf.Category
	summary.Tags = append([]string(nil), mf.Tags...)
	summary.Triggers = append([]string(nil), mf.Triggers...)
	summary.ExecutionMode = mf.ExecutionMode
	summary.FunctionTools = functionToolProtos(mf)
	summary.EvidenceTypes = append([]string(nil), evidenceTypes(mf)...)
	if historical {
		summary.Summary += "（历史版本）"
	}
	_ = sign.SignSkillSummary(m.kp, summary)
	return summary
}

func (m *SkillManager) Fetch(requestID, skillID, version, expectedDigest string, tools map[string]*pb.ToolSchema) *pb.SkillDocument {
	doc := &pb.SkillDocument{RequestId: requestID, SkillId: skillID, Version: version}
	pkg, historical, ok := m.lookup(skillID, version)
	if !ok {
		doc.Found = false
		doc.Error = fmt.Sprintf("skill %s@%s not found", skillID, version)
		_ = sign.SignSkillDocument(m.kp, doc)
		return doc
	}
	if expectedDigest != "" && expectedDigest != pkg.Digest {
		doc.Found = false
		doc.Error = fmt.Sprintf("digest mismatch: expected %s, touchpoint has %s", expectedDigest, pkg.Digest)
		_ = sign.SignSkillDocument(m.kp, doc)
		return doc
	}
	mf := pkg.Manifest
	doc.Version = mf.Version
	doc.Found = true
	doc.Content = pkg.Content
	doc.ProcedureJson = pkg.ProcedureJSON
	if mf.ExecutionMode == "bounded_loop" {
		doc.Content = mf.Summary
		doc.ProcedureJson = ""
	}
	doc.FileDigests = pkg.Files
	doc.Digest = pkg.Digest
	doc.IsHistorical = historical
	doc.ExecutionMode = mf.ExecutionMode
	doc.FunctionTools = functionToolProtos(mf)
	doc.EvidenceTypes = append([]string(nil), evidenceTypes(mf)...)
	effective := effectiveBoundTools(mf)
	doc.Tools = make([]*pb.ToolSchema, 0, len(effective))
	toolNames := append([]string(nil), effective...)
	sort.Strings(toolNames)
	for _, tn := range toolNames {
		if ts, ok := tools[tn]; ok {
			doc.Tools = append(doc.Tools, ts)
		}
	}
	_ = sign.SignSkillDocument(m.kp, doc)
	return doc
}

func (m *SkillManager) CurrentManifests() []SkillManifest {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := make([]string, 0, len(m.current))
	for id := range m.current {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]SkillManifest, 0, len(ids))
	for _, id := range ids {
		pkg := m.versions[id][m.current[id]]
		if pkg != nil {
			out = append(out, pkg.Manifest)
		}
	}
	return out
}

func (m *SkillManager) ManifestBySkillID(skillID string) (SkillManifest, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ver, ok := m.current[skillID]
	if !ok {
		return SkillManifest{}, false
	}
	pkg := m.versions[skillID][ver]
	if pkg == nil {
		return SkillManifest{}, false
	}
	return pkg.Manifest, true
}

func (m *SkillManager) Versions(skillID string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []string
	for v := range m.versions[skillID] {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func (m *SkillManager) CurrentVersion(skillID string) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.current[skillID]
	return v, ok
}

func (m *SkillManager) PruneHistory(nowMs, retentionDays int64, allow bool) ([]string, error) {
	if !allow || retentionDays < 0 || m.storeDir == "" {
		return nil, nil
	}
	cutoff := nowMs - retentionDays*86_400_000
	skillDirs, err := os.ReadDir(m.storeDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	m.mu.RLock()
	current := map[string]string{}
	for k, v := range m.current {
		current[k] = v
	}
	m.mu.RUnlock()
	var removed []string
	for _, se := range skillDirs {
		if !se.IsDir() {
			continue
		}
		skillID := se.Name()
		cur := current[skillID]
		verDirs, err := os.ReadDir(filepath.Join(m.storeDir, skillID))
		if err != nil {
			continue
		}
		for _, ve := range verDirs {
			if !ve.IsDir() {
				continue
			}
			version := ve.Name()
			if version == cur {
				continue
			}
			info, err := ve.Info()
			if err != nil {
				continue
			}
			if info.ModTime().UnixMilli() > cutoff {
				continue
			}
			dir := filepath.Join(m.storeDir, skillID, version)
			if err := os.RemoveAll(dir); err != nil {
				return removed, err
			}
			removed = append(removed, skillID+"@"+version)
			m.mu.Lock()
			if m.versions[skillID] != nil {
				delete(m.versions[skillID], version)
			}
			m.mu.Unlock()
		}
	}
	return removed, nil
}

var _ = strings.TrimSpace
