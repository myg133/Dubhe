package skillpack

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	maxFileSize      = 4 << 20
	maxPackageSize   = 8 << 20
	maxLintReport    = 1 << 20
	maxArchiveTotal  = maxPackageSize + maxLintReport
	archiveTimestamp = 0
)

type packageFile struct {
	Path string
	Data []byte
}

func fileSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func fileSHA256HexFromPrefixed(v string) string {
	return strings.TrimPrefix(v, "sha256:")
}

func packageDigestFromDigests(files []FileDigest) string {
	cp := make([]FileDigest, 0, len(files))
	for _, f := range files {
		if f.Path == LintReportName {
			continue
		}
		cp = append(cp, f)
	}
	sort.Slice(cp, func(i, j int) bool { return cp[i].Path < cp[j].Path })
	h := sha256.New()
	for _, f := range cp {
		fmt.Fprintf(h, "%s\x00%s\x00%d\n", f.Path, fileSHA256HexFromPrefixed(f.SHA256), f.Size)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func readPackageFile(dir, path string, d fs.DirEntry) (packageFile, bool, error) {
	if d.IsDir() {
		return packageFile{}, false, nil
	}
	rel, rerr := filepath.Rel(dir, path)
	if rerr != nil {
		return packageFile{}, false, rerr
	}
	rel = filepath.ToSlash(rel)
	info, ierr := d.Info()
	if ierr != nil {
		return packageFile{}, false, ierr
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return packageFile{}, false, newError(CodeSymlinkEntry, "package contains symlink: %s", rel)
	}
	if !info.Mode().IsRegular() {
		return packageFile{}, false, newError(CodeNonRegularFile, "package contains non-regular file: %s", rel)
	}
	if info.Size() > maxFileSize {
		return packageFile{}, false, newError(CodeFileTooLarge, "file exceeds 4 MiB: %s", rel)
	}
	data, derr := os.ReadFile(path)
	if derr != nil {
		return packageFile{}, false, derr
	}
	if int64(len(data)) > maxFileSize {
		return packageFile{}, false, newError(CodeFileTooLarge, "file exceeds 4 MiB: %s", rel)
	}
	return packageFile{Path: rel, Data: data}, true, nil
}

func walkErrorCode(err error) error {
	if e, ok := err.(*Error); ok {
		return e
	}
	return newError(CodePackNotFound, "collect package files: %v", err)
}

func collectPackageFiles(dir string) ([]packageFile, string, error) {
	var files []packageFile
	var total int64
	walkErr := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		f, ok, rerr := readPackageFile(dir, path, d)
		if rerr != nil {
			return rerr
		}
		if !ok {
			return nil
		}
		total += int64(len(f.Data))
		if total > maxPackageSize {
			return newError(CodePackageTooLarge, "package exceeds 8 MiB")
		}
		files = append(files, f)
		return nil
	})
	if walkErr != nil {
		return nil, "", walkErrorCode(walkErr)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	digests := make([]FileDigest, 0, len(files))
	for _, f := range files {
		digests = append(digests, FileDigest{Path: f.Path, Size: int64(len(f.Data)), SHA256: fileSHA256(f.Data)})
	}
	return files, packageDigestFromDigests(digests), nil
}

func buildDeterministicArchive(files []packageFile) ([]byte, error) {
	sorted := append([]packageFile(nil), files...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, newError(CodeArchiveInvalid, "create gzip writer: %v", err)
	}
	gz.Header.ModTime = time.Unix(archiveTimestamp, 0).UTC()
	gz.Header.OS = 255
	tw := tar.NewWriter(gz)
	for _, f := range sorted {
		hdr := &tar.Header{
			Typeflag: tar.TypeReg,
			Name:     f.Path,
			Mode:     0o644,
			Size:     int64(len(f.Data)),
			ModTime:  time.Unix(archiveTimestamp, 0).UTC(),
			Format:   tar.FormatPAX,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, newError(CodeArchiveInvalid, "write tar header %s: %v", f.Path, err)
		}
		if _, err := tw.Write(f.Data); err != nil {
			return nil, newError(CodeArchiveInvalid, "write tar entry %s: %v", f.Path, err)
		}
	}
	if err := tw.Close(); err != nil {
		return nil, newError(CodeArchiveInvalid, "close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		return nil, newError(CodeArchiveInvalid, "close gzip: %v", err)
	}
	return buf.Bytes(), nil
}

func hasWindowsDrivePrefix(name string) bool {
	if len(name) < 2 {
		return false
	}
	c := name[0]
	if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
		return false
	}
	return name[1] == ':'
}

func validateTarPath(name string) error {
	if name == "" {
		return newError(CodeTarInvalid, "empty tar entry name")
	}
	if strings.HasPrefix(name, "/") || hasWindowsDrivePrefix(name) {
		return newError(CodeTarAbsolutePath, "absolute tar entry path: %s", name)
	}
	if strings.Contains(name, "\\") {
		return newError(CodeTarPathTraversal, "tar entry contains backslash: %s", name)
	}
	for i := 0; i < len(name); i++ {
		if name[i] < 0x20 || name[i] == 0x7f {
			return newError(CodeTarInvalid, "tar entry contains control character")
		}
	}
	parts := strings.Split(name, "/")
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return newError(CodeTarPathTraversal, "unsafe tar entry path: %s", name)
		}
	}
	return nil
}

func readTarEntry(tr *tar.Reader, size int64) ([]byte, error) {
	if size < 0 {
		return nil, newError(CodeTarInvalid, "negative tar entry size")
	}
	data, err := io.ReadAll(io.LimitReader(tr, size+1))
	if err != nil {
		return nil, newError(CodeTarInvalid, "read tar entry: %v", err)
	}
	if int64(len(data)) != size {
		return nil, newError(CodeTarInvalid, "tar entry size mismatch")
	}
	return data, nil
}

func validateTarHeader(hdr *tar.Header, seen map[string][]byte) error {
	if err := validateTarPath(hdr.Name); err != nil {
		return err
	}
	if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
		return newError(CodeTarSymlinkEntry, "tar contains link entry: %s", hdr.Name)
	}
	if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
		return newError(CodeTarNonRegular, "tar contains non-regular entry: %s", hdr.Name)
	}
	if hdr.Size > maxFileSize {
		return newError(CodeFileTooLarge, "tar entry exceeds 4 MiB: %s", hdr.Name)
	}
	if _, exists := seen[hdr.Name]; exists {
		return newError(CodeTarDuplicateEntry, "tar contains duplicate entry: %s", hdr.Name)
	}
	return nil
}

func parseDeterministicArchive(data []byte) (map[string][]byte, error) {
	br := bytes.NewReader(data)
	gz, err := gzip.NewReader(br)
	if err != nil {
		return nil, newError(CodeArchiveInvalid, "open gzip: %v", err)
	}
	gz.Multistream(false)
	tr := tar.NewReader(gz)
	out := map[string][]byte{}
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, newError(CodeTarInvalid, "read tar header: %v", err)
		}
		if verr := validateTarHeader(hdr, out); verr != nil {
			return nil, verr
		}
		content, rerr := readTarEntry(tr, hdr.Size)
		if rerr != nil {
			return nil, rerr
		}
		total += int64(len(content))
		if total > maxArchiveTotal {
			return nil, newError(CodePackageTooLarge, "archive total size exceeds bound")
		}
		out[hdr.Name] = content
	}
	if _, err := io.Copy(io.Discard, gz); err != nil {
		return nil, newError(CodeArchiveInvalid, "verify gzip trailer: %v", err)
	}
	if err := gz.Close(); err != nil {
		return nil, newError(CodeArchiveInvalid, "close gzip: %v", err)
	}
	if br.Len() != 0 {
		return nil, newError(CodeArchiveInvalid, "archive has %d trailing byte(s) after gzip stream", br.Len())
	}
	return out, nil
}

func readPackFile(dir, path, absManifest string, d fs.DirEntry) (string, []byte, bool, error) {
	if d.IsDir() {
		return "", nil, false, nil
	}
	absPath, _ := filepath.Abs(path)
	if absPath == absManifest {
		return "", nil, false, nil
	}
	rel, rerr := filepath.Rel(dir, path)
	if rerr != nil {
		return "", nil, false, rerr
	}
	rel = filepath.ToSlash(rel)
	info, ierr := d.Info()
	if ierr != nil {
		return "", nil, false, ierr
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", nil, false, newError(CodeSymlinkEntry, "pack directory contains symlink: %s", rel)
	}
	if !info.Mode().IsRegular() {
		return "", nil, false, newError(CodeNonRegularFile, "pack directory contains non-regular file: %s", rel)
	}
	if info.Size() > maxFileSize {
		return "", nil, false, newError(CodeFileTooLarge, "file exceeds 4 MiB: %s", rel)
	}
	raw, rerr := os.ReadFile(path)
	if rerr != nil {
		return "", nil, false, rerr
	}
	return rel, raw, true, nil
}

func readPackDirectory(dir, manifestPath string) (map[string][]byte, error) {
	out := map[string][]byte{}
	absManifest, _ := filepath.Abs(manifestPath)
	walkErr := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, raw, ok, rerr := readPackFile(dir, path, absManifest, d)
		if rerr != nil {
			return rerr
		}
		if ok {
			out[rel] = raw
		}
		return nil
	})
	if walkErr != nil {
		if e, ok := walkErr.(*Error); ok {
			return nil, e
		}
		return nil, newError(CodePackNotFound, "read pack directory: %v", walkErr)
	}
	return out, nil
}
