package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"agentos/tools/commentlint/lint"
	"agentos/tools/commentstrip/strip"
)

type toolInfo struct {
	Path    string `json:"path"`
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

type toolchain struct {
	Protoc        toolInfo `json:"protoc"`
	ProtocGenGo   toolInfo `json:"protoc-gen-go"`
	ProtocGenGrpc toolInfo `json:"protoc-gen-go-grpc"`
}

type toolchainManifest struct {
	Protoc        toolInfo             `json:"protoc"`
	ProtocGenGo   toolInfo             `json:"protoc-gen-go"`
	ProtocGenGrpc toolInfo             `json:"protoc-gen-go-grpc"`
	Platforms     map[string]toolchain `json:"platforms"`
}

func main() {
	os.Exit(run())
}

func run() int {
	outRel := flag.String("out", "var/gen", "generated output directory relative to repository root")
	noBuild := flag.Bool("no-build", false, "skip go build verification")
	flag.Parse()
	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "generate:", err)
		return 1
	}
	if !fileExists(filepath.Join(root, "go.mod")) {
		fmt.Fprintln(os.Stderr, "generate: run from repository root (go.mod not found)")
		return 1
	}
	protoc, err := locateProtoc(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "generate:", err)
		return 1
	}
	pluginGo, err := locatePlugin(root, "protoc-gen-go", "AGENTOS_PROTOC_GEN_GO")
	if err != nil {
		fmt.Fprintln(os.Stderr, "generate:", err)
		return 1
	}
	pluginGrpc, err := locatePlugin(root, "protoc-gen-go-grpc", "AGENTOS_PROTOC_GEN_GRPC")
	if err != nil {
		fmt.Fprintln(os.Stderr, "generate:", err)
		return 1
	}
	tc, err := inspectToolchain(root, protoc, pluginGo, pluginGrpc)
	if err != nil {
		fmt.Fprintln(os.Stderr, "generate:", err)
		return 1
	}
	outAbs := filepath.Join(root, filepath.FromSlash(*outRel))
	cleanRel := filepath.Clean(*outRel)
	if cleanRel == "." || strings.HasPrefix(cleanRel, "..") || filepath.IsAbs(cleanRel) {
		fmt.Fprintln(os.Stderr, "generate: invalid output directory", *outRel)
		return 1
	}
	if err := os.RemoveAll(outAbs); err != nil {
		fmt.Fprintln(os.Stderr, "generate:", err)
		return 1
	}
	if err := os.MkdirAll(outAbs, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "generate:", err)
		return 1
	}
	protoFile := "proto/touchpoint/v1/touchpoint.proto"
	args := []string{
		"--proto_path=" + root,
		"--plugin=protoc-gen-go=" + pluginGo,
		"--plugin=protoc-gen-go-grpc=" + pluginGrpc,
		"--go_out=" + outAbs,
		"--go_opt=paths=source_relative",
		"--go-grpc_out=" + outAbs,
		"--go-grpc_opt=paths=source_relative",
		protoFile,
	}
	cmd := exec.Command(protoc, args...)
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stdout = os.Stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "generate: protoc failed: %v: %s\n", err, strings.TrimSpace(stderr.String()))
		return 1
	}
	var generated []string
	err = filepath.WalkDir(outAbs, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(path) != ".go" {
			return nil
		}
		generated = append(generated, path)
		src, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		stripped, stripErr := strip.StripGo(path, src)
		if stripErr != nil {
			return stripErr
		}
		return os.WriteFile(path, stripped, 0o644)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "generate:", err)
		return 1
	}
	if len(generated) == 0 {
		fmt.Fprintln(os.Stderr, "generate: no Go files generated")
		return 1
	}
	for _, path := range generated {
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			rel = path
		}
		rel = filepath.ToSlash(rel)
		src, readErr := os.ReadFile(path)
		if readErr != nil {
			fmt.Fprintln(os.Stderr, "generate:", readErr)
			return 1
		}
		vs, scanErr := lint.ScanSource(rel, lint.LangGo, src)
		if scanErr != nil {
			fmt.Fprintln(os.Stderr, "generate:", scanErr)
			return 1
		}
		if len(vs) > 0 {
			for _, v := range vs {
				fmt.Fprintln(os.Stderr, "generate:", v.String())
			}
			return 1
		}
		fmt.Printf("generate: stripped and verified %s\n", rel)
	}
	meta, err := json.MarshalIndent(tc, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "generate:", err)
		return 1
	}
	meta = append(meta, '\n')
	if err := os.WriteFile(filepath.Join(outAbs, "toolchain.json"), meta, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "generate:", err)
		return 1
	}
	fmt.Printf("generate: protoc=%s sha256=%s path=%s\n", tc.Protoc.Version, tc.Protoc.SHA256, tc.Protoc.Path)
	fmt.Printf("generate: protoc-gen-go=%s sha256=%s path=%s\n", tc.ProtocGenGo.Version, tc.ProtocGenGo.SHA256, tc.ProtocGenGo.Path)
	fmt.Printf("generate: protoc-gen-go-grpc=%s sha256=%s path=%s\n", tc.ProtocGenGrpc.Version, tc.ProtocGenGrpc.SHA256, tc.ProtocGenGrpc.Path)
	if !*noBuild {
		buildArgs := []string{"build", "./" + filepath.ToSlash(cleanRel) + "/..."}
		build := exec.Command("go", buildArgs...)
		build.Dir = root
		var buildErr bytes.Buffer
		build.Stdout = os.Stdout
		build.Stderr = &buildErr
		if err := build.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "generate: go build failed: %v: %s\n", err, strings.TrimSpace(buildErr.String()))
			return 1
		}
		fmt.Printf("generate: go build ./%s/... ok\n", filepath.ToSlash(cleanRel))
	}
	fmt.Println("generate: ok")
	return 0
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func toolCandidates(dir, name string) []string {
	if filepath.Ext(name) == ".exe" {
		return []string{filepath.Join(dir, name)}
	}
	if runtime.GOOS == "windows" {
		return []string{filepath.Join(dir, name+".exe"), filepath.Join(dir, name)}
	}
	return []string{filepath.Join(dir, name), filepath.Join(dir, name+".exe")}
}

func locateProtoc(root string) (string, error) {
	return locateTool(root, "protoc", "AGENTOS_PROTOC_BIN")
}

func locatePlugin(root, name, envVar string) (string, error) {
	return locateTool(root, name, envVar)
}

func locateTool(root, name, envVar string) (string, error) {
	if env := os.Getenv(envVar); env != "" {
		if !fileExists(env) {
			return "", fmt.Errorf("%s=%q: file does not exist", envVar, env)
		}
		return env, nil
	}
	binDir := filepath.Join(root, ".tools", "protoc", "bin")
	if info, err := os.Stat(binDir); err == nil && info.IsDir() {
		for _, c := range toolCandidates(binDir, name) {
			if fileExists(c) {
				return c, nil
			}
		}
		return "", fmt.Errorf("%s not found in %s; set %s or restore pinned toolchain", name, binDir, envVar)
	}
	if gopath, err := exec.Command("go", "env", "GOPATH").Output(); err == nil {
		gp := strings.TrimSpace(string(gopath))
		if gp != "" {
			for _, c := range toolCandidates(filepath.Join(gp, "bin"), name) {
				if fileExists(c) {
					return c, nil
				}
			}
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("%s not found; install into .tools/protoc/bin or GOPATH/bin, or set %s", name, envVar)
}

func sha256File(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func runVersion(tool string, args ...string) (string, error) {
	cmd := exec.Command(tool, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s version: %v: %s", tool, err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func inspectToolchain(root, protoc, pluginGo, pluginGrpc string) (toolchain, error) {
	protocVer, err := runVersion(protoc, "--version")
	if err != nil {
		return toolchain{}, err
	}
	if !strings.Contains(protocVer, "37.1") {
		return toolchain{}, fmt.Errorf("protoc version must be 37.1 (DS NC-06), got %q", protocVer)
	}
	goVer, err := runVersion(pluginGo, "--version")
	if err != nil {
		return toolchain{}, err
	}
	if !strings.Contains(goVer, "1.36.5") {
		return toolchain{}, fmt.Errorf("protoc-gen-go version must be 1.36.5 (DS NC-06), got %q", goVer)
	}
	grpcVer, err := runVersion(pluginGrpc, "--version")
	if err != nil {
		return toolchain{}, err
	}
	if !strings.Contains(grpcVer, "1.5.1") {
		return toolchain{}, fmt.Errorf("protoc-gen-go-grpc version must be 1.5.1 (DS NC-06), got %q", grpcVer)
	}
	shaProtoc, err := sha256File(protoc)
	if err != nil {
		return toolchain{}, err
	}
	shaGo, err := sha256File(pluginGo)
	if err != nil {
		return toolchain{}, err
	}
	shaGrpc, err := sha256File(pluginGrpc)
	if err != nil {
		return toolchain{}, err
	}
	tc := toolchain{
		Protoc:        toolInfo{Path: filepath.ToSlash(protoc), Version: protocVer, SHA256: shaProtoc},
		ProtocGenGo:   toolInfo{Path: filepath.ToSlash(pluginGo), Version: goVer, SHA256: shaGo},
		ProtocGenGrpc: toolInfo{Path: filepath.ToSlash(pluginGrpc), Version: grpcVer, SHA256: shaGrpc},
	}
	if err := verifyPinnedToolchain(root, tc); err != nil {
		return toolchain{}, err
	}
	return tc, nil
}

func verifyPinnedToolchain(root string, tc toolchain) error {
	manifestPath := filepath.Join(root, ".tools", "protoc", "toolchain.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		if os.IsNotExist(err) {
			if info, statErr := os.Stat(filepath.Join(root, ".tools", "protoc", "bin")); statErr == nil && info.IsDir() {
				return fmt.Errorf("%s missing while .tools/protoc/bin exists", manifestPath)
			}
			return nil
		}
		return err
	}
	var manifest toolchainManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return fmt.Errorf("parse %s: %w", manifestPath, err)
	}
	key := runtime.GOOS + "-" + runtime.GOARCH
	pinned, hasPlatform := manifest.Platforms[key]
	if !hasPlatform && key == "windows-amd64" && manifest.Protoc.SHA256 != "" {
		pinned = toolchain{Protoc: manifest.Protoc, ProtocGenGo: manifest.ProtocGenGo, ProtocGenGrpc: manifest.ProtocGenGrpc}
		hasPlatform = true
	}
	if !hasPlatform {
		return fmt.Errorf("pinned toolchain for %s missing in %s; add platforms.%s with pinned sha256 or install tools", key, manifestPath, key)
	}
	checks := []struct {
		name     string
		actual   toolInfo
		expected toolInfo
	}{
		{"protoc", tc.Protoc, pinned.Protoc},
		{"protoc-gen-go", tc.ProtocGenGo, pinned.ProtocGenGo},
		{"protoc-gen-go-grpc", tc.ProtocGenGrpc, pinned.ProtocGenGrpc},
	}
	for _, c := range checks {
		if c.expected.Version == "" || c.expected.SHA256 == "" {
			return fmt.Errorf("%s: incomplete entry in %s", c.name, manifestPath)
		}
		if !strings.EqualFold(c.actual.SHA256, c.expected.SHA256) {
			return fmt.Errorf("%s sha256 mismatch with %s: got %s, want %s", c.name, manifestPath, c.actual.SHA256, c.expected.SHA256)
		}
		if versionToken(c.actual.Version) != versionToken(c.expected.Version) {
			return fmt.Errorf("%s version mismatch with %s: got %q, want %q", c.name, manifestPath, c.actual.Version, c.expected.Version)
		}
	}
	return nil
}

func versionToken(version string) string {
	fields := strings.Fields(version)
	if len(fields) == 0 {
		return ""
	}
	return fields[len(fields)-1]
}
