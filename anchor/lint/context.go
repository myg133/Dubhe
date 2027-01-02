package lint

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type ToolContract struct {
	Permissions []string `json:"permissions"`
	Sensitivity string   `json:"sensitivity"`
	Rollback    string   `json:"rollback"`
	SideEffect  string   `json:"side_effect"`
	Idempotent  *bool    `json:"idempotent"`
}

type SourceConfig struct {
	Source   string `json:"source"`
	SchemaID string `json:"schema_id"`
}

type AnchorConfig struct {
	MCPServerName string                  `json:"mcp_server_name"`
	ToolContracts map[string]ToolContract `json:"tool_contracts"`
	Sources       []SourceConfig          `json:"sources"`
	Desktop       struct {
		Enabled          bool              `json:"enabled"`
		AllowedProcesses []json.RawMessage `json:"allowed_processes"`
		RegionLock       json.RawMessage   `json:"region_lock"`
	} `json:"desktop"`
	Skills struct {
		StoreDir string `json:"store_dir"`
	} `json:"skills"`
	Path string `json:"-"`
}

type manifest struct {
	SkillID              string            `json:"skill_id"`
	Version              string            `json:"version"`
	Name                 string            `json:"name"`
	Purpose              string            `json:"purpose"`
	Summary              string            `json:"summary"`
	Inputs               string            `json:"inputs"`
	Outputs              string            `json:"outputs"`
	SideEffects          string            `json:"side_effects"`
	System               string            `json:"system"`
	Permissions          []string          `json:"permissions"`
	Sensitivity          string            `json:"sensitivity"`
	BoundMCPServer       string            `json:"bound_mcp_server"`
	BoundTools           []string          `json:"bound_tools"`
	Category             string            `json:"category"`
	Tags                 []string          `json:"tags"`
	Triggers             []string          `json:"triggers"`
	ProcedureFile        string            `json:"procedure_file"`
	ScriptFile           string            `json:"script_file"`
	ScriptEntrypoint     string            `json:"script_entrypoint"`
	ScriptTool           string            `json:"script_tool"`
	ScriptPermissions    []string          `json:"script_permissions"`
	ScriptSideEffect     string            `json:"script_side_effect"`
	ScriptSensitivity    string            `json:"script_sensitivity"`
	ExecutionMode        string            `json:"execution_mode"`
	InternalTools        []string          `json:"internal_tools"`
	FunctionTools        []json.RawMessage `json:"function_tools"`
	AllowedActions       []string          `json:"allowed_actions"`
	ModelRef             string            `json:"model_ref"`
	AllowedProcesses     []string          `json:"allowed_processes"`
	AllowedRegions       []string          `json:"allowed_regions"`
	RegionLock           json.RawMessage   `json:"region_lock"`
	IR                   json.RawMessage   `json:"ir"`
	Status               string            `json:"status"`
	SensitivityConfirmed *bool             `json:"sensitivity_confirmed"`
	PermissionsConfirmed *bool             `json:"permissions_confirmed"`
	WhitelistConfirmed   *bool             `json:"whitelist_confirmed"`
	Confirmed            *bool             `json:"confirmed"`
}

type fileInfo struct {
	Rel  string
	Size int64
	Data []byte
}

type pkg struct {
	Dir           string
	RelDir        string
	ManifestRel   string
	HasManifest   bool
	RawManifest   []byte
	MapManifest   map[string]any
	Manifest      manifest
	ManifestErr   error
	SkillMD       []byte
	SkillMDRel    string
	ProcedureRaw  []byte
	ProcedureRel  string
	ProcedureMap  map[string]any
	ProcedureErr  error
	Files         []fileInfo
	Digest        string
	DigestErr     error
	TooLargeFiles []string
	Symlinks      []string
	NonRegular    []string
}

type evalCtx struct {
	Opts        Options
	Config      *AnchorConfig
	displayBase string
}

func discoverDirs(input string) ([]string, error) {
	abs, err := filepath.Abs(input)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		if filepath.Base(abs) != "manifest.json" {
			return nil, fmt.Errorf("%s is not a skill package directory or manifest.json", input)
		}
		return []string{filepath.Dir(abs)}, nil
	}
	if _, err := os.Stat(filepath.Join(abs, "manifest.json")); err == nil {
		return []string{abs}, nil
	}
	var dirs []string
	walkErr := filepath.WalkDir(abs, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		if _, statErr := os.Stat(filepath.Join(path, "manifest.json")); statErr == nil {
			dirs = append(dirs, path)
			return filepath.SkipDir
		}
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	sort.Strings(dirs)
	if len(dirs) == 0 {
		return nil, fmt.Errorf("no skill package (manifest.json) found under %s", input)
	}
	return dirs, nil
}

func displayBaseFor(input string) string {
	abs, err := filepath.Abs(input)
	if err != nil {
		return input
	}
	info, err := os.Stat(abs)
	if err == nil && info.IsDir() {
		if _, statErr := os.Stat(filepath.Join(abs, "manifest.json")); statErr == nil {
			return filepath.Dir(abs)
		}
		return abs
	}
	if filepath.Base(abs) == "manifest.json" {
		pkgDir := filepath.Dir(abs)
		return filepath.Dir(pkgDir)
	}
	return filepath.Dir(abs)
}

func loadConfig(explicit string, targetDir string) (*AnchorConfig, string) {
	candidates := []string{}
	if explicit != "" {
		candidates = append(candidates, explicit)
	} else {
		candidates = append(candidates,
			filepath.Join(targetDir, "touchpoint.json"),
			filepath.Join(targetDir, "deploy", "touchpoint.json"),
			filepath.Join(targetDir, "..", "touchpoint.json"),
			filepath.Join(targetDir, "..", "..", "touchpoint.json"),
		)
	}
	for _, c := range candidates {
		raw, err := os.ReadFile(c)
		if err != nil {
			continue
		}
		var cfg AnchorConfig
		if err := json.Unmarshal(raw, &cfg); err != nil {
			continue
		}
		abs, _ := filepath.Abs(c)
		cfg.Path = abs
		return &cfg, abs
	}
	return nil, ""
}

func loadManifestData(p *pkg) {
	raw, err := os.ReadFile(filepath.Join(p.Dir, "manifest.json"))
	if err != nil {
		p.ManifestErr = err
		return
	}
	p.HasManifest = true
	p.RawManifest = raw
	if uerr := json.Unmarshal(raw, &p.MapManifest); uerr != nil {
		p.ManifestErr = uerr
	}
	if merr := json.Unmarshal(raw, &p.Manifest); merr != nil && p.ManifestErr == nil {
		p.ManifestErr = merr
	}
}

func loadSkillMD(p *pkg) {
	if skillMD, err := os.ReadFile(filepath.Join(p.Dir, "SKILL.md")); err == nil {
		p.SkillMD = skillMD
		p.SkillMDRel = "SKILL.md"
	}
}

func loadProcedureData(p *pkg) {
	procFile := strings.TrimSpace(p.Manifest.ProcedureFile)
	if procFile == "" {
		if _, err := os.Stat(filepath.Join(p.Dir, "procedure.json")); err == nil {
			procFile = "procedure.json"
		}
	}
	if procFile == "" {
		return
	}
	clean := filepath.Clean(filepath.FromSlash(procFile))
	if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return
	}
	p.ProcedureRel = filepath.ToSlash(clean)
	data, err := os.ReadFile(filepath.Join(p.Dir, clean))
	if err != nil {
		p.ProcedureErr = err
		return
	}
	p.ProcedureRaw = data
	if jerr := json.Unmarshal(data, &p.ProcedureMap); jerr != nil {
		p.ProcedureErr = jerr
	}
}

func loadPackage(dir string) *pkg {
	p := &pkg{Dir: dir}
	loadManifestData(p)
	loadSkillMD(p)
	loadProcedureData(p)
	p.Files, p.Digest, p.DigestErr, p.Symlinks, p.NonRegular, p.TooLargeFiles = collectFiles(dir)
	return p
}

func collectFiles(dir string) ([]fileInfo, string, error, []string, []string, []string) {
	var files []fileInfo
	var digests []*pb.FileDigest
	var symlinks, nonRegular, tooLarge []string
	walkErr := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(dir, path)
		if rerr != nil {
			return rerr
		}
		rel = filepath.ToSlash(rel)
		info, ierr := d.Info()
		if ierr != nil {
			return ierr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			symlinks = append(symlinks, rel)
			return nil
		}
		if !info.Mode().IsRegular() {
			nonRegular = append(nonRegular, rel)
			return nil
		}
		if info.Size() > 4<<20 {
			tooLarge = append(tooLarge, rel)
		}
		data, derr := os.ReadFile(path)
		if derr != nil {
			return derr
		}
		files = append(files, fileInfo{Rel: rel, Size: info.Size(), Data: data})
		digests = append(digests, &pb.FileDigest{Path: rel, Sha256: sign.FileSHA256Hex(data), Size: int64(len(data))})
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return files[i].Rel < files[j].Rel })
	if walkErr != nil {
		return files, "", walkErr, symlinks, nonRegular, tooLarge
	}
	return files, sign.PackageDigest(digests), nil, symlinks, nonRegular, tooLarge
}

func (p *pkg) relPath(e *evalCtx, file string) string {
	rel, err := filepath.Rel(e.displayBase, filepath.Join(p.Dir, filepath.FromSlash(file)))
	if err != nil {
		return file
	}
	return filepath.ToSlash(rel)
}

func (p *pkg) displayRel(e *evalCtx) string {
	rel, err := filepath.Rel(e.displayBase, p.Dir)
	if err != nil {
		return filepath.ToSlash(p.Dir)
	}
	if rel == "." {
		return filepath.Base(p.Dir)
	}
	return filepath.ToSlash(rel)
}

func boolField(m map[string]any, key string) (bool, bool) {
	if m == nil {
		return false, false
	}
	v, ok := m[key]
	if !ok {
		return false, false
	}
	switch t := v.(type) {
	case bool:
		return t, true
	case string:
		if strings.EqualFold(strings.TrimSpace(t), "false") {
			return false, true
		}
		if strings.EqualFold(strings.TrimSpace(t), "true") {
			return true, true
		}
	}
	return false, false
}

func manifestParseErrOutcome(p *pkg, e *evalCtx) RuleOutcome {
	if p.ManifestErr != nil {
		return failOutcome("manifest.json unreadable or invalid JSON: "+p.ManifestErr.Error(), p.relPath(e, "manifest.json"), 0, "fix manifest.json JSON syntax")
	}
	if !p.HasManifest {
		return failOutcome("manifest.json missing", p.relPath(e, "manifest.json"), 0, "add manifest.json")
	}
	return RuleOutcome{Passed: true}
}
