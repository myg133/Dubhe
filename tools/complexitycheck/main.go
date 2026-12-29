package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	cyclomaticLimit = 15
	cognitiveLimit  = 20
	toolChunkSize   = 80
)

type toolLock struct {
	Version      string `json:"version"`
	Module       string `json:"module"`
	SourceURL    string `json:"source_url"`
	SourceSHA256 string `json:"source_sha256"`
	Package      string `json:"package"`
}

type lockFile struct {
	Tools map[string]toolLock `json:"tools"`
}

type localTool struct {
	Path         string `json:"path"`
	Version      string `json:"version"`
	SourceSHA256 string `json:"source_sha256"`
	SHA256       string `json:"sha256"`
}

type localManifest struct {
	Platform  string               `json:"platform"`
	GoVersion string               `json:"go_version"`
	Tools     map[string]localTool `json:"tools"`
}

type baselineEntry struct {
	File       string `json:"file"`
	Package    string `json:"package"`
	Function   string `json:"function"`
	Cyclomatic int    `json:"cyclomatic"`
	Cognitive  int    `json:"cognitive"`
}

type baselineFile struct {
	Entries []baselineEntry `json:"entries"`
}

type functionMetric struct {
	File       string
	Line       int
	Package    string
	Function   string
	Cyclomatic int
	Cognitive  int
}

var statPattern = regexp.MustCompile(`^(\d+)\s+(\S+)\s+(\S+)\s+(.+):(\d+):(\d+)$`)

var skippedDirs = map[string]bool{
	".git":         true,
	".tools":       true,
	".worktrees":   true,
	"bin":          true,
	"docs":         true,
	"node_modules": true,
	"testdata":     true,
	"third_party":  true,
	"var":          true,
	"vendor":       true,
}

func main() {
	os.Exit(run())
}

func run() int {
	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "complexitycheck:", err)
		return 2
	}
	lock, err := loadLock(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "complexitycheck:", err)
		return 2
	}
	manifest, err := loadManifest(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "complexitycheck:", err)
		return 2
	}
	binaries, err := verifyTools(root, lock, manifest)
	if err != nil {
		fmt.Fprintln(os.Stderr, "complexitycheck:", err)
		return 2
	}
	baseline, err := loadBaseline(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "complexitycheck:", err)
		return 2
	}
	files, err := collectGoFiles(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "complexitycheck:", err)
		return 2
	}
	metrics, err := scanFunctions(root, binaries, files)
	if err != nil {
		fmt.Fprintln(os.Stderr, "complexitycheck:", err)
		return 2
	}
	violations := evaluate(root, metrics, baseline)
	if len(violations) > 0 {
		for _, v := range violations {
			fmt.Println(v)
		}
		fmt.Fprintf(os.Stderr, "complexitycheck: %d violation(s) over cyclomatic<=%d cognitive<=%d (baseline=%d)\n", len(violations), cyclomaticLimit, cognitiveLimit, len(baseline))
		return 1
	}
	fmt.Printf("complexitycheck: ok (%d functions, cyclomatic<=%d cognitive<=%d, baseline=%d)\n", len(metrics), cyclomaticLimit, cognitiveLimit, len(baseline))
	return 0
}

func loadLock(root string) (lockFile, error) {
	path := filepath.Join(root, "tools", "complexitycheck", "toolchain.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return lockFile{}, fmt.Errorf("read %s: %w", path, err)
	}
	var lock lockFile
	if err := json.Unmarshal(raw, &lock); err != nil {
		return lockFile{}, fmt.Errorf("parse %s: %w", path, err)
	}
	for _, name := range []string{"gocyclo", "gocognit"} {
		if _, ok := lock.Tools[name]; !ok {
			return lockFile{}, fmt.Errorf("%s missing tool %s", path, name)
		}
	}
	return lock, nil
}

func loadManifest(root string) (localManifest, error) {
	path := filepath.Join(root, ".tools", "complexity", "toolchain.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return localManifest{}, fmt.Errorf("read %s: %w; run go run ./scripts/fetch-complexity", path, err)
	}
	var m localManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return localManifest{}, fmt.Errorf("parse %s: %w", path, err)
	}
	return m, nil
}

func verifyTools(root string, lock lockFile, manifest localManifest) (map[string]string, error) {
	out := map[string]string{}
	for name, lt := range lock.Tools {
		local, ok := manifest.Tools[name]
		if !ok {
			return nil, fmt.Errorf("manifest missing %s; run go run ./scripts/fetch-complexity", name)
		}
		if local.Version != lt.Version {
			return nil, fmt.Errorf("%s version mismatch: manifest %q lock %q; run go run ./scripts/fetch-complexity", name, local.Version, lt.Version)
		}
		if !strings.EqualFold(local.SourceSHA256, lt.SourceSHA256) {
			return nil, fmt.Errorf("%s source sha256 mismatch with lock; run go run ./scripts/fetch-complexity", name)
		}
		bin := filepath.Join(root, filepath.FromSlash(local.Path))
		sum, err := fileSHA256(bin)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w; run go run ./scripts/fetch-complexity", bin, err)
		}
		if !strings.EqualFold(sum, local.SHA256) {
			return nil, fmt.Errorf("%s binary sha256 mismatch at %s; run go run ./scripts/fetch-complexity", name, bin)
		}
		out[name] = bin
	}
	return out, nil
}

func loadBaseline(root string) ([]baselineEntry, error) {
	path := filepath.Join(root, "tools", "complexitycheck", "baseline.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var bf baselineFile
	if err := json.Unmarshal(raw, &bf); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	seen := map[string]bool{}
	for _, e := range bf.Entries {
		if e.File == "" || e.Package == "" || e.Function == "" {
			return nil, fmt.Errorf("%s has incomplete entry", path)
		}
		if e.Cyclomatic < 1 || e.Cognitive < 0 {
			return nil, fmt.Errorf("%s has invalid metrics for %s.%s", path, e.Package, e.Function)
		}
		key := entryKey(e.File, e.Package, e.Function)
		if seen[key] {
			return nil, fmt.Errorf("%s has duplicate entry %s", path, key)
		}
		seen[key] = true
	}
	return bf.Entries, nil
}

func entryKey(file, pkg, fn string) string {
	return file + "|" + pkg + "|" + fn
}

func collectGoFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path == root {
				return nil
			}
			name := d.Name()
			if skippedDirs[name] || strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	if len(files) == 0 {
		return nil, fmt.Errorf("no non-test Go files found")
	}
	return files, nil
}

func scanFunctions(root string, binaries map[string]string, files []string) (map[string]*functionMetric, error) {
	metrics := map[string]*functionMetric{}
	if err := runTool(root, "gocyclo", binaries["gocyclo"], files, false, metrics); err != nil {
		return nil, err
	}
	if err := runTool(root, "gocognit", binaries["gocognit"], files, true, metrics); err != nil {
		return nil, err
	}
	return metrics, nil
}

func runTool(root, name, bin string, files []string, cognitive bool, metrics map[string]*functionMetric) error {
	for start := 0; start < len(files); start += toolChunkSize {
		end := start + toolChunkSize
		if end > len(files) {
			end = len(files)
		}
		args := append([]string{}, files[start:end]...)
		cmd := exec.Command(bin, args...)
		cmd.Dir = root
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return fmt.Errorf("%s failed: %v: %s", name, err, strings.TrimSpace(stderr.String()))
		}
		if err := parseStats(root, name, out, cognitive, metrics); err != nil {
			return err
		}
	}
	return nil
}

func parseStats(root, tool string, out []byte, cognitive bool, metrics map[string]*functionMetric) error {
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		m := statPattern.FindStringSubmatch(line)
		if m == nil {
			return fmt.Errorf("%s: cannot parse line %q", tool, line)
		}
		file := normalizePath(root, m[4])
		pkg := m[2]
		fn := m[3]
		value, err := atoi(m[1])
		if err != nil {
			return fmt.Errorf("%s: %w", tool, err)
		}
		lineNo, err := atoi(m[5])
		if err != nil {
			return fmt.Errorf("%s: %w", tool, err)
		}
		key := entryKey(file, pkg, fn)
		item := metrics[key]
		if item == nil {
			item = &functionMetric{File: file, Line: lineNo, Package: pkg, Function: fn}
			metrics[key] = item
		}
		if cognitive {
			item.Cognitive = value
		} else {
			item.Cyclomatic = value
			item.Line = lineNo
		}
	}
	return sc.Err()
}

func atoi(s string) (int, error) {
	n := 0
	for _, ch := range s {
		if ch < '0' || ch > '9' {
			return 0, fmt.Errorf("invalid integer %q", s)
		}
		n = n*10 + int(ch-'0')
	}
	return n, nil
}

func normalizePath(root, path string) string {
	p := filepath.ToSlash(path)
	rootSlash := filepath.ToSlash(root)
	if strings.HasPrefix(strings.ToLower(p), strings.ToLower(rootSlash)+"/") {
		p = p[len(rootSlash)+1:]
	}
	return p
}

func evaluate(root string, metrics map[string]*functionMetric, baseline []baselineEntry) []string {
	allowed := map[string]baselineEntry{}
	for _, e := range baseline {
		allowed[entryKey(e.File, e.Package, e.Function)] = e
	}
	var violations []string
	seen := map[string]bool{}
	keys := make([]string, 0, len(metrics))
	for k := range metrics {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		m := metrics[key]
		over := m.Cyclomatic > cyclomaticLimit || m.Cognitive > cognitiveLimit
		if !over {
			continue
		}
		seen[key] = true
		e, ok := allowed[key]
		if !ok {
			violations = append(violations, fmt.Sprintf("%s:%d: %s.%s cyclomatic=%d cognitive=%d exceeds limits (not in baseline)", m.File, m.Line, m.Package, m.Function, m.Cyclomatic, m.Cognitive))
			continue
		}
		if m.Cyclomatic > e.Cyclomatic || m.Cognitive > e.Cognitive {
			violations = append(violations, fmt.Sprintf("%s:%d: %s.%s cyclomatic=%d cognitive=%d exceeds baseline caps (%d/%d)", m.File, m.Line, m.Package, m.Function, m.Cyclomatic, m.Cognitive, e.Cyclomatic, e.Cognitive))
		}
	}
	for _, e := range baseline {
		key := entryKey(e.File, e.Package, e.Function)
		if !seen[key] {
			violations = append(violations, fmt.Sprintf("complexitycheck: stale baseline entry %s %s.%s (now within limits or missing); remove it from tools/complexitycheck/baseline.json", e.File, e.Package, e.Function))
		}
	}
	return violations
}

func fileSHA256(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}
