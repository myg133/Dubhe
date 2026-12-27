package main

import (
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"agentos/tools/commentlint/lint"
)

func main() {
	os.Exit(run())
}

func run() int {
	selftest := flag.Bool("selftest", false, "run built-in fixture selftest")
	all := flag.Bool("all", false, "scan all constrained files in repository")
	includeBuild := flag.Bool("include-build", false, "also scan generated build tree")
	flag.Parse()
	_ = all
	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "commentlint:", err)
		return 2
	}
	if *selftest {
		if err := lint.RunSelftest(root); err != nil {
			fmt.Fprintln(os.Stderr, "commentlint:", err)
			return 1
		}
		return 0
	}
	scope, err := lint.LoadScope(filepath.Join(root, "tools", "commentlint", "scope.json"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "commentlint:", err)
		return 2
	}
	var entries []lint.FileEntry
	args := flag.Args()
	if len(args) == 0 {
		entries, err = lint.Discover(scope, root, *includeBuild)
		if err != nil {
			fmt.Fprintln(os.Stderr, "commentlint:", err)
			return 2
		}
	} else {
		for _, arg := range args {
			es, walkErr := discoverArg(scope, root, arg)
			if walkErr != nil {
				fmt.Fprintln(os.Stderr, "commentlint:", walkErr)
				return 2
			}
			entries = append(entries, es...)
		}
	}
	protocPath := lint.FindProtoc(root)
	violations, errs := lint.ScanEntries(entries, root, protocPath)
	lint.SortViolations(violations)
	for _, v := range violations {
		fmt.Println(v.String())
	}
	for _, e := range errs {
		fmt.Fprintln(os.Stderr, "commentlint:", e)
	}
	if len(errs) > 0 {
		return 2
	}
	if len(violations) > 0 {
		files := map[string]bool{}
		for _, v := range violations {
			files[v.Path] = true
		}
		fmt.Fprintf(os.Stderr, "commentlint: %d violation(s) in %d file(s)\n", len(violations), len(files))
		return 1
	}
	fmt.Printf("commentlint: ok (%d files)\n", len(entries))
	return 0
}

func discoverArg(scope lint.Scope, root, arg string) ([]lint.FileEntry, error) {
	abs, err := filepath.Abs(arg)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		rel, relErr := filepath.Rel(root, abs)
		if relErr != nil {
			rel = abs
		}
		lang, ok := lint.DetectLang(scope, filepath.Base(abs))
		if !ok {
			return nil, nil
		}
		return []lint.FileEntry{{Abs: abs, Rel: filepath.ToSlash(rel), Lang: lang}}, nil
	}
	var entries []lint.FileEntry
	baseRel, baseErr := filepath.Rel(root, abs)
	if baseErr != nil {
		baseRel = abs
	}
	baseSlash := filepath.ToSlash(baseRel)
	walkErr := filepath.WalkDir(abs, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			rel, relErr := filepath.Rel(root, path)
			if relErr != nil {
				rel = path
			}
			slash := filepath.ToSlash(rel)
			for _, ex := range scope.ExemptPaths {
				if baseSlash == ex || (len(baseSlash) > len(ex) && baseSlash[:len(ex)+1] == ex+"/") {
					continue
				}
				if slash == ex || (len(slash) > len(ex) && slash[:len(ex)+1] == ex+"/") {
					return filepath.SkipDir
				}
			}
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			rel = path
		}
		lang, ok := lint.DetectLang(scope, d.Name())
		if !ok {
			return nil
		}
		entries = append(entries, lint.FileEntry{Abs: path, Rel: filepath.ToSlash(rel), Lang: lang})
		return nil
	})
	return entries, walkErr
}
