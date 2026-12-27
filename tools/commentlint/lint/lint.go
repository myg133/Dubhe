package lint

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func ScanSource(path string, lang Lang, src []byte) ([]Violation, error) {
	switch lang {
	case LangGo:
		return scanGo(path, src)
	case LangProto:
		return scanProtoLex(path, src)
	case LangJSON:
		return scanJSON(path, src)
	case LangYAML:
		return scanYAML(path, src)
	case LangTOML:
		return scanIniLike(path, src, true)
	case LangINI:
		return scanIniLike(path, src, false)
	case LangJS, LangTS:
		return scanJSLang(path, src)
	case LangHTML:
		return scanHTML(path, src)
	case LangCSS:
		return scanCSSOrSCSS(path, src, false)
	case LangSCSS:
		return scanCSSOrSCSS(path, src, true)
	case LangShell:
		return scanShell(path, src)
	case LangPowerShell:
		return scanPowerShell(path, src)
	case LangBatch:
		return scanBatch(path, src)
	case LangPython:
		return scanPython(path, src)
	case LangSQL:
		return scanSQL(path, src)
	case LangRust:
		return scanRust(path, src)
	case LangMakefile:
		return scanMakefile(path, src)
	case LangDockerfile:
		return scanDockerfile(path, src)
	}
	return nil, fmt.Errorf("%s: unsupported language %q", path, lang)
}

func ScanFile(path string, lang Lang) ([]Violation, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ScanSource(path, lang, src)
}

func ScanEntries(entries []FileEntry, root string, protocPath string) ([]Violation, []error) {
	var out []Violation
	var errs []error
	absRoot, err := filepath.Abs(root)
	if err != nil {
		absRoot = root
	}
	for _, e := range entries {
		src, readErr := os.ReadFile(e.Abs)
		if readErr != nil {
			errs = append(errs, readErr)
			continue
		}
		vs, scanErr := ScanSource(e.Rel, e.Lang, src)
		if scanErr != nil {
			errs = append(errs, scanErr)
		}
		if e.Lang == LangProto && protocPath != "" {
			protoRoot := absRoot
			rel := e.Rel
			if !strings.HasPrefix(e.Abs, absRoot) {
				protoRoot = filepath.Dir(e.Abs)
				rel = filepath.Base(e.Abs)
			}
			if extra, pErr := ScanProtoWithProtoc(protocPath, protoRoot, rel); pErr == nil {
				vs = mergeProtoViolations(e.Rel, vs, extra)
			}
		}
		out = append(out, vs...)
	}
	return out, errs
}

func SortViolations(vs []Violation) {
	sort.SliceStable(vs, func(i, j int) bool {
		if vs[i].Path != vs[j].Path {
			return vs[i].Path < vs[j].Path
		}
		if vs[i].Line != vs[j].Line {
			return vs[i].Line < vs[j].Line
		}
		return vs[i].Col < vs[j].Col
	})
}

func SortedUniqueKinds(vs []Violation) []string {
	seen := map[string]bool{}
	var kinds []string
	for _, v := range vs {
		if !seen[v.Kind] {
			seen[v.Kind] = true
			kinds = append(kinds, v.Kind)
		}
	}
	sort.Strings(kinds)
	return kinds
}
