package skillpack

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"agentos/anchor/lint"
)

var (
	skillIDPattern    = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)
	versionPattern    = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.+-]+)?$`)
	digestPattern     = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	archiveNameSuffix = ".tar.gz"
)

func setResultFromManifest(res *VerifyResult, m *Manifest) {
	res.SkillID = m.SkillID
	res.Version = m.Version
	res.TrustTier = m.TrustTier
	res.Draft = m.Draft
	res.UnsignedDraft = m.Draft
	res.KeyID = m.KeyID
	res.PublisherID = m.PublisherID
	res.PackageDigest = m.PackageDigest
	res.ArchiveSHA256 = m.ArchiveSHA256
	res.LintReportDigest = m.LintReportDigest
	res.LinterVersion = m.LinterVersion
}

func validateManifestIDs(m *Manifest) error {
	if m.Schema != SchemaV1 {
		return newError(CodeManifestInvalid, "unsupported schema %q", m.Schema)
	}
	if !skillIDPattern.MatchString(m.SkillID) {
		return newError(CodeManifestInvalid, "invalid skill_id %q", m.SkillID)
	}
	if !versionPattern.MatchString(m.Version) || strings.Contains(m.Version, "..") {
		return newError(CodeManifestInvalid, "invalid version %q", m.Version)
	}
	if !digestPattern.MatchString(m.PackageDigest) {
		return newError(CodeManifestInvalid, "invalid package_digest")
	}
	if !digestPattern.MatchString(m.LintReportDigest) {
		return newError(CodeManifestInvalid, "invalid lint_report_digest")
	}
	if !digestPattern.MatchString(m.ArchiveSHA256) {
		return newError(CodeManifestInvalid, "invalid archive_sha256")
	}
	if strings.TrimSpace(m.LinterVersion) == "" {
		return newError(CodeManifestInvalid, "linter_version is required")
	}
	return nil
}

func validateManifestFiles(m *Manifest) error {
	if len(m.Files) == 0 {
		return newError(CodeManifestInvalid, "manifest files list is empty")
	}
	seen := map[string]bool{}
	for _, f := range m.Files {
		if verr := validateTarPath(f.Path); verr != nil {
			return newError(CodeManifestInvalid, "unsafe manifest file path %q", f.Path)
		}
		if seen[f.Path] {
			return newError(CodeManifestInvalid, "duplicate manifest file path %s", f.Path)
		}
		seen[f.Path] = true
		if f.Size < 0 {
			return newError(CodeManifestInvalid, "negative size for %s", f.Path)
		}
		if !digestPattern.MatchString(f.SHA256) {
			return newError(CodeManifestInvalid, "invalid sha256 for %s", f.Path)
		}
	}
	for _, required := range []string{"manifest.json", "SKILL.md", LintReportName} {
		if !seen[required] {
			return newError(CodeFileMissing, "manifest files list missing %s", required)
		}
	}
	return nil
}

func validateManifestMode(m *Manifest) (bool, error) {
	if m.Draft {
		if m.TrustTier != TierDraft || m.SignatureAlg != AlgNone || m.Signature != "" || m.KeyID != "" {
			return false, newError(CodeDraftMarkerInvalid, "unsigned draft must carry tier=draft, alg=none, empty key_id and signature")
		}
		if m.PublisherID != "" && m.PublisherID != TierDraft {
			return false, newError(CodeDraftPublisherInvalid, "unsigned draft publisher_id must be empty or draft, got %q", m.PublisherID)
		}
		if m.Review != nil {
			return false, newError(CodeDraftReviewInvalid, "unsigned draft must not carry review fields")
		}
		return true, nil
	}
	switch m.TrustTier {
	case TierOfficial, TierSystemOwner, TierShared:
	default:
		return false, newError(CodeTrustTierInvalid, "unsupported trust_tier %q", m.TrustTier)
	}
	if m.SignatureAlg != AlgEd25519 {
		return false, newError(CodeSignatureAlgInvalid, "signed pack must use ed25519, got %q", m.SignatureAlg)
	}
	if strings.TrimSpace(m.Signature) == "" {
		return false, newError(CodeSignatureMissing, "signed pack is missing signature")
	}
	if strings.TrimSpace(m.KeyID) == "" {
		return false, newError(CodeManifestInvalid, "signed pack is missing key_id")
	}
	if strings.TrimSpace(m.PublisherID) == "" {
		return false, newError(CodeManifestInvalid, "signed pack is missing publisher_id")
	}
	return false, nil
}

func verifyManifestSignature(m *Manifest, key TrustKey) error {
	pub, err := publicKeyOfTrustKey(key)
	if err != nil {
		return err
	}
	canon, cerr := canonicalManifestBytes(m)
	if cerr != nil {
		return newError(CodeManifestInvalid, "canonicalize manifest: %v", cerr)
	}
	sig, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(m.Signature))
	if derr != nil || len(sig) != ed25519.SignatureSize {
		return newError(CodeSignatureInvalid, "signature is not valid ed25519 base64")
	}
	if !ed25519.Verify(pub, canon, sig) {
		return newError(CodeSignatureInvalid, "ed25519 signature verification failed")
	}
	return nil
}

func verifySignedManifest(m *Manifest, opts VerifyOptions) error {
	var store *TrustStore
	if m.TrustTier != TierOfficial && strings.TrimSpace(opts.TrustFile) != "" {
		loaded, err := LoadTrustStore(opts.TrustFile)
		if err != nil {
			return err
		}
		store = loaded
	}
	key, err := authorizeTrustKey(m.TrustTier, m.KeyID, store)
	if err != nil {
		return err
	}
	nowMs := opts.NowMs
	if nowMs <= 0 {
		nowMs = time.Now().UnixMilli()
	}
	if err := checkTrustKeyUsable(key, m.PublisherID, nowMs); err != nil {
		return err
	}
	if err := verifyManifestSignature(m, key); err != nil {
		return err
	}
	if m.TrustTier == TierShared {
		if err := validateReview(m.Review); err != nil {
			return err
		}
		if store != nil {
			pinKey := m.SkillID + "@" + m.Version
			if pinned, ok := store.PinnedDigests[pinKey]; ok && pinned != m.PackageDigest {
				return newError(CodePinDigestMismatch, "package digest %s does not match pinned digest %s for %s", m.PackageDigest, pinned, pinKey)
			}
		}
	}
	return nil
}

func sortedEntryNames(entries map[string][]byte) []string {
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func manifestFileMap(m *Manifest) map[string]FileDigest {
	manifestFiles := map[string]FileDigest{}
	for _, f := range m.Files {
		manifestFiles[f.Path] = f
	}
	return manifestFiles
}

func checkEntriesAgainstManifest(entries map[string][]byte, manifestFiles map[string]FileDigest) error {
	var total int64
	for _, name := range sortedEntryNames(entries) {
		data := entries[name]
		total += int64(len(data))
		if total > maxArchiveTotal {
			return newError(CodePackageTooLarge, "package content exceeds size bound")
		}
		f, ok := manifestFiles[name]
		if !ok {
			return newError(CodeFileExtra, "archive contains extra file not in manifest: %s", name)
		}
		if f.Size != int64(len(data)) || f.SHA256 != fileSHA256(data) {
			return newError(CodeFileDigestMismatch, "file %s does not match manifest digest/size", name)
		}
	}
	return nil
}

func checkManifestFilesAgainstEntries(entries map[string][]byte, m *Manifest) error {
	for _, f := range m.Files {
		if f.Path == LintReportName {
			continue
		}
		data, ok := entries[f.Path]
		if !ok {
			return newError(CodeFileMissing, "manifest file missing from package: %s", f.Path)
		}
		if f.Size != int64(len(data)) || f.SHA256 != fileSHA256(data) {
			return newError(CodeFileDigestMismatch, "file %s does not match manifest digest/size", f.Path)
		}
	}
	if _, ok := entries[LintReportName]; !ok {
		return newError(CodeLintReportMissing, "lint_report.json is missing from package")
	}
	return nil
}

func verifySizeBounds(entries map[string][]byte) error {
	var skillTotal int64
	for name, data := range entries {
		if int64(len(data)) > maxFileSize {
			return newError(CodeFileTooLarge, "file exceeds 4 MiB: %s", name)
		}
		if name == LintReportName {
			if int64(len(data)) > maxLintReport {
				return newError(CodeFileTooLarge, "lint_report.json exceeds 1 MiB")
			}
			continue
		}
		skillTotal += int64(len(data))
	}
	if skillTotal > maxPackageSize {
		return newError(CodePackageTooLarge, "skill files exceed 8 MiB")
	}
	return nil
}

func compareEntriesWithManifest(entries map[string][]byte, m *Manifest) error {
	if err := checkEntriesAgainstManifest(entries, manifestFileMap(m)); err != nil {
		return err
	}
	if err := checkManifestFilesAgainstEntries(entries, m); err != nil {
		return err
	}
	return verifySizeBounds(entries)
}

func verifyPackageDigest(m *Manifest, entries map[string][]byte) error {
	if got := packageDigestFromDigests(m.Files); got != m.PackageDigest {
		return newError(CodePackageDigestMismatch, "package digest %s does not match manifest %s", got, m.PackageDigest)
	}
	actual := make([]FileDigest, 0, len(entries))
	for name, data := range entries {
		if name == LintReportName {
			continue
		}
		actual = append(actual, FileDigest{Path: name, Size: int64(len(data)), SHA256: fileSHA256(data)})
	}
	if got := packageDigestFromDigests(actual); got != m.PackageDigest {
		return newError(CodePackageDigestMismatch, "recomputed package digest %s does not match manifest %s", got, m.PackageDigest)
	}
	return nil
}

func verifyLintReport(m *Manifest, entries map[string][]byte) error {
	raw, ok := entries[LintReportName]
	if !ok {
		return newError(CodeLintReportMissing, "lint_report.json is missing from package")
	}
	var rep lint.Report
	if err := json.Unmarshal(raw, &rep); err != nil {
		return newError(CodeLintReportInvalid, "parse lint_report.json: %v", err)
	}
	if !rep.Strict {
		if m.TrustTier == TierShared {
			return newError(CodeSharedRequiresStrict, "shared tier requires a strict lint report")
		}
		return newError(CodeLintReportNotStrict, "lint report is not strict")
	}
	if !rep.Passed || rep.Errors != 0 {
		return newError(CodeLintReportNotPassed, "lint report did not pass")
	}
	if rep.ReportDigest == "" || rep.ReportDigest != m.LintReportDigest {
		return newError(CodeLintReportDigestMismatch, "lint report digest does not match manifest")
	}
	if lint.ComputeReportDigest(rep) != rep.ReportDigest {
		return newError(CodeLintReportDigestMismatch, "lint report digest does not match report contents")
	}
	if rep.LinterVersion != m.LinterVersion {
		return newError(CodeLinterVersionMismatch, "linter version %q does not match manifest %q", rep.LinterVersion, m.LinterVersion)
	}
	if len(rep.Packages) != 1 {
		return newError(CodeLintReportInvalid, "lint report must contain exactly one package, got %d", len(rep.Packages))
	}
	pkg := rep.Packages[0]
	if pkg.SkillID != m.SkillID || pkg.Version != m.Version {
		return newError(CodeLintReportInvalid, "lint report package %s@%s does not match manifest %s@%s", pkg.SkillID, pkg.Version, m.SkillID, m.Version)
	}
	if pkg.PackageDigest != m.PackageDigest {
		return newError(CodePackageDigestMismatch, "lint report package digest %s does not match manifest %s", pkg.PackageDigest, m.PackageDigest)
	}
	return nil
}

func verifySkillManifest(m *Manifest, entries map[string][]byte) error {
	raw, ok := entries["manifest.json"]
	if !ok {
		return newError(CodeSkillManifestInvalid, "skill manifest.json is missing")
	}
	var sm struct {
		SkillID string `json:"skill_id"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &sm); err != nil {
		return newError(CodeSkillManifestInvalid, "parse skill manifest.json: %v", err)
	}
	if sm.SkillID != m.SkillID || sm.Version != m.Version {
		return newError(CodeSkillManifestMismatch, "skill manifest %s@%s does not match pack manifest %s@%s", sm.SkillID, sm.Version, m.SkillID, m.Version)
	}
	return nil
}

func loadManifest(path string) (*Manifest, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, newError(CodeManifestMissing, "pack-manifest.json not found: %s", path)
		}
		return nil, newError(CodeManifestInvalid, "read manifest: %v", err)
	}
	return decodeStrictManifest(raw)
}

func loadPackDirectory(dir string, res *VerifyResult) (*Manifest, map[string][]byte, string, error) {
	manifestPath := res.manifestPath
	if strings.TrimSpace(manifestPath) == "" {
		manifestPath = filepath.Join(dir, ManifestFileName)
	}
	m, err := loadManifest(manifestPath)
	if err != nil {
		return nil, nil, "", err
	}
	setResultFromManifest(res, m)
	archivePath := filepath.Join(dir, m.SkillID+"-"+m.Version+archiveNameSuffix)
	info, aerr := os.Stat(archivePath)
	if aerr == nil && !info.IsDir() {
		res.Mode = "archive"
		return m, nil, archivePath, nil
	}
	res.Mode = "directory"
	return m, nil, manifestPath, nil
}

func Verify(opts VerifyOptions) (*VerifyResult, error) {
	res := &VerifyResult{OK: false}
	if strings.TrimSpace(opts.Path) == "" {
		e := newError(CodePackPathInvalid, "pack path is required")
		res.ReasonCode = e.Code
		res.Message = e.Message
		return res, e
	}
	res.manifestPath = strings.TrimSpace(opts.ManifestPath)
	result, err := verifyPath(opts, res)
	if err != nil {
		if pe, ok := err.(*Error); ok {
			res.ReasonCode = pe.Code
			res.Message = pe.Message
		} else {
			res.ReasonCode = "internal_error"
			res.Message = err.Error()
		}
		res.OK = false
		return res, err
	}
	return result, nil
}

func loadDirPack(opts VerifyOptions, res *VerifyResult) (*Manifest, string, string, error) {
	if res.manifestPath != "" {
		m, err := loadManifest(res.manifestPath)
		if err != nil {
			return nil, "", "", err
		}
		setResultFromManifest(res, m)
		candidate := filepath.Join(opts.Path, m.SkillID+"-"+m.Version+archiveNameSuffix)
		if ci, cerr := os.Stat(candidate); cerr == nil && !ci.IsDir() {
			res.Mode = "archive"
			return m, "archive", candidate, nil
		}
		res.Mode = "directory"
		return m, "directory", "", nil
	}
	m, _, archivePath, err := loadPackDirectory(opts.Path, res)
	if err != nil {
		return nil, "", "", err
	}
	return m, res.Mode, archivePath, nil
}

func loadFilePack(opts VerifyOptions, res *VerifyResult) (*Manifest, string, string, error) {
	if !strings.HasSuffix(strings.ToLower(opts.Path), archiveNameSuffix) {
		return nil, "", "", newError(CodePackPathInvalid, "pack file must be a .tar.gz archive: %s", opts.Path)
	}
	manifestPath := res.manifestPath
	if manifestPath == "" {
		manifestPath = filepath.Join(filepath.Dir(opts.Path), ManifestFileName)
	}
	m, err := loadManifest(manifestPath)
	if err != nil {
		return nil, "", "", err
	}
	setResultFromManifest(res, m)
	res.Mode = "archive"
	return m, "archive", opts.Path, nil
}

func loadPackForVerify(opts VerifyOptions, res *VerifyResult) (*Manifest, string, string, error) {
	info, err := os.Stat(opts.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", "", newError(CodePackNotFound, "pack path not found: %s", opts.Path)
		}
		return nil, "", "", newError(CodePackPathInvalid, "stat pack path: %v", err)
	}
	if info.IsDir() {
		return loadDirPack(opts, res)
	}
	return loadFilePack(opts, res)
}

func validateManifestAndMode(m *Manifest, opts VerifyOptions) (bool, error) {
	if err := validateManifestIDs(m); err != nil {
		return false, err
	}
	if err := validateManifestFiles(m); err != nil {
		return false, err
	}
	isDraft, err := validateManifestMode(m)
	if err != nil {
		return false, err
	}
	if isDraft && !opts.AllowDraft {
		return false, newError(CodeUnsignedDraft, "unsigned draft package is not a signed trusted pack; use --allow-draft to inspect structure only")
	}
	if !isDraft {
		if err := verifySignedManifest(m, opts); err != nil {
			return false, err
		}
	}
	return isDraft, nil
}

func loadVerifiedEntries(m *Manifest, mode, path, archivePath string, res *VerifyResult) (map[string][]byte, error) {
	if mode == "archive" {
		raw, err := os.ReadFile(archivePath)
		if err != nil {
			return nil, newError(CodeArchiveInvalid, "read archive: %v", err)
		}
		if got := fileSHA256(raw); got != m.ArchiveSHA256 {
			return nil, newError(CodeArchiveDigestMismatch, "archive sha256 %s does not match manifest %s", got, m.ArchiveSHA256)
		}
		return parseDeterministicArchive(raw)
	}
	manifestPath := filepath.Join(path, ManifestFileName)
	if strings.TrimSpace(res.manifestPath) != "" {
		manifestPath = res.manifestPath
	}
	return readPackDirectory(path, manifestPath)
}

func verifyDirectoryArchiveDigest(m *Manifest, entries map[string][]byte) error {
	files := make([]packageFile, 0, len(entries))
	for name, data := range entries {
		files = append(files, packageFile{Path: name, Data: data})
	}
	rebuilt, err := buildDeterministicArchive(files)
	if err != nil {
		return err
	}
	if got := fileSHA256(rebuilt); got != m.ArchiveSHA256 {
		return newError(CodeArchiveDigestMismatch, "rebuilt directory archive sha256 %s does not match manifest %s", got, m.ArchiveSHA256)
	}
	return nil
}

func verifyEntriesForPack(m *Manifest, mode, path, archivePath string, res *VerifyResult) error {
	entries, err := loadVerifiedEntries(m, mode, path, archivePath, res)
	if err != nil {
		return err
	}
	if err := compareEntriesWithManifest(entries, m); err != nil {
		return err
	}
	if mode == "directory" {
		if err := verifyDirectoryArchiveDigest(m, entries); err != nil {
			return err
		}
	}
	if err := verifyPackageDigest(m, entries); err != nil {
		return err
	}
	if err := verifyLintReport(m, entries); err != nil {
		return err
	}
	return verifySkillManifest(m, entries)
}

func verifyPath(opts VerifyOptions, res *VerifyResult) (*VerifyResult, error) {
	m, mode, archivePath, err := loadPackForVerify(opts, res)
	if err != nil {
		return nil, err
	}
	isDraft, err := validateManifestAndMode(m, opts)
	if err != nil {
		return nil, err
	}
	if err := verifyEntriesForPack(m, mode, opts.Path, archivePath, res); err != nil {
		return nil, err
	}
	res.ArchiveVerified = mode == "archive"
	if isDraft {
		res.OK = false
		res.Trusted = false
		res.StructuralOnly = true
		res.ReasonCode = CodeUnsignedDraft
		res.Message = "structural verification passed; unsigned draft is not a trusted signed pack"
		return res, nil
	}
	res.OK = true
	res.Trusted = true
	res.StructuralOnly = false
	return res, nil
}
