package check

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"go/scanner"
	"go/token"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

type Package struct {
	ImportPath string   `json:"ImportPath"`
	Dir        string   `json:"Dir"`
	Name       string   `json:"Name"`
	Standard   bool     `json:"Standard"`
	Imports    []string `json:"Imports"`
	Deps       []string `json:"Deps"`
}

type Violation struct {
	Kind    string
	Package string
	Path    string
	Line    int
	Col     int
	Detail  string
}

func (v Violation) String() string {
	switch v.Kind {
	case "dependency":
		return fmt.Sprintf("import-boundary: %s: %s", v.Package, v.Detail)
	case "identifier":
		return fmt.Sprintf("%s:%d:%d: NC-13 forbidden business identifier %s in core", filepath.ToSlash(v.Path), v.Line, v.Col, v.Detail)
	}
	return fmt.Sprintf("%s: %s: %s", v.Kind, v.Package, v.Detail)
}

var BannedCoreTokens = []string{
	"alerting",
	"alert-triage",
	"alert_triage",
	"alerttriage",
	"alert-poll",
	"alert_poll",
	"alertpoll",
	"get_ticket",
	"ack_ticket",
	"demo",
}

var BannedCoreExact = []string{
	"ticket_id",
	"alert_id",
}

func ModulePath(root string) (string, error) {
	f, err := os.Open(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "module ") {
			mod := strings.TrimSpace(strings.TrimPrefix(line, "module "))
			mod = strings.Trim(mod, "\"")
			if mod != "" {
				return mod, nil
			}
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("%s: module directive not found", filepath.Join(root, "go.mod"))
}

func LoadPackages(root string) ([]Package, error) {
	cmd := exec.Command("go", "list", "-deps", "-json", "./...")
	cmd.Dir = root
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("go list: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	dec := json.NewDecoder(&stdout)
	seen := map[string]bool{}
	var pkgs []Package
	for {
		var p Package
		if err := dec.Decode(&p); err != nil {
			if err == io.EOF {
				break
			}
			return nil, fmt.Errorf("decode go list output: %w", err)
		}
		if p.ImportPath == "" || seen[p.ImportPath] {
			continue
		}
		seen[p.ImportPath] = true
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}

func under(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func isProtoPackage(dep, module string) bool {
	return under(dep, module+"/proto") || under(dep, module+"/var/gen/proto")
}

func Evaluate(pkgs []Package, module string) []Violation {
	var out []Violation
	sort.Slice(pkgs, func(i, j int) bool { return pkgs[i].ImportPath < pkgs[j].ImportPath })
	for _, p := range pkgs {
		if !under(p.ImportPath, module) {
			continue
		}
		selfAndDeps := make([]string, 0, len(p.Deps)+1)
		selfAndDeps = append(selfAndDeps, p.ImportPath)
		selfAndDeps = append(selfAndDeps, p.Deps...)
		seen := map[string]bool{}
		for _, dep := range selfAndDeps {
			if dep == p.ImportPath || seen[dep] || !under(dep, module) {
				continue
			}
			seen[dep] = true
			switch {
			case under(p.ImportPath, module+"/core"):
				if under(dep, module+"/touchpoint") || under(dep, module+"/demo") || under(dep, module+"/scripts") {
					out = append(out, Violation{Kind: "dependency", Package: p.ImportPath, Detail: "core package must not depend on " + dep})
				}
				if under(p.ImportPath, module+"/core/inference") {
					if dep != module+"/core/inference" && !under(dep, module+"/core/inference") && dep != module+"/core/config" {
						out = append(out, Violation{Kind: "dependency", Package: p.ImportPath, Detail: "inference may only depend on core/config within module, found " + dep})
					}
				}
			case under(p.ImportPath, module+"/touchpoint"):
				if under(dep, module+"/core") || under(dep, module+"/demo") || under(dep, module+"/scripts") {
					out = append(out, Violation{Kind: "dependency", Package: p.ImportPath, Detail: "touchpoint package must not depend on " + dep})
				}
			case under(p.ImportPath, module+"/demo"):
				if under(dep, module+"/core") || under(dep, module+"/touchpoint") || under(dep, module+"/scripts") {
					out = append(out, Violation{Kind: "dependency", Package: p.ImportPath, Detail: "demo package must not depend on " + dep})
				}
			case under(p.ImportPath, module+"/shared"):
				if !under(dep, module+"/shared") && !isProtoPackage(dep, module) {
					out = append(out, Violation{Kind: "dependency", Package: p.ImportPath, Detail: "shared package may only depend on proto within module, found " + dep})
				}
			case isProtoPackage(p.ImportPath, module):
				if under(dep, module+"/core") || under(dep, module+"/touchpoint") || under(dep, module+"/demo") || under(dep, module+"/shared") {
					out = append(out, Violation{Kind: "dependency", Package: p.ImportPath, Detail: "proto package must not depend on " + dep})
				}
			}
		}
	}
	return out
}

func ScanCoreIdentifiers(root, module string) ([]Violation, error) {
	coreDir := filepath.Join(root, "core")
	var out []Violation
	if _, err := os.Stat(coreDir); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	err := filepath.WalkDir(coreDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" || d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}
		src, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			rel = path
		}
		fset := token.NewFileSet()
		file := fset.AddFile(path, fset.Base(), len(src))
		var s scanner.Scanner
		s.Init(file, src, func(token.Position, string) {}, scanner.ScanComments)
		for {
			pos, tok, lit := s.Scan()
			if tok == token.EOF {
				break
			}
			if tok == token.COMMENT {
				continue
			}
			if tok != token.IDENT && tok != token.STRING {
				continue
			}
			lower := strings.ToLower(lit)
			matched := ""
			for _, banned := range BannedCoreTokens {
				if strings.Contains(lower, banned) {
					matched = banned
					break
				}
			}
			if matched == "" {
				for _, banned := range BannedCoreExact {
					if tok == token.IDENT && lower == banned {
						matched = banned
						break
					}
					if tok == token.STRING && (strings.Contains(lower, `"`+banned+`"`) || strings.Contains(lower, `'`+banned+`'`)) {
						matched = banned
						break
					}
				}
			}
			if matched != "" {
				p := fset.Position(pos)
				out = append(out, Violation{
					Kind:   "identifier",
					Path:   filepath.ToSlash(rel),
					Line:   p.Line,
					Col:    p.Column,
					Detail: fmt.Sprintf("%q (token %q)", matched, lit),
				})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	_ = module
	return out, nil
}

func Run(root string) ([]Violation, int, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, 0, err
	}
	module, err := ModulePath(absRoot)
	if err != nil {
		return nil, 0, err
	}
	pkgs, err := LoadPackages(absRoot)
	if err != nil {
		return nil, 0, err
	}
	violations := Evaluate(pkgs, module)
	ids, err := ScanCoreIdentifiers(absRoot, module)
	if err != nil {
		return nil, 0, err
	}
	violations = append(violations, ids...)
	sort.SliceStable(violations, func(i, j int) bool {
		if violations[i].Kind != violations[j].Kind {
			return violations[i].Kind < violations[j].Kind
		}
		if violations[i].Path != violations[j].Path {
			return violations[i].Path < violations[j].Path
		}
		if violations[i].Line != violations[j].Line {
			return violations[i].Line < violations[j].Line
		}
		if violations[i].Package != violations[j].Package {
			return violations[i].Package < violations[j].Package
		}
		return violations[i].Detail < violations[j].Detail
	})
	count := 0
	for _, p := range pkgs {
		if under(p.ImportPath, module) {
			count++
		}
	}
	return violations, count, nil
}
