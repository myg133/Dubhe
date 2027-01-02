package touchpoint

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func writePackArchive(t *testing.T, path string, entries map[string][]byte) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, data := range entries {
		hdr := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMaterializePackEntriesAndManifestLimits(t *testing.T) {
	t.Run("entry count limit", func(t *testing.T) {
		src := t.TempDir()
		entries := map[string][]byte{}
		for i := 0; i < maxPackEntries+1; i++ {
			entries["f"+strconv.Itoa(i)+".txt"] = []byte("x")
		}
		writePackArchive(t, filepath.Join(src, "demo-1.0.0.tar.gz"), entries)
		if err := os.WriteFile(filepath.Join(src, "pack-manifest.json"), []byte(`{}`), 0o644); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "store", "demo", "1.0.0")
		ok, err := materializePackVersion(src, "demo", "1.0.0", target)
		if ok || err == nil || !strings.Contains(err.Error(), "too many entries") {
			t.Fatalf("entry count limit must reject: ok=%v err=%v", ok, err)
		}
		if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
			t.Fatalf("rejected extraction must clean target: %v", statErr)
		}
	})
	t.Run("manifest size limit", func(t *testing.T) {
		src := t.TempDir()
		writePackArchive(t, filepath.Join(src, "demo-1.0.0.tar.gz"), map[string][]byte{"manifest.json": []byte(`{}`)})
		big := bytes.Repeat([]byte("a"), maxPackManifestBytes+1)
		if err := os.WriteFile(filepath.Join(src, "pack-manifest.json"), big, 0o644); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "store", "demo", "1.0.0")
		ok, err := materializePackVersion(src, "demo", "1.0.0", target)
		if ok || err == nil || !strings.Contains(err.Error(), "manifest exceeds size bound") {
			t.Fatalf("manifest size limit must reject: ok=%v err=%v", ok, err)
		}
		if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
			t.Fatalf("rejected materialize must not leave target: %v", statErr)
		}
	})
}
