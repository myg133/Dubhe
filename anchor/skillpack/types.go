package skillpack

import "fmt"

const (
	SchemaV1         = "agentos.skillpack/v1"
	TierOfficial     = "official"
	TierSystemOwner  = "system-owner"
	TierShared       = "shared"
	TierDraft        = "draft"
	AlgEd25519       = "ed25519"
	AlgNone          = "none"
	ManifestFileName = "pack-manifest.json"
	LintReportName   = "lint_report.json"
	ReviewKeyFormat  = "%s@%s"
)

const (
	CodeUsage                    = "usage_error"
	CodePackLintFailed           = "pack_lint_failed"
	CodeSkillDirInvalid          = "skill_dir_invalid"
	CodePackTierInvalid          = "pack_tier_invalid"
	CodeTierConflict             = "tier_conflict"
	CodeKeyFileMissing           = "key_file_missing"
	CodeKeyFileInvalid           = "key_file_invalid"
	CodeKeyExists                = "key_exists"
	CodePublisherRequired        = "publisher_required"
	CodePublisherMismatch        = "publisher_mismatch"
	CodeTrustStoreMissing        = "trust_store_missing"
	CodeTrustStoreInvalid        = "trust_store_invalid"
	CodeTrustKeyIDMismatch       = "trust_key_id_mismatch"
	CodeTrustRootMismatch        = "trust_root_mismatch"
	CodeTierDowngradeDenied      = "tier_downgrade_denied"
	CodeKeyUnknown               = "key_unknown"
	CodeKeyRevoked               = "key_revoked"
	CodeKeyExpired               = "key_expired"
	CodeSharedReviewMissing      = "shared_review_missing"
	CodeSharedReviewIncomplete   = "shared_review_incomplete"
	CodeSharedRequiresStrict     = "shared_requires_strict_lint"
	CodeReviewNotAllowed         = "review_not_allowed"
	CodeVersionDigestMismatch    = "version_digest_mismatch"
	CodeOutDirConflict           = "out_dir_conflict"
	CodeReservedFileConflict     = "reserved_file_conflict"
	CodePackageTooLarge          = "package_too_large"
	CodeFileTooLarge             = "file_too_large"
	CodeSymlinkEntry             = "symlink_entry"
	CodeNonRegularFile           = "non_regular_file"
	CodePackNotFound             = "pack_not_found"
	CodeManifestMissing          = "manifest_missing"
	CodeManifestInvalid          = "manifest_invalid"
	CodeManifestUnknownField     = "manifest_unknown_field"
	CodeManifestDuplicateKey     = "manifest_duplicate_key"
	CodeManifestInconsistent     = "manifest_inconsistent"
	CodeDraftMarkerInvalid       = "draft_marker_invalid"
	CodeDraftIdentityConflict    = "draft_identity_conflict"
	CodeDraftPublisherInvalid    = "draft_publisher_invalid"
	CodeDraftReviewInvalid       = "draft_review_invalid"
	CodeUnsignedDraft            = "unsigned_draft"
	CodeTrustTierInvalid         = "trust_tier_invalid"
	CodeSignatureAlgInvalid      = "signature_alg_invalid"
	CodeSignatureMissing         = "signature_missing"
	CodeSignatureInvalid         = "signature_invalid"
	CodeArchiveInvalid           = "archive_invalid"
	CodeArchiveDigestMismatch    = "archive_digest_mismatch"
	CodeTarInvalid               = "tar_invalid"
	CodeTarPathTraversal         = "tar_path_traversal"
	CodeTarAbsolutePath          = "tar_absolute_path"
	CodeTarDuplicateEntry        = "tar_duplicate_entry"
	CodeTarSymlinkEntry          = "tar_symlink_entry"
	CodeTarNonRegular            = "tar_non_regular"
	CodeFileExtra                = "file_extra"
	CodeFileMissing              = "file_missing"
	CodeFileDigestMismatch       = "file_digest_mismatch"
	CodeLintReportMissing        = "lint_report_missing"
	CodeLintReportInvalid        = "lint_report_invalid"
	CodeLintReportDigestMismatch = "lint_report_digest_mismatch"
	CodeLintReportNotStrict      = "lint_report_not_strict"
	CodeLintReportNotPassed      = "lint_report_not_passed"
	CodeLinterVersionMismatch    = "linter_version_mismatch"
	CodePackageDigestMismatch    = "package_digest_mismatch"
	CodeSkillManifestInvalid     = "skill_manifest_invalid"
	CodeSkillManifestMismatch    = "skill_manifest_mismatch"
	CodePinDigestMismatch        = "pin_digest_mismatch"
	CodePackPathInvalid          = "pack_path_invalid"
)

type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string {
	return e.Code + ": " + e.Message
}

func newError(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

func ErrorCode(err error) string {
	if err == nil {
		return ""
	}
	if e, ok := err.(*Error); ok {
		return e.Code
	}
	return "internal_error"
}

type FileDigest struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type Review struct {
	Reviewer     string `json:"reviewer"`
	ReviewedAtMs int64  `json:"reviewed_at_ms"`
	Note         string `json:"note"`
}

type Manifest struct {
	Schema                string       `json:"schema"`
	SkillID               string       `json:"skill_id"`
	Version               string       `json:"version"`
	PublisherID           string       `json:"publisher_id"`
	TrustTier             string       `json:"trust_tier"`
	Draft                 bool         `json:"draft"`
	KeyID                 string       `json:"key_id"`
	SignatureAlg          string       `json:"signature_alg"`
	CreatedAtMs           int64        `json:"created_at_ms"`
	PackageDigest         string       `json:"package_digest"`
	LintReportDigest      string       `json:"lint_report_digest"`
	LinterVersion         string       `json:"linter_version"`
	ArchiveSHA256         string       `json:"archive_sha256"`
	Files                 []FileDigest `json:"files"`
	Review                *Review      `json:"review,omitempty"`
	PreviousVersionDigest string       `json:"previous_version_digest,omitempty"`
	Signature             string       `json:"signature,omitempty"`
}

type TrustKey struct {
	KeyID       string `json:"key_id"`
	PublisherID string `json:"publisher_id,omitempty"`
	PublicKey   string `json:"public_key"`
	NotAfterMs  int64  `json:"not_after_ms,omitempty"`
	Revoked     bool   `json:"revoked,omitempty"`
}

type TrustStore struct {
	SystemOwnerKeys []TrustKey        `json:"system_owner_keys,omitempty"`
	SharedKeys      []TrustKey        `json:"shared_keys,omitempty"`
	PinnedDigests   map[string]string `json:"pinned_digests,omitempty"`
}

type KeyInfo struct {
	OK        bool   `json:"ok"`
	KeyID     string `json:"key_id"`
	PublicKey string `json:"public_key"`
	Path      string `json:"path"`
}

type PackOptions struct {
	SkillDir              string
	OutDir                string
	Tier                  string
	Unsigned              bool
	KeyFile               string
	PublisherID           string
	TrustFile             string
	Reviewer              string
	ReviewedAtMs          int64
	ReviewNote            string
	CreatedAtMs           int64
	PreviousVersionDigest string
	DigestStore           string
	AnchorConfig          string
	WithDesktop           bool
}

type PackResult struct {
	OK               bool   `json:"ok"`
	SkillID          string `json:"skill_id"`
	Version          string `json:"version"`
	TrustTier        string `json:"trust_tier"`
	Draft            bool   `json:"draft"`
	KeyID            string `json:"key_id,omitempty"`
	PublisherID      string `json:"publisher_id,omitempty"`
	PackageDigest    string `json:"package_digest"`
	ArchiveSHA256    string `json:"archive_sha256"`
	LintReportDigest string `json:"lint_report_digest"`
	ArchivePath      string `json:"archive_path"`
	ManifestPath     string `json:"manifest_path"`
	Signature        string `json:"signature,omitempty"`
}

type VerifyOptions struct {
	Path         string
	ManifestPath string
	TrustFile    string
	AllowDraft   bool
	NowMs        int64
}

type VerifyResult struct {
	OK               bool   `json:"ok"`
	Trusted          bool   `json:"trusted"`
	StructuralOnly   bool   `json:"structural_only"`
	Mode             string `json:"mode,omitempty"`
	SkillID          string `json:"skill_id,omitempty"`
	Version          string `json:"version,omitempty"`
	TrustTier        string `json:"trust_tier,omitempty"`
	Draft            bool   `json:"draft"`
	UnsignedDraft    bool   `json:"unsigned_draft"`
	KeyID            string `json:"key_id,omitempty"`
	PublisherID      string `json:"publisher_id,omitempty"`
	PackageDigest    string `json:"package_digest,omitempty"`
	ArchiveSHA256    string `json:"archive_sha256,omitempty"`
	ArchiveVerified  bool   `json:"archive_verified"`
	LintReportDigest string `json:"lint_report_digest,omitempty"`
	LinterVersion    string `json:"linter_version,omitempty"`
	ReasonCode       string `json:"reason_code,omitempty"`
	Message          string `json:"message,omitempty"`
	manifestPath     string
}
