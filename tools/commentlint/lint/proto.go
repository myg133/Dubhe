package lint

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

func scanProtoLex(path string, src []byte) ([]Violation, error) {
	li := newLineIndex(src)
	var hits []hit
	i := 0
	for i < len(src) {
		c := src[i]
		if c == '/' && i+1 < len(src) && src[i+1] == '/' {
			hits = append(hits, hit{off: i, kind: "line"})
			i += 2
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if c == '/' && i+1 < len(src) && src[i+1] == '*' {
			hits = append(hits, hit{off: i, kind: "block"})
			i += 2
			for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			if i+1 < len(src) {
				i += 2
			} else {
				i = len(src)
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote := c
			i++
			for i < len(src) {
				if src[i] == '\\' {
					i += 2
					continue
				}
				if src[i] == quote {
					i++
					break
				}
				if src[i] == '\n' {
					break
				}
				i++
			}
			continue
		}
		i++
	}
	return toViolations(path, li, hits), nil
}

func FindProtoc(root string) string {
	if env := os.Getenv("AGENTOS_PROTOC_BIN"); env != "" {
		if fileExists(env) {
			return env
		}
	}
	var candidates []string
	if runtime.GOOS == "windows" {
		candidates = []string{
			filepath.Join(root, ".tools", "protoc", "bin", "protoc.exe"),
			filepath.Join(root, ".tools", "protoc", "bin", "protoc"),
		}
	} else {
		candidates = []string{
			filepath.Join(root, ".tools", "protoc", "bin", "protoc"),
		}
	}
	for _, c := range candidates {
		if fileExists(c) {
			return c
		}
	}
	if p, err := exec.LookPath("protoc"); err == nil {
		return p
	}
	return ""
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func ScanProtoWithProtoc(protocPath, protoRoot, relFile string) ([]Violation, error) {
	tmp, err := os.CreateTemp("", "commentlint-desc-*.bin")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	tmp.Close()
	defer os.Remove(tmpName)
	cmd := exec.Command(protocPath,
		"--proto_path="+protoRoot,
		"--include_source_info",
		"--descriptor_set_out="+tmpName,
		relFile,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("protoc %s: %v: %s", relFile, err, strings.TrimSpace(stderr.String()))
	}
	raw, err := os.ReadFile(tmpName)
	if err != nil {
		return nil, err
	}
	var set descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(raw, &set); err != nil {
		return nil, err
	}
	var out []Violation
	for _, f := range set.GetFile() {
		info := f.GetSourceCodeInfo()
		if info == nil {
			continue
		}
		for _, loc := range info.GetLocation() {
			kind := ""
			switch {
			case len(loc.GetLeadingComments()) > 0:
				kind = "leading"
			case len(loc.GetTrailingComments()) > 0:
				kind = "trailing"
			case len(loc.GetLeadingDetachedComments()) > 0:
				kind = "detached"
			}
			if kind == "" {
				continue
			}
			line, col := 1, 1
			if span := loc.GetSpan(); len(span) >= 2 {
				line = int(span[0]) + 1
				col = int(span[1]) + 1
			}
			out = append(out, Violation{Path: relFile, Line: line, Col: col, Kind: kind, Rule: "NC-01"})
		}
	}
	return out, nil
}

func mergeProtoViolations(path string, lex []Violation, protoRes []Violation) []Violation {
	if len(lex) > 0 {
		return lex
	}
	merged := make([]Violation, 0, len(protoRes))
	for _, v := range protoRes {
		v.Path = path
		merged = append(merged, v)
	}
	return merged
}
