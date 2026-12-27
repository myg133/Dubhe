package lint

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type FixtureExpectation struct {
	Count int
	Kinds []string
}

var NegativeExpectations = map[string]FixtureExpectation{
	"comment.bat":      {Count: 2, Kinds: []string{"line"}},
	"comment.css":      {Count: 1, Kinds: []string{"block"}},
	"comment.go":       {Count: 1, Kinds: []string{"line"}},
	"comment.html":     {Count: 1, Kinds: []string{"block"}},
	"comment.ini":      {Count: 2, Kinds: []string{"line"}},
	"comment.js":       {Count: 2, Kinds: []string{"block", "line"}},
	"comment.json":     {Count: 2, Kinds: []string{"block", "line"}},
	"comment.ps1":      {Count: 2, Kinds: []string{"block", "line"}},
	"comment.py":       {Count: 1, Kinds: []string{"line"}},
	"comment.rs":       {Count: 3, Kinds: []string{"block", "line"}},
	"comment.scss":     {Count: 1, Kinds: []string{"line"}},
	"comment.sh":       {Count: 1, Kinds: []string{"line"}},
	"comment.sql":      {Count: 2, Kinds: []string{"block", "line"}},
	"comment.toml":     {Count: 1, Kinds: []string{"line"}},
	"comment.ts":       {Count: 1, Kinds: []string{"block"}},
	"comment.yaml":     {Count: 2, Kinds: []string{"head", "line"}},
	"directive.go":     {Count: 1, Kinds: []string{"directive"}},
	"docstring.py":     {Count: 2, Kinds: []string{"docstring"}},
	"Dockerfile":       {Count: 1, Kinds: []string{"line"}},
	"Makefile":         {Count: 1, Kinds: []string{"line"}},
	"block_comment.go": {Count: 1, Kinds: []string{"block"}},
	"comment.proto":    {Count: 3, Kinds: []string{"block", "line"}},
}

func fixtureLangForFile(scope Scope, name string) (Lang, bool) {
	return detectLang(scope, name)
}

func RunSelftest(root string) error {
	scopePath := filepath.Join(root, "tools", "commentlint", "scope.json")
	scope, err := LoadScope(scopePath)
	if err != nil {
		return err
	}
	base := filepath.Join(root, "tools", "commentlint", "testdata")
	positiveDir := filepath.Join(base, "positive")
	negativeDir := filepath.Join(base, "negative")
	positiveCount, err := checkFixtureDir(scope, positiveDir, map[string]FixtureExpectation{})
	if err != nil {
		return err
	}
	seenNegative := map[string]bool{}
	negativeCount, err := checkFixtureDir(scope, negativeDir, NegativeExpectations)
	if err != nil {
		return err
	}
	negFiles, err := os.ReadDir(negativeDir)
	if err != nil {
		return err
	}
	for _, f := range negFiles {
		if !f.IsDir() {
			seenNegative[f.Name()] = true
		}
	}
	for name := range NegativeExpectations {
		if !seenNegative[name] {
			return fmt.Errorf("selftest: missing negative fixture %q", name)
		}
	}
	if positiveCount == 0 || negativeCount == 0 {
		return fmt.Errorf("selftest: fixtures missing")
	}
	fmt.Printf("commentlint selftest: ok (positive=%d negative=%d)\n", positiveCount, negativeCount)
	return nil
}

func checkFixtureDir(scope Scope, dir string, expectations map[string]FixtureExpectation) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	count := 0
	for _, name := range names {
		lang, ok := fixtureLangForFile(scope, name)
		if !ok {
			continue
		}
		count++
		path := filepath.Join(dir, name)
		src, err := os.ReadFile(path)
		if err != nil {
			return count, err
		}
		vs, err := ScanSource(name, lang, src)
		if err != nil {
			return count, fmt.Errorf("%s: %w", name, err)
		}
		exp, hasExp := expectations[name]
		if !hasExp {
			if len(vs) != 0 {
				return count, fmt.Errorf("positive fixture %s reported %d violations: %s", name, len(vs), joinViolations(vs))
			}
			continue
		}
		if len(vs) != exp.Count {
			return count, fmt.Errorf("negative fixture %s: want %d violations, got %d: %s", name, exp.Count, len(vs), joinViolations(vs))
		}
		wantKinds := append([]string(nil), exp.Kinds...)
		sort.Strings(wantKinds)
		gotKinds := SortedUniqueKinds(vs)
		if strings.Join(wantKinds, ",") != strings.Join(gotKinds, ",") {
			return count, fmt.Errorf("negative fixture %s: want kinds %v, got %v", name, wantKinds, gotKinds)
		}
		for _, v := range vs {
			if v.Line <= 0 || v.Col <= 0 || v.Path == "" {
				return count, fmt.Errorf("negative fixture %s: invalid location %v", name, v)
			}
		}
	}
	return count, nil
}

func joinViolations(vs []Violation) string {
	parts := make([]string, 0, len(vs))
	for _, v := range vs {
		parts = append(parts, v.String())
	}
	return strings.Join(parts, "; ")
}
