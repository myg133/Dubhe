package lint

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type Violation struct {
	Path string
	Line int
	Col  int
	Kind string
	Rule string
}

func (v Violation) String() string {
	rule := v.Rule
	if rule == "" {
		rule = "NC-01"
	}
	return fmt.Sprintf("%s:%d:%d: %s comment (%s)", filepath.ToSlash(v.Path), v.Line, v.Col, rule, v.Kind)
}

type Scope struct {
	ConstrainedExtensions []string `json:"constrained_extensions"`
	ConstrainedNames      []string `json:"constrained_names"`
	ConstrainedPrefixes   []string `json:"constrained_prefixes"`
	ExemptPaths           []string `json:"exempt_paths"`
	ExemptDirNames        []string `json:"exempt_dir_names"`
	GeneratedPaths        []string `json:"generated_paths"`
}

type FileEntry struct {
	Abs  string
	Rel  string
	Lang Lang
}

func LoadScope(path string) (Scope, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Scope{}, err
	}
	var scope Scope
	if err := json.Unmarshal(raw, &scope); err != nil {
		return Scope{}, fmt.Errorf("%s: %w", path, err)
	}
	if len(scope.ConstrainedExtensions) == 0 {
		return Scope{}, fmt.Errorf("%s: constrained_extensions is empty", path)
	}
	return scope, nil
}

type Lang string

const (
	LangGo         Lang = "go"
	LangProto      Lang = "proto"
	LangJSON       Lang = "json"
	LangYAML       Lang = "yaml"
	LangTOML       Lang = "toml"
	LangINI        Lang = "ini"
	LangJS         Lang = "js"
	LangTS         Lang = "ts"
	LangHTML       Lang = "html"
	LangCSS        Lang = "css"
	LangSCSS       Lang = "scss"
	LangShell      Lang = "shell"
	LangPowerShell Lang = "powershell"
	LangBatch      Lang = "batch"
	LangPython     Lang = "python"
	LangSQL        Lang = "sql"
	LangRust       Lang = "rust"
	LangMakefile   Lang = "makefile"
	LangDockerfile Lang = "dockerfile"
)

func DetectLang(scope Scope, name string) (Lang, bool) {
	return detectLang(scope, name)
}

func detectLang(scope Scope, name string) (Lang, bool) {
	base := filepath.Base(name)
	for _, n := range scope.ConstrainedNames {
		if base == n {
			if base == "Makefile" {
				return LangMakefile, true
			}
			if base == "Dockerfile" {
				return LangDockerfile, true
			}
		}
	}
	for _, p := range scope.ConstrainedPrefixes {
		if strings.HasPrefix(base, p) {
			if strings.HasPrefix(base, "Dockerfile.") {
				return LangDockerfile, true
			}
		}
	}
	ext := strings.ToLower(filepath.Ext(base))
	allowed := false
	for _, e := range scope.ConstrainedExtensions {
		if ext == strings.ToLower(e) {
			allowed = true
			break
		}
	}
	if !allowed {
		return "", false
	}
	switch ext {
	case ".go":
		return LangGo, true
	case ".proto":
		return LangProto, true
	case ".json":
		return LangJSON, true
	case ".yaml", ".yml":
		return LangYAML, true
	case ".toml":
		return LangTOML, true
	case ".ini", ".conf":
		return LangINI, true
	case ".js", ".mjs", ".cjs", ".jsx":
		return LangJS, true
	case ".ts", ".tsx":
		return LangTS, true
	case ".html":
		return LangHTML, true
	case ".css":
		return LangCSS, true
	case ".scss":
		return LangSCSS, true
	case ".sh", ".bash", ".zsh":
		return LangShell, true
	case ".ps1":
		return LangPowerShell, true
	case ".bat", ".cmd":
		return LangBatch, true
	case ".py":
		return LangPython, true
	case ".sql":
		return LangSQL, true
	case ".rs":
		return LangRust, true
	case ".mk":
		return LangMakefile, true
	}
	return "", false
}

func toSlashRel(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}

func isExemptPath(rel string, scope Scope) bool {
	rel = strings.TrimPrefix(rel, "./")
	for _, p := range scope.ExemptPaths {
		p = strings.TrimSuffix(strings.TrimPrefix(filepath.ToSlash(p), "./"), "/")
		if p == "" {
			continue
		}
		if rel == p || strings.HasPrefix(rel, p+"/") {
			return true
		}
	}
	return false
}

func isExemptDirName(name string, scope Scope) bool {
	for _, n := range scope.ExemptDirNames {
		if name == n {
			return true
		}
	}
	return false
}

func Discover(scope Scope, root string, includeBuild bool) ([]FileEntry, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var entries []FileEntry
	addFile := func(path string) {
		if seen[path] {
			return
		}
		lang, ok := detectLang(scope, path)
		if !ok {
			return
		}
		seen[path] = true
		entries = append(entries, FileEntry{Abs: path, Rel: toSlashRel(absRoot, path), Lang: lang})
	}
	err = filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel := toSlashRel(absRoot, path)
		if d.IsDir() {
			if rel == "." {
				return nil
			}
			if isExemptDirName(d.Name(), scope) {
				return filepath.SkipDir
			}
			if isExemptPath(rel, scope) {
				return filepath.SkipDir
			}
			return nil
		}
		if isExemptPath(rel, scope) {
			return nil
		}
		addFile(path)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if includeBuild {
		for _, gen := range scope.GeneratedPaths {
			genAbs := filepath.Join(absRoot, filepath.FromSlash(gen))
			info, statErr := os.Stat(genAbs)
			if statErr != nil || !info.IsDir() {
				continue
			}
			walkErr := filepath.WalkDir(genAbs, func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if d.IsDir() {
					if d.Name() == ".git" || isExemptDirName(d.Name(), scope) {
						return filepath.SkipDir
					}
					return nil
				}
				addFile(path)
				return nil
			})
			if walkErr != nil {
				return nil, walkErr
			}
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Rel < entries[j].Rel })
	return entries, nil
}
