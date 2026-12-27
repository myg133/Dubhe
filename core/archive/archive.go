package archive

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"agentos/core/objectstore"
)

type SkillFile struct {
	Path string `json:"path"`
	Data string `json:"data_base64"`
	Size int64  `json:"size"`
}

type SkillBundle struct {
	SkillID string      `json:"skill_id"`
	Version string      `json:"version"`
	Files   []SkillFile `json:"files"`
}

type SkillArchiveRef struct {
	SkillID string `json:"skill_id"`
	Version string `json:"version"`
	Digest  string `json:"digest"`
}

func ArchiveSkillPackages(ctx context.Context, store objectstore.Store, srcRoot string) ([]SkillArchiveRef, error) {
	if store == nil {
		return nil, fmt.Errorf("archive: object store is required")
	}
	entries, err := os.ReadDir(srcRoot)
	if err != nil {
		return nil, err
	}
	var refs []SkillArchiveRef
	for _, se := range entries {
		if !se.IsDir() {
			continue
		}
		skillID := se.Name()
		verEntries, err := os.ReadDir(filepath.Join(srcRoot, skillID))
		if err != nil {
			return nil, err
		}
		for _, ve := range verEntries {
			if !ve.IsDir() {
				continue
			}
			version := ve.Name()
			bundle, err := buildBundle(filepath.Join(srcRoot, skillID, version), skillID, version)
			if err != nil {
				return nil, err
			}
			raw, err := json.Marshal(bundle)
			if err != nil {
				return nil, err
			}
			digest, err := store.Put(ctx, raw)
			if err != nil {
				return nil, err
			}
			refs = append(refs, SkillArchiveRef{SkillID: skillID, Version: version, Digest: digest})
		}
	}
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].SkillID == refs[j].SkillID {
			return refs[i].Version < refs[j].Version
		}
		return refs[i].SkillID < refs[j].SkillID
	})
	return refs, nil
}

func buildBundle(dir, skillID, version string) (SkillBundle, error) {
	var bundle SkillBundle
	bundle.SkillID = skillID
	bundle.Version = version
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		bundle.Files = append(bundle.Files, SkillFile{
			Path: filepath.ToSlash(rel), Data: base64.StdEncoding.EncodeToString(data), Size: int64(len(data)),
		})
		return nil
	})
	if err != nil {
		return SkillBundle{}, err
	}
	sort.Slice(bundle.Files, func(i, j int) bool { return bundle.Files[i].Path < bundle.Files[j].Path })
	return bundle, nil
}

func ArchiveManifest(ctx context.Context, store objectstore.Store, manifest any) (string, error) {
	if store == nil {
		return "", fmt.Errorf("archive: object store is required")
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		return "", err
	}
	return store.Put(ctx, raw)
}

func RestoreSkillPackage(ctx context.Context, store objectstore.Store, digest, targetRoot string) (string, error) {
	raw, err := store.Get(ctx, digest)
	if err != nil {
		return "", err
	}
	var bundle SkillBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return "", fmt.Errorf("archive: decode skill bundle: %w", err)
	}
	if strings.TrimSpace(bundle.SkillID) == "" || strings.TrimSpace(bundle.Version) == "" {
		return "", fmt.Errorf("archive: skill bundle missing id/version")
	}
	dir := filepath.Join(targetRoot, bundle.SkillID, bundle.Version)
	for _, f := range bundle.Files {
		rel := filepath.Clean(filepath.FromSlash(f.Path))
		if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return "", fmt.Errorf("archive: skill bundle path escapes root")
		}
		data, err := base64.StdEncoding.DecodeString(f.Data)
		if err != nil {
			return "", fmt.Errorf("archive: decode skill file: %w", err)
		}
		target := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return "", err
		}
	}
	return dir, nil
}
