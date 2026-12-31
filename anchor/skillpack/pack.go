package skillpack

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"agentos/anchor/lint"
)

type packAuth struct {
	Tier        string
	Draft       bool
	PublisherID string
	Key         *PublisherKey
	Review      *Review
}

type preparedPack struct {
	rep           *lint.Report
	skillID       string
	version       string
	archiveFiles  []packageFile
	packageDigest string
	archiveData   []byte
}

var manifestTopKeys = map[string]bool{
	"schema": true, "skill_id": true, "version": true, "publisher_id": true, "trust_tier": true,
	"draft": true, "key_id": true, "signature_alg": true, "created_at_ms": true,
	"package_digest": true, "lint_report_digest": true, "linter_version": true,
	"archive_sha256": true, "files": true, "review": true, "previous_version_digest": true, "signature": true,
}

var manifestFileKeys = map[string]bool{"path": true, "size": true, "sha256": true}

var manifestReviewKeys = map[string]bool{"reviewer": true, "reviewed_at_ms": true, "note": true}

func checkManifestKey(allowed, seen map[string]bool, key string) error {
	low := strings.ToLower(key)
	if seen[low] {
		return newError(CodeManifestDuplicateKey, "duplicate manifest JSON key %q", key)
	}
	seen[low] = true
	if !allowed[key] {
		return newError(CodeManifestUnknownField, "manifest contains unknown or non-canonical field %q", key)
	}
	return nil
}

func skipJSONValue(dec *json.Decoder) error {
	var v json.RawMessage
	if err := dec.Decode(&v); err != nil {
		return newError(CodeManifestInvalid, "parse manifest: %v", err)
	}
	return nil
}

func validateObjectBody(dec *json.Decoder, allowed map[string]bool) error {
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return newError(CodeManifestInvalid, "parse manifest: %v", err)
		}
		key, ok := tok.(string)
		if !ok {
			return newError(CodeManifestInvalid, "manifest object key is not a string")
		}
		if err := checkManifestKey(allowed, seen, key); err != nil {
			return err
		}
		if err := skipJSONValue(dec); err != nil {
			return err
		}
	}
	if _, err := dec.Token(); err != nil {
		return newError(CodeManifestInvalid, "parse manifest: %v", err)
	}
	return nil
}

func validateManifestFilesValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return newError(CodeManifestInvalid, "parse manifest: %v", err)
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '[' {
		return newError(CodeManifestInvalid, "manifest files must be a JSON array")
	}
	for dec.More() {
		tok, err = dec.Token()
		if err != nil {
			return newError(CodeManifestInvalid, "parse manifest: %v", err)
		}
		delim, ok = tok.(json.Delim)
		if !ok || delim != '{' {
			return newError(CodeManifestInvalid, "manifest files entries must be objects")
		}
		if err := validateObjectBody(dec, manifestFileKeys); err != nil {
			return err
		}
	}
	if _, err := dec.Token(); err != nil {
		return newError(CodeManifestInvalid, "parse manifest: %v", err)
	}
	return nil
}

func validateManifestReviewValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return newError(CodeManifestInvalid, "parse manifest: %v", err)
	}
	if tok == nil {
		return nil
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return newError(CodeManifestInvalid, "manifest review must be an object or null")
	}
	return validateObjectBody(dec, manifestReviewKeys)
}

func validateManifestJSONKeys(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return newError(CodeManifestInvalid, "parse manifest: %v", err)
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return newError(CodeManifestInvalid, "manifest must be a JSON object")
	}
	seen := map[string]bool{}
	for dec.More() {
		tok, err = dec.Token()
		if err != nil {
			return newError(CodeManifestInvalid, "parse manifest: %v", err)
		}
		key, ok := tok.(string)
		if !ok {
			return newError(CodeManifestInvalid, "manifest object key is not a string")
		}
		if err := checkManifestKey(manifestTopKeys, seen, key); err != nil {
			return err
		}
		switch key {
		case "files":
			err = validateManifestFilesValue(dec)
		case "review":
			err = validateManifestReviewValue(dec)
		default:
			err = skipJSONValue(dec)
		}
		if err != nil {
			return err
		}
	}
	if _, err := dec.Token(); err != nil {
		return newError(CodeManifestInvalid, "parse manifest: %v", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return newError(CodeManifestInvalid, "manifest has trailing data")
	}
	return nil
}

func decodeStrictManifest(raw []byte) (*Manifest, error) {
	if err := validateManifestJSONKeys(raw); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		if strings.Contains(err.Error(), "unknown field") {
			return nil, newError(CodeManifestUnknownField, "manifest contains unknown field: %v", err)
		}
		return nil, newError(CodeManifestInvalid, "parse manifest: %v", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, newError(CodeManifestInvalid, "manifest has trailing data")
	}
	return &m, nil
}

func canonicalManifestBytes(m *Manifest) ([]byte, error) {
	cp := *m
	cp.Signature = ""
	return json.Marshal(cp)
}

func encodeManifestFile(m *Manifest) ([]byte, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, newError(CodeManifestInvalid, "encode manifest: %v", err)
	}
	return append(raw, '\n'), nil
}

func validateReview(review *Review) error {
	if review == nil {
		return newError(CodeSharedReviewMissing, "shared tier requires human review fields")
	}
	if strings.TrimSpace(review.Reviewer) == "" || review.ReviewedAtMs <= 0 || strings.TrimSpace(review.Note) == "" {
		return newError(CodeSharedReviewIncomplete, "shared review requires reviewer, reviewed_at_ms and note")
	}
	return nil
}

func validateTierAndReview(opts PackOptions) (string, error) {
	tier := strings.TrimSpace(opts.Tier)
	switch tier {
	case TierOfficial, TierSystemOwner, TierShared:
	default:
		return "", newError(CodePackTierInvalid, "tier must be official, system-owner or shared")
	}
	hasReview := strings.TrimSpace(opts.Reviewer) != "" || opts.ReviewedAtMs != 0 || strings.TrimSpace(opts.ReviewNote) != ""
	if tier != TierShared && hasReview {
		return "", newError(CodeReviewNotAllowed, "review fields are only allowed for shared tier")
	}
	return tier, nil
}

func loadSignerKeyAndTrust(opts PackOptions, tier string) (*PublisherKey, *TrustStore, error) {
	key, err := LoadPublisherKey(opts.KeyFile)
	if err != nil {
		return nil, nil, err
	}
	if tier == TierOfficial {
		return key, nil, nil
	}
	if strings.TrimSpace(opts.TrustFile) == "" {
		return nil, nil, newError(CodeTrustStoreMissing, "tier %s requires --trust trust store", tier)
	}
	trust, err := LoadTrustStore(opts.TrustFile)
	if err != nil {
		return nil, nil, err
	}
	return key, trust, nil
}

func verifyPackAuthorization(tier, publisher string, key *PublisherKey, trust *TrustStore) error {
	root, err := authorizeTrustKey(tier, key.KeyID, trust)
	if err != nil {
		return err
	}
	if err := checkTrustKeyUsable(root, publisher, time.Now().UnixMilli()); err != nil {
		return err
	}
	rootPub, err := publicKeyOfTrustKey(root)
	if err != nil {
		return err
	}
	if !rootPub.Equal(key.Public) {
		return newError(CodeTrustRootMismatch, "signing key public key does not match trust root %s", root.KeyID)
	}
	return nil
}

func buildSharedReview(opts PackOptions) (*Review, error) {
	if strings.TrimSpace(opts.Reviewer) == "" && opts.ReviewedAtMs == 0 && strings.TrimSpace(opts.ReviewNote) == "" {
		return nil, newError(CodeSharedReviewMissing, "shared tier requires --reviewer, --reviewed-at-ms and --review-note")
	}
	review := &Review{
		Reviewer:     strings.TrimSpace(opts.Reviewer),
		ReviewedAtMs: opts.ReviewedAtMs,
		Note:         strings.TrimSpace(opts.ReviewNote),
	}
	if err := validateReview(review); err != nil {
		return nil, err
	}
	return review, nil
}

func resolveSignedAuth(opts PackOptions) (*packAuth, error) {
	tier, err := validateTierAndReview(opts)
	if err != nil {
		return nil, err
	}
	publisher := strings.TrimSpace(opts.PublisherID)
	if publisher == "" {
		return nil, newError(CodePublisherRequired, "publisher_id is required for signed packs")
	}
	key, trust, err := loadSignerKeyAndTrust(opts, tier)
	if err != nil {
		return nil, err
	}
	if err := verifyPackAuthorization(tier, publisher, key, trust); err != nil {
		return nil, err
	}
	auth := &packAuth{Tier: tier, PublisherID: publisher, Key: key}
	if tier == TierShared {
		review, rerr := buildSharedReview(opts)
		if rerr != nil {
			return nil, rerr
		}
		auth.Review = review
	}
	return auth, nil
}

func resolvePackAuth(opts PackOptions) (*packAuth, error) {
	if !opts.Unsigned {
		return resolveSignedAuth(opts)
	}
	if strings.TrimSpace(opts.PublisherID) != "" {
		return nil, newError(CodeDraftIdentityConflict, "unsigned draft must not set --publisher-id; draft publisher_id is always draft")
	}
	if opts.Tier != "" || opts.KeyFile != "" || opts.Reviewer != "" || opts.ReviewedAtMs != 0 || opts.ReviewNote != "" {
		return nil, newError(CodeTierConflict, "unsigned draft must not be combined with tier, key file or review fields")
	}
	return &packAuth{Tier: TierDraft, Draft: true, PublisherID: TierDraft}, nil
}

func normalizeLintReport(rep *lint.Report, skillID, version, versionDir string) {
	target := skillID + "/" + version
	prefix := versionDir + "/"
	rep.Target = target
	rep.AnchorConfig = ""
	for i := range rep.Packages {
		pr := &rep.Packages[i]
		pr.Target = target
		for j := range pr.Results {
			f := pr.Results[j].File
			if f == versionDir {
				pr.Results[j].File = target
			} else if strings.HasPrefix(f, prefix) {
				pr.Results[j].File = target + "/" + f[len(prefix):]
			}
		}
	}
	rep.ReportDigest = lint.ComputeReportDigest(*rep)
}

func checkReservedFiles(files []packageFile) error {
	for _, f := range files {
		if f.Path == LintReportName || f.Path == ManifestFileName {
			return newError(CodeReservedFileConflict, "skill package must not contain reserved file %s", f.Path)
		}
	}
	return nil
}

func checkDigestStore(storeDir, skillID, version, packageDigest string) error {
	if strings.TrimSpace(storeDir) == "" {
		return nil
	}
	target := filepath.Join(storeDir, skillID, version)
	info, err := os.Stat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return newError(CodeVersionDigestMismatch, "stat digest store target: %v", err)
	}
	if !info.IsDir() {
		return newError(CodeVersionDigestMismatch, "digest store target is not a directory: %s", target)
	}
	_, digest, cerr := collectPackageFiles(target)
	if cerr != nil {
		return newError(CodeVersionDigestMismatch, "read digest store package: %v", cerr)
	}
	if digest != packageDigest {
		return newError(CodeVersionDigestMismatch, "version %s@%s already exists with digest %s, refusing %s", skillID, version, digest, packageDigest)
	}
	return nil
}

func checkExistingOutDir(manifestPath, archivePath, skillID, version, packageDigest string, archiveData []byte) error {
	raw, err := os.ReadFile(manifestPath)
	if err == nil {
		existing, derr := decodeStrictManifest(raw)
		if derr != nil {
			return newError(CodeOutDirConflict, "existing pack-manifest.json is invalid")
		}
		if existing.SkillID != skillID || existing.Version != version {
			return newError(CodeOutDirConflict, "out dir already holds %s@%s", existing.SkillID, existing.Version)
		}
		if existing.PackageDigest != packageDigest {
			return newError(CodeVersionDigestMismatch, "version %s@%s already packed with digest %s, refusing %s", skillID, version, existing.PackageDigest, packageDigest)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return newError(CodeOutDirConflict, "check existing manifest: %v", err)
	}
	if oldArchive, aerr := os.ReadFile(archivePath); aerr == nil && !bytes.Equal(oldArchive, archiveData) {
		return newError(CodeOutDirConflict, "out dir already holds a different archive without manifest: %s", archivePath)
	}
	return nil
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func normalizeSkillManifestFiles(files []packageFile) []FileDigest {
	out := make([]FileDigest, 0, len(files))
	for _, f := range files {
		out = append(out, FileDigest{Path: f.Path, Size: int64(len(f.Data)), SHA256: fileSHA256(f.Data)})
	}
	return out
}

func lintSkillDirectory(absSkill string, opts PackOptions) (*lint.Report, string, string, error) {
	rep, err := lint.Lint(absSkill, lint.Options{Strict: true, WithDesktop: opts.WithDesktop, ConfigPath: opts.AnchorConfig})
	if err != nil {
		return nil, "", "", newError(CodePackLintFailed, "lint failed to run: %v", err)
	}
	if len(rep.Packages) != 1 {
		return nil, "", "", newError(CodeSkillDirInvalid, "pack expects exactly one skill package directory, got %d", len(rep.Packages))
	}
	if !rep.Strict || !rep.Passed || rep.Errors != 0 {
		return nil, "", "", newError(CodePackLintFailed, "lint --strict rejected package: %d error(s), %d warning(s)", rep.Errors, rep.Warnings)
	}
	pr := rep.Packages[0]
	skillID := strings.TrimSpace(pr.SkillID)
	version := strings.TrimSpace(pr.Version)
	if skillID == "" || version == "" {
		return nil, "", "", newError(CodeManifestInvalid, "skill manifest missing skill_id or version")
	}
	return rep, skillID, version, nil
}

func preparePackContent(absSkill string, opts PackOptions) (*preparedPack, error) {
	rep, skillID, version, err := lintSkillDirectory(absSkill, opts)
	if err != nil {
		return nil, err
	}
	files, packageDigest, err := collectPackageFiles(absSkill)
	if err != nil {
		return nil, err
	}
	if packageDigest != rep.Packages[0].PackageDigest {
		return nil, newError(CodePackageDigestMismatch, "package digest %s does not match lint report %s", packageDigest, rep.Packages[0].PackageDigest)
	}
	if err := checkReservedFiles(files); err != nil {
		return nil, err
	}
	normalizeLintReport(rep, skillID, version, filepath.Base(absSkill))
	lintRaw, err := json.Marshal(rep)
	if err != nil {
		return nil, newError(CodeLintReportInvalid, "encode lint report: %v", err)
	}
	lintRaw = append(lintRaw, '\n')
	archiveFiles := append(append([]packageFile(nil), files...), packageFile{Path: LintReportName, Data: lintRaw})
	sort.Slice(archiveFiles, func(i, j int) bool { return archiveFiles[i].Path < archiveFiles[j].Path })
	archiveData, err := buildDeterministicArchive(archiveFiles)
	if err != nil {
		return nil, err
	}
	return &preparedPack{
		rep:           rep,
		skillID:       skillID,
		version:       version,
		archiveFiles:  archiveFiles,
		packageDigest: packageDigest,
		archiveData:   archiveData,
	}, nil
}

func buildPackManifest(auth *packAuth, opts PackOptions, prep *preparedPack) *Manifest {
	manifest := &Manifest{
		Schema:                SchemaV1,
		SkillID:               prep.skillID,
		Version:               prep.version,
		PublisherID:           auth.PublisherID,
		TrustTier:             auth.Tier,
		Draft:                 auth.Draft,
		SignatureAlg:          AlgEd25519,
		CreatedAtMs:           opts.CreatedAtMs,
		PackageDigest:         prep.packageDigest,
		LintReportDigest:      prep.rep.ReportDigest,
		LinterVersion:         prep.rep.LinterVersion,
		ArchiveSHA256:         fileSHA256(prep.archiveData),
		Files:                 normalizeSkillManifestFiles(prep.archiveFiles),
		Review:                auth.Review,
		PreviousVersionDigest: opts.PreviousVersionDigest,
	}
	if auth.Draft {
		manifest.SignatureAlg = AlgNone
	}
	return manifest
}

func finalizeManifestSignature(manifest *Manifest, auth *packAuth) error {
	if auth.Draft {
		return nil
	}
	manifest.KeyID = auth.Key.KeyID
	canon, err := canonicalManifestBytes(manifest)
	if err != nil {
		return newError(CodeManifestInvalid, "canonicalize manifest: %v", err)
	}
	sig := ed25519.Sign(auth.Key.Private, canon)
	manifest.Signature = base64.StdEncoding.EncodeToString(sig)
	return nil
}

func resolveSkillDir(opts PackOptions) (string, error) {
	if strings.TrimSpace(opts.SkillDir) == "" {
		return "", newError(CodeSkillDirInvalid, "skill directory is required")
	}
	absSkill, err := filepath.Abs(opts.SkillDir)
	if err != nil {
		return "", newError(CodeSkillDirInvalid, "resolve skill directory: %v", err)
	}
	if info, serr := os.Stat(absSkill); serr != nil || !info.IsDir() {
		return "", newError(CodeSkillDirInvalid, "skill directory not found or not a directory: %s", opts.SkillDir)
	}
	return absSkill, nil
}

func resolveOutPaths(opts PackOptions, prep *preparedPack) (string, string, error) {
	outDir := strings.TrimSpace(opts.OutDir)
	if outDir == "" {
		outDir = "."
	}
	absOut, err := filepath.Abs(outDir)
	if err != nil {
		return "", "", newError(CodeOutDirConflict, "resolve out dir: %v", err)
	}
	archivePath := filepath.Join(absOut, prep.skillID+"-"+prep.version+".tar.gz")
	manifestPath := filepath.Join(absOut, ManifestFileName)
	return archivePath, manifestPath, nil
}

func Pack(opts PackOptions) (*PackResult, error) {
	auth, err := resolvePackAuth(opts)
	if err != nil {
		return nil, err
	}
	if opts.CreatedAtMs < 0 {
		return nil, newError(CodeUsage, "created_at_ms must be >= 0")
	}
	absSkill, err := resolveSkillDir(opts)
	if err != nil {
		return nil, err
	}
	prep, err := preparePackContent(absSkill, opts)
	if err != nil {
		return nil, err
	}
	archivePath, manifestPath, err := resolveOutPaths(opts, prep)
	if err != nil {
		return nil, err
	}
	if err := checkDigestStore(opts.DigestStore, prep.skillID, prep.version, prep.packageDigest); err != nil {
		return nil, err
	}
	if err := checkExistingOutDir(manifestPath, archivePath, prep.skillID, prep.version, prep.packageDigest, prep.archiveData); err != nil {
		return nil, err
	}
	manifest := buildPackManifest(auth, opts, prep)
	if err := finalizeManifestSignature(manifest, auth); err != nil {
		return nil, err
	}
	manifestRaw, err := encodeManifestFile(manifest)
	if err != nil {
		return nil, err
	}
	if err := writeFileAtomic(archivePath, prep.archiveData, 0o644); err != nil {
		return nil, newError(CodeArchiveInvalid, "write archive: %v", err)
	}
	if err := writeFileAtomic(manifestPath, manifestRaw, 0o644); err != nil {
		return nil, newError(CodeManifestInvalid, "write manifest: %v", err)
	}
	return &PackResult{
		OK:               true,
		SkillID:          prep.skillID,
		Version:          prep.version,
		TrustTier:        auth.Tier,
		Draft:            auth.Draft,
		KeyID:            manifest.KeyID,
		PublisherID:      auth.PublisherID,
		PackageDigest:    prep.packageDigest,
		ArchiveSHA256:    manifest.ArchiveSHA256,
		LintReportDigest: prep.rep.ReportDigest,
		ArchivePath:      archivePath,
		ManifestPath:     manifestPath,
		Signature:        manifest.Signature,
	}, nil
}
