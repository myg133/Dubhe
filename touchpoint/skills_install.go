package touchpoint

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxPackEntryBytes    = 4 << 20
	maxPackArchiveBytes  = 9 << 20
	maxPackEntries       = 512
	maxPackManifestBytes = 1 << 20
)

func materializePackVersion(versionSrc, skillID, version, target string) (bool, error) {
	archivePath := filepath.Join(versionSrc, skillID+"-"+version+".tar.gz")
	manifestPath := filepath.Join(versionSrc, "pack-manifest.json")
	if _, err := os.Stat(archivePath); err != nil {
		return false, nil
	}
	manifestInfo, err := os.Stat(manifestPath)
	if err != nil {
		return false, nil
	}
	if manifestInfo.Size() > maxPackManifestBytes {
		return false, fmt.Errorf("pack manifest exceeds size bound")
	}
	if err := extractPackArchive(archivePath, target); err != nil {
		_ = os.RemoveAll(target)
		return false, err
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		_ = os.RemoveAll(target)
		return false, err
	}
	if len(raw) > maxPackManifestBytes {
		_ = os.RemoveAll(target)
		return false, fmt.Errorf("pack manifest exceeds size bound")
	}
	if err := os.WriteFile(filepath.Join(target, "pack-manifest.json"), raw, 0o644); err != nil {
		_ = os.RemoveAll(target)
		return false, err
	}
	return true, nil
}

func extractPackArchive(archivePath, target string) error {
	raw, err := os.ReadFile(archivePath)
	if err != nil {
		return err
	}
	if len(raw) > maxPackArchiveBytes {
		return fmt.Errorf("pack archive exceeds size bound")
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("open pack archive: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	if err := os.MkdirAll(target, 0o755); err != nil {
		return err
	}
	total := int64(0)
	count := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read pack archive: %w", err)
		}
		count++
		if count > maxPackEntries {
			return fmt.Errorf("pack archive contains too many entries")
		}
		if err := extractPackEntry(tr, hdr, target, &total); err != nil {
			return err
		}
	}
}

func extractPackEntry(tr *tar.Reader, hdr *tar.Header, target string, total *int64) error {
	name, err := validatePackHeader(hdr)
	if err != nil {
		return err
	}
	*total += hdr.Size
	if *total > maxPackArchiveBytes {
		return fmt.Errorf("pack archive content exceeds size bound")
	}
	data, err := io.ReadAll(io.LimitReader(tr, hdr.Size+1))
	if err != nil {
		return err
	}
	if int64(len(data)) != hdr.Size {
		return fmt.Errorf("pack archive entry truncated")
	}
	dest := filepath.Join(target, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dest, data, 0o644)
}

func validatePackHeader(hdr *tar.Header) (string, error) {
	if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
		return "", fmt.Errorf("pack archive contains non-regular entry")
	}
	if hdr.Size < 0 || hdr.Size > maxPackEntryBytes {
		return "", fmt.Errorf("pack archive entry exceeds size bound")
	}
	name := filepath.ToSlash(hdr.Name)
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") || hasDrivePrefix(name) {
		return "", fmt.Errorf("unsafe pack archive path")
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("unsafe pack archive path")
		}
	}
	return name, nil
}

func hasDrivePrefix(name string) bool {
	if len(name) < 2 {
		return false
	}
	c := name[0]
	if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
		return false
	}
	return name[1] == ':'
}
