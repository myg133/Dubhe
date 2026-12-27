package strip

import (
	"strings"
	"testing"
)

func TestStripGoRemovesAllCommentForms(t *testing.T) {
	src := "package p\n\n// file header\nconst url = \"https://example.com//x\"\n\n/* block\ncomment */\nfunc Value() string {\n\tv := 1 // tail\n\treturn url\n}\n"
	out, err := StripGo("sample.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if strings.Contains(got, "file header") || strings.Contains(got, "block") || strings.Contains(got, "tail") {
		t.Fatalf("comments remained:\n%s", got)
	}
	if !strings.Contains(got, "\"https://example.com//x\"") {
		t.Fatalf("string literal was damaged:\n%s", got)
	}
	if !strings.Contains(got, "package p") || !strings.Contains(got, "func Value() string") {
		t.Fatalf("code was damaged:\n%s", got)
	}
}

func TestStripGoSeparatesTokens(t *testing.T) {
	src := "package p\n\nvar a = 1/*between*/+2\n"
	out, err := StripGo("sample.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "1 + 2") && !strings.Contains(string(out), "1+2") {
		t.Fatalf("tokens merged after strip:\n%s", string(out))
	}
}
