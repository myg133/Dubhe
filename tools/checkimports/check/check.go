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

func northboundDepAllowed(dep, module string) bool {
	return under(dep, module+"/northbound") || under(dep, module+"/core/hub") || under(dep, module+"/shared") || isProtoPackage(dep, module)
}

func Evaluate(pkgs []Package, module string) []Violation {
	var out []Violation
	sort.Slice(pkgs, func(i, j int) bool { return pkgs[i].ImportPath < pkgs[j].ImportPath })
	for _, p := range pkgs {
		if !under(p.ImportPath, module) {
			continue
		}
		out = append(out, northboundViolations(p, module)...)
		out = append(out, packageViolations(p, module)...)
	}
	return out
}

func northboundViolations(p Package, module string) []Violation {
	if !under(p.ImportPath, module+"/northbound") {
		return nil
	}
	direct := p.Imports
	if len(direct) == 0 {
		direct = p.Deps
	}
	seen := map[string]bool{}
	var out []Violation
	for _, dep := range direct {
		if dep == p.ImportPath || seen[dep] || !under(dep, module) {
			continue
		}
		seen[dep] = true
		if !northboundDepAllowed(dep, module) {
			out = append(out, Violation{Kind: "dependency", Package: p.ImportPath, Detail: "northbound package may only depend on core/hub within module, found " + dep})
		}
	}
	return out
}

func packageViolations(p Package, module string) []Violation {
	selfAndDeps := make([]string, 0, len(p.Deps)+1)
	selfAndDeps = append(selfAndDeps, p.ImportPath)
	selfAndDeps = append(selfAndDeps, p.Deps...)
	seen := map[string]bool{}
	var out []Violation
	for _, dep := range selfAndDeps {
		if dep == p.ImportPath || seen[dep] || !under(dep, module) {
			continue
		}
		seen[dep] = true
		out = append(out, depViolations(p.ImportPath, dep, module)...)
	}
	return out
}

func depViolations(pkg, dep, module string) []Violation {
	var out []Violation
	if under(pkg, module+"/core") && !under(pkg, module+"/core/app") {
		if under(dep, module+"/northbound") {
			out = append(out, Violation{Kind: "dependency", Package: pkg, Detail: "core package other than core/app must not depend on " + dep})
		}
		if under(dep, module+"/core/app") {
			out = append(out, Violation{Kind: "dependency", Package: pkg, Detail: "core package must not depend on core/app, found " + dep})
		}
	}
	return append(out, layerDepViolations(pkg, dep, module)...)
}

func layerDepViolations(pkg, dep, module string) []Violation {
	switch {
	case under(pkg, module+"/core"):
		if out := forbiddenLayerDep(pkg, dep, module, "core package must not depend on ", "touchpoint", "demo", "simcloud", "scripts", "cmd", "tools"); len(out) > 0 {
			return out
		}
		return inferenceDepViolations(pkg, dep, module)
	case under(pkg, module+"/touchpoint"):
		return forbiddenLayerDep(pkg, dep, module, "touchpoint package must not depend on ", "core", "demo", "simcloud", "scripts", "cmd", "tools")
	case under(pkg, module+"/demo"):
		return forbiddenLayerDep(pkg, dep, module, "demo package must not depend on ", "core", "touchpoint", "simcloud", "scripts", "cmd", "tools")
	case under(pkg, module+"/simcloud"):
		if out := forbiddenLayerDep(pkg, dep, module, "simcloud package must not depend on ", "core", "touchpoint", "demo", "northbound", "scripts", "cmd", "tools"); len(out) > 0 {
			return out
		}
		if !under(dep, module+"/simcloud") && !under(dep, module+"/shared") {
			return []Violation{{Kind: "dependency", Package: pkg, Detail: "simcloud package may only depend on shared and simcloud within module, found " + dep}}
		}
	case under(pkg, module+"/shared"):
		if !under(dep, module+"/shared") && !isProtoPackage(dep, module) {
			return []Violation{{Kind: "dependency", Package: pkg, Detail: "shared package may only depend on proto within module, found " + dep}}
		}
	case isProtoPackage(pkg, module):
		if anyUnder(dep, module, "core", "touchpoint", "demo", "shared") {
			return []Violation{{Kind: "dependency", Package: pkg, Detail: "proto package must not depend on " + dep}}
		}
	}
	return nil
}

func forbiddenLayerDep(pkg, dep, module, prefix string, names ...string) []Violation {
	if !anyUnder(dep, module, names...) {
		return nil
	}
	return []Violation{{Kind: "dependency", Package: pkg, Detail: prefix + dep}}
}

func anyUnder(dep, module string, names ...string) bool {
	for _, name := range names {
		if under(dep, module+"/"+name) {
			return true
		}
	}
	return false
}

func inferenceDepViolations(pkg, dep, module string) []Violation {
	if !under(pkg, module+"/core/inference") {
		return nil
	}
	if dep != module+"/core/inference" && !under(dep, module+"/core/inference") && dep != module+"/core/config" {
		return []Violation{{Kind: "dependency", Package: pkg, Detail: "inference may only depend on core/config within module, found " + dep}}
	}
	return nil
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
