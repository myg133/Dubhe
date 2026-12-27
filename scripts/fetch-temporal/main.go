package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"agentos/shared/temporalcli"
)

func main() {
	os.Exit(run())
}

func run() int {
	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "fetch-temporal:", err)
		return 1
	}
	manifest, pin, err := temporalcli.Pinned(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fetch-temporal:", err)
		return 1
	}
	target := filepath.Join(root, filepath.FromSlash(pin.Path))
	if _, statErr := os.Stat(target); statErr == nil {
		if err := temporalcli.VerifyPinned(target, pin); err != nil {
			fmt.Fprintln(os.Stderr, "fetch-temporal:", err)
			return 1
		}
		fmt.Printf("fetch-temporal: temporal %s already present and verified at %s sha256=%s\n", manifest.Version, pin.Path, pin.SHA256)
		return 0
	}
	url, err := temporalcli.DownloadURL(manifest.Version)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fetch-temporal:", err)
		return 1
	}
	tmpDir, err := os.MkdirTemp("", "agentos-temporal-fetch-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "fetch-temporal:", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)
	archivePath := filepath.Join(tmpDir, "temporal-release")
	if err := download(url, archivePath); err != nil {
		fmt.Fprintln(os.Stderr, "fetch-temporal:", err)
		return 1
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "fetch-temporal:", err)
		return 1
	}
	if err := extractForPlatform(archivePath, target); err != nil {
		fmt.Fprintln(os.Stderr, "fetch-temporal:", err)
		return 1
	}
	if err := os.Chmod(target, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "fetch-temporal:", err)
		return 1
	}
	if err := temporalcli.VerifyPinned(target, pin); err != nil {
		fmt.Fprintln(os.Stderr, "fetch-temporal:", err)
		return 1
	}
	fmt.Printf("fetch-temporal: downloaded temporal %s to %s sha256=%s\n", manifest.Version, pin.Path, pin.SHA256)
	return 0
}

func download(url, dst string) error {
	client := &http.Client{Timeout: 10 * time.Minute}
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

func extractForPlatform(archivePath, target string) error {
	switch temporalcli.PlatformKey() {
	case "windows-amd64":
		return extractZipBinary(archivePath, "temporal.exe", target)
	case "linux-amd64":
		return extractTarGzBinary(archivePath, "temporal", target)
	default:
		return fmt.Errorf("no extraction rule for %s", temporalcli.PlatformKey())
	}
}

func extractZipBinary(archivePath, member, target string) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("open zip: %w", err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if filepath.Base(f.Name) != member {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		defer rc.Close()
		out, err := os.Create(target)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, rc); err != nil {
			_ = out.Close()
			return err
		}
		return out.Close()
	}
	return fmt.Errorf("zip archive missing %s", member)
}

func extractTarGzBinary(archivePath, member, target string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("gzip: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("tar: %w", err)
		}
		if filepath.Base(hdr.Name) != member {
			continue
		}
		out, err := os.Create(target)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, tr); err != nil {
			_ = out.Close()
			return err
		}
		return out.Close()
	}
	return fmt.Errorf("tar archive missing %s", member)
}
