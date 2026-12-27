package lint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func loadScopeForTest(t *testing.T) Scope {
	t.Helper()
	scope, err := LoadScope(filepath.Join(repoRoot(t), "tools", "commentlint", "scope.json"))
	if err != nil {
		t.Fatal(err)
	}
	return scope
}

func TestPositiveFixturesZeroViolations(t *testing.T) {
	scope := loadScopeForTest(t)
	dir := filepath.Join(repoRoot(t), "tools", "commentlint", "testdata", "positive")
	count, err := checkFixtureDir(scope, dir, map[string]FixtureExpectation{})
	if err != nil {
		t.Fatal(err)
	}
	if count == 0 {
		t.Fatal("no positive fixtures found")
	}
}

func TestNegativeFixturesAllDetected(t *testing.T) {
	scope := loadScopeForTest(t)
	dir := filepath.Join(repoRoot(t), "tools", "commentlint", "testdata", "negative")
	count, err := checkFixtureDir(scope, dir, NegativeExpectations)
	if err != nil {
		t.Fatal(err)
	}
	if count != len(NegativeExpectations) {
		t.Fatalf("negative fixture count = %d, want %d", count, len(NegativeExpectations))
	}
}

func TestSelftestPasses(t *testing.T) {
	if err := RunSelftest(repoRoot(t)); err != nil {
		t.Fatal(err)
	}
}

func TestTrapCasesNoFalsePositives(t *testing.T) {
	cases := []struct {
		name string
		lang Lang
		src  string
	}{
		{name: "go_url_and_raw", lang: LangGo, src: "package p\n\nconst u = \"https://example.com//x\"\nconst r = `/* not */ // not`\nconst h = \"# not\"\n"},
		{name: "go_dash_dash_string", lang: LangGo, src: "package p\n\nconst s = \"-- not\"\n"},
		{name: "yaml_block_scalar", lang: LangYAML, src: "a: |\n  # not a comment\n  b: c\n"},
		{name: "yaml_quoted_hash", lang: LangYAML, src: "a: \"# not a comment\"\nb: '# also not'\n"},
		{name: "yaml_plain_url_hash", lang: LangYAML, src: "endpoint: https://example.com/#frag\n"},
		{name: "shell_quoted_hash", lang: LangShell, src: "echo \"# not\" 'a # b'\n"},
		{name: "shell_param_hash", lang: LangShell, src: "echo ${HOME#/}\necho $#\n"},
		{name: "shell_heredoc_hash", lang: LangShell, src: "cat <<'EOF'\n# not a comment\nEOF\n"},
		{name: "shell_url_hash", lang: LangShell, src: "url=https://example.com/#frag\n"},
		{name: "shell_shebang", lang: LangShell, src: "#!/usr/bin/env bash\necho ok\n"},
		{name: "proto_string_slashes", lang: LangProto, src: "syntax = \"proto3\";\noption java_package = \"https://example.com//x\";\n"},
		{name: "json_url", lang: LangJSON, src: "{\"url\":\"https://example.com//x\",\"hash\":\"# not\"}\n"},
		{name: "js_regex_template", lang: LangJS, src: "const r = /a\\/\\/b/;\nconst t = `// # /*`;\n"},
		{name: "ts_url", lang: LangTS, src: "const u: string = \"http://x//y\";\n"},
		{name: "css_url", lang: LangCSS, src: ".a { background: url(https://example.com//x); content: \"/* x */\"; }\n"},
		{name: "scss_url", lang: LangSCSS, src: "$u: \"http://x//y\";\n.a { background: url(http://x//y); }\n"},
		{name: "python_strings", lang: LangPython, src: "x = \"# not\"\ny = r'# nor'\n"},
		{name: "powershell_herestring", lang: LangPowerShell, src: "$x = @\"\n# not a comment\n\"@\n"},
		{name: "powershell_shebang", lang: LangPowerShell, src: "#!/usr/bin/env pwsh\nWrite-Output 1\n"},
		{name: "ini_url", lang: LangINI, src: "url=https://example.com/a//b\ntag=\"# not\"\n"},
		{name: "toml_string", lang: LangTOML, src: "x = \"# not // not ; not\"\n"},
		{name: "sql_string", lang: LangSQL, src: "SELECT '-- x /* y */';\n"},
		{name: "rust_raw", lang: LangRust, src: "let s = r#\"// /* */\"#;\nlet c = '/';\n"},
		{name: "html_pre_and_attr", lang: LangHTML, src: "<a href=\"https://example.com/#x\">x</a>\n<pre><!-- sample --></pre>\n"},
		{name: "batch_echo", lang: LangBatch, src: "@echo off\necho rem not comment\n"},
		{name: "makefile_url", lang: LangMakefile, src: "URL=https://example.com/a/b\n"},
		{name: "dockerfile_inline_hash", lang: LangDockerfile, src: "FROM scratch\nRUN echo \"# not\"\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			vs, err := ScanSource(c.name, c.lang, []byte(c.src))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(vs) != 0 {
				t.Fatalf("expected no violations, got %v", vs)
			}
		})
	}
}

func TestViolationLocations(t *testing.T) {
	goSrc := "package p\n\nvar x = 1 // tail\n"
	vs, err := ScanSource("x.go", LangGo, []byte(goSrc))
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 1 {
		t.Fatalf("want 1 violation, got %v", vs)
	}
	if vs[0].Line != 3 || vs[0].Col != 11 || vs[0].Kind != "line" || vs[0].Rule != "NC-01" {
		t.Fatalf("unexpected violation: %+v", vs[0])
	}
	if got := vs[0].String(); got != "x.go:3:11: NC-01 comment (line)" {
		t.Fatalf("unexpected format: %s", got)
	}

	yamlSrc := "a: 1\nb: 2 # tail\n"
	vs, err = ScanSource("x.yaml", LangYAML, []byte(yamlSrc))
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 1 || vs[0].Line != 2 || vs[0].Kind != "line" {
		t.Fatalf("unexpected yaml violations: %v", vs)
	}

	jsonSrc := "{\n  \"a\": 1 // tail\n}\n"
	vs, err = ScanSource("x.json", LangJSON, []byte(jsonSrc))
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 1 || vs[0].Line != 2 || vs[0].Kind != "line" {
		t.Fatalf("unexpected json violations: %v", vs)
	}
}

func TestDiscoverScopeExemptions(t *testing.T) {
	scope := loadScopeForTest(t)
	tmp := t.TempDir()
	write := func(rel, content string) {
		full := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("core/a.go", "package core\n")
	write("docs/a.go", "package docs\n// comment\n")
	write("testdata/a.go", "package testdata\n// comment\n")
	write("var/gen/a.go", "package gen\n// comment\n")
	write("README.md", "// doc\n")
	entries, err := Discover(scope, tmp, false)
	if err != nil {
		t.Fatal(err)
	}
	rels := map[string]bool{}
	for _, e := range entries {
		rels[e.Rel] = true
	}
	if !rels["core/a.go"] {
		t.Fatalf("expected core/a.go, got %v", rels)
	}
	for rel := range rels {
		if strings.HasPrefix(rel, "docs/") || strings.HasPrefix(rel, "testdata/") || strings.HasPrefix(rel, "var/") {
			t.Fatalf("exempt file discovered: %s", rel)
		}
	}
	withBuild, err := Discover(scope, tmp, true)
	if err != nil {
		t.Fatal(err)
	}
	foundBuild := false
	for _, e := range withBuild {
		if e.Rel == "var/gen/a.go" {
			foundBuild = true
		}
	}
	if !foundBuild {
		t.Fatal("includeBuild did not discover var/gen/a.go")
	}
}

func TestProtoProtocDoubleCheck(t *testing.T) {
	root := repoRoot(t)
	protoc := FindProtoc(root)
	if protoc == "" {
		t.Skip("protoc not available")
	}
	base := filepath.Join(root, "tools", "commentlint", "testdata")
	negAbs := filepath.Join(base, "negative", "comment.proto")
	vs, err := ScanProtoWithProtoc(protoc, filepath.Dir(negAbs), filepath.Base(negAbs))
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) == 0 {
		t.Fatal("protoc descriptor check missed comments in negative proto fixture")
	}
	posAbs := filepath.Join(base, "positive", "example.proto")
	vs, err = ScanProtoWithProtoc(protoc, filepath.Dir(posAbs), filepath.Base(posAbs))
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 0 {
		t.Fatalf("protoc descriptor check false positive: %v", vs)
	}
}
