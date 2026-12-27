package temporalcli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

type PlatformPin struct {
	Path    string `json:"path"`
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

type Manifest struct {
	Version   string                 `json:"version"`
	Platforms map[string]PlatformPin `json:"platforms"`
}

func PlatformKey() string {
	return runtime.GOOS + "-" + runtime.GOARCH
}

func ManifestPath(root string) string {
	return filepath.Join(root, ".tools", "temporal", "toolchain.json")
}

func LoadManifest(root string) (Manifest, error) {
	raw, err := os.ReadFile(ManifestPath(root))
	if err != nil {
		return Manifest{}, fmt.Errorf("read %s: %w; run go run ./scripts/fetch-temporal", ManifestPath(root), err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return Manifest{}, fmt.Errorf("parse %s: %w", ManifestPath(root), err)
	}
	if strings.TrimSpace(m.Version) == "" {
		return Manifest{}, fmt.Errorf("%s missing version", ManifestPath(root))
	}
	return m, nil
}

func Pinned(root string) (Manifest, PlatformPin, error) {
	m, err := LoadManifest(root)
	if err != nil {
		return Manifest{}, PlatformPin{}, err
	}
	pin, ok := m.Platforms[PlatformKey()]
	if !ok {
		return Manifest{}, PlatformPin{}, fmt.Errorf("temporal %s has no pinned binary for %s in %s; run go run ./scripts/fetch-temporal", m.Version, PlatformKey(), ManifestPath(root))
	}
	if pin.Path == "" || pin.SHA256 == "" || pin.Version == "" {
		return Manifest{}, PlatformPin{}, fmt.Errorf("temporal pin for %s incomplete in %s", PlatformKey(), ManifestPath(root))
	}
	return m, pin, nil
}

func Version(path string) (string, error) {
	cmd := exec.Command(path, "--version")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s --version: %v: %s", path, err, strings.TrimSpace(out.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

func FileSHA256(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func VersionMatches(actual, expectedVersion string) bool {
	return strings.Contains(actual, expectedVersion)
}

func VerifyPinned(path string, pin PlatformPin) error {
	if st, err := os.Stat(path); err != nil || st.IsDir() {
		return fmt.Errorf("temporal binary missing at %s; run go run ./scripts/fetch-temporal", path)
	}
	sum, err := FileSHA256(path)
	if err != nil {
		return fmt.Errorf("hash %s: %w", path, err)
	}
	if !strings.EqualFold(sum, pin.SHA256) {
		return fmt.Errorf("temporal binary sha256 mismatch at %s: got %s, want %s; run go run ./scripts/fetch-temporal", path, sum, pin.SHA256)
	}
	ver, err := Version(path)
	if err != nil {
		return err
	}
	if !VersionMatches(ver, pin.Version) {
		return fmt.Errorf("temporal version mismatch at %s: got %q, want %q", path, ver, pin.Version)
	}
	return nil
}

func Locate(root string) (string, error) {
	m, pin, err := Pinned(root)
	if err != nil {
		return "", err
	}
	if env := strings.TrimSpace(os.Getenv("AGENTOS_TEMPORAL_BIN")); env != "" {
		st, statErr := os.Stat(env)
		if statErr != nil || st.IsDir() {
			return "", fmt.Errorf("AGENTOS_TEMPORAL_BIN=%q does not exist or is a directory", env)
		}
		ver, verErr := Version(env)
		if verErr != nil {
			return "", fmt.Errorf("AGENTOS_TEMPORAL_BIN=%q is not runnable: %w", env, verErr)
		}
		if !VersionMatches(ver, m.Version) {
			return "", fmt.Errorf("AGENTOS_TEMPORAL_BIN=%q version %q does not match pinned temporal %s", env, ver, m.Version)
		}
		return env, nil
	}
	pinnedPath := filepath.Join(root, filepath.FromSlash(pin.Path))
	if _, statErr := os.Stat(pinnedPath); statErr == nil {
		if err := VerifyPinned(pinnedPath, pin); err != nil {
			return "", err
		}
		return pinnedPath, nil
	}
	if p, lookErr := exec.LookPath("temporal"); lookErr == nil {
		ver, verErr := Version(p)
		if verErr != nil {
			return "", fmt.Errorf("temporal on PATH at %s is not runnable: %w", p, verErr)
		}
		if !VersionMatches(ver, m.Version) {
			return "", fmt.Errorf("temporal on PATH at %s version %q does not match pinned temporal %s; run go run ./scripts/fetch-temporal", p, ver, m.Version)
		}
		return p, nil
	}
	return "", fmt.Errorf("Temporal CLI %s not found: missing %s, AGENTOS_TEMPORAL_BIN unset, and no temporal on PATH; run go run ./scripts/fetch-temporal", m.Version, pin.Path)
}

func DownloadURL(version string) (string, error) {
	key := PlatformKey()
	switch key {
	case "windows-amd64":
		return fmt.Sprintf("https://github.com/temporalio/cli/releases/download/v%s/temporal_cli_%s_windows_amd64.zip", version, version), nil
	case "linux-amd64":
		return fmt.Sprintf("https://github.com/temporalio/cli/releases/download/v%s/temporal_cli_%s_linux_amd64.tar.gz", version, version), nil
	}
	return "", errors.New("no pinned temporal download available for " + key)
}
