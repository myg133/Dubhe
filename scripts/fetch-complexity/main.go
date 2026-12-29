package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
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

func main() {
	os.Exit(run())
}

func run() int {
	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "fetch-complexity:", err)
		return 1
	}
	lock, err := loadLock(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fetch-complexity:", err)
		return 1
	}
	manifestPath := filepath.Join(root, ".tools", "complexity", "toolchain.json")
	if existing, err := readManifest(manifestPath); err == nil {
		if err := verifyExisting(root, lock, existing); err == nil {
			fmt.Printf("fetch-complexity: tools already present and verified in .tools/complexity/bin\n")
			return 0
		}
	}
	manifest, err := fetchAll(root, lock)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fetch-complexity:", err)
		return 1
	}
	if err := writeManifest(manifestPath, manifest); err != nil {
		fmt.Fprintln(os.Stderr, "fetch-complexity:", err)
		return 1
	}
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
	if len(lock.Tools) == 0 {
		return lockFile{}, fmt.Errorf("%s has no tools", path)
	}
	return lock, nil
}

func readManifest(path string) (localManifest, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return localManifest{}, err
	}
	var m localManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return localManifest{}, err
	}
	return m, nil
}

func verifyExisting(root string, lock lockFile, manifest localManifest) error {
	for name, lt := range lock.Tools {
		local, ok := manifest.Tools[name]
		if !ok {
			return fmt.Errorf("missing %s in manifest", name)
		}
		if local.Version != lt.Version || !strings.EqualFold(local.SourceSHA256, lt.SourceSHA256) {
			return fmt.Errorf("%s manifest mismatch", name)
		}
		target := filepath.Join(root, filepath.FromSlash(local.Path))
		sum, err := sha256File(target)
		if err != nil {
			return err
		}
		if !strings.EqualFold(sum, local.SHA256) {
			return fmt.Errorf("%s binary sha256 mismatch", name)
		}
	}
	return nil
}

func fetchAll(root string, lock lockFile) (localManifest, error) {
	names := make([]string, 0, len(lock.Tools))
	for name := range lock.Tools {
		names = append(names, name)
	}
	sort.Strings(names)
	manifest := localManifest{Platform: runtime.GOOS + "-" + runtime.GOARCH, GoVersion: runtime.Version(), Tools: map[string]localTool{}}
	for _, name := range names {
		tl := lock.Tools[name]
		target := filepath.Join(root, ".tools", "complexity", "bin", binaryName(name))
		if err := fetchTool(tl, target); err != nil {
			return localManifest{}, fmt.Errorf("%s: %w", name, err)
		}
		sum, err := sha256File(target)
		if err != nil {
			return localManifest{}, err
		}
		rel, err := filepath.Rel(root, target)
		if err != nil {
			return localManifest{}, err
		}
		manifest.Tools[name] = localTool{
			Path:         filepath.ToSlash(rel),
			Version:      tl.Version,
			SourceSHA256: tl.SourceSHA256,
			SHA256:       sum,
		}
		fmt.Printf("fetch-complexity: %s %s installed at %s sha256=%s\n", name, tl.Version, filepath.ToSlash(rel), sum)
	}
	return manifest, nil
}

func binaryName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func fetchTool(tl toolLock, target string) error {
	tmpDir, err := os.MkdirTemp("", "agentos-complexity-fetch-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)
	archive := filepath.Join(tmpDir, "source.zip")
	if err := download(tl.SourceURL, archive); err != nil {
		return err
	}
	sum, err := sha256File(archive)
	if err != nil {
		return err
	}
	if !strings.EqualFold(sum, tl.SourceSHA256) {
		return fmt.Errorf("source sha256 mismatch: got %s want %s", sum, tl.SourceSHA256)
	}
	moduleDir := filepath.Join(tmpDir, "src")
	if err := extractZip(archive, moduleDir); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	return buildTool(moduleDir, tl.Package, target)
}

func download(url, dst string) error {
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Get(url)
	if err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: HTTP %d", url, resp.StatusCode)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		_ = f.Close()
		return fmt.Errorf("download %s: %w", url, err)
	}
	return f.Close()
}

func extractZip(archive, dst string) error {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return fmt.Errorf("open zip: %w", err)
	}
	defer zr.Close()
	prefix := ""
	for _, f := range zr.File {
		parts := strings.Split(filepath.ToSlash(f.Name), "/")
		for i, part := range parts {
			if strings.Contains(part, "@") {
				prefix = strings.Join(parts[:i+1], "/") + "/"
				break
			}
		}
		if prefix != "" {
			break
		}
	}
	if prefix == "" {
		return fmt.Errorf("zip has no module root prefix")
	}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name := strings.TrimPrefix(filepath.ToSlash(f.Name), prefix)
		clean := filepath.Clean(filepath.FromSlash(name))
		if clean == "." || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
			return fmt.Errorf("unsafe zip entry %q", f.Name)
		}
		if err := writeZipEntry(f, filepath.Join(dst, clean)); err != nil {
			return err
		}
	}
	return nil
}

func writeZipEntry(f *zip.File, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.Create(path)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, rc); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func buildTool(moduleDir, pkg, target string) error {
	cmd := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", target, pkg)
	cmd.Dir = moduleDir
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "CGO_ENABLED=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("go build %s: %v: %s", pkg, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func sha256File(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func writeManifest(path string, manifest localManifest) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return os.WriteFile(path, raw, 0o644)
}
