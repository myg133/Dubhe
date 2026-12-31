package hub

type PeerSpec struct {
	PeerID         string   `json:"peer_id"`
	CoreID         string   `json:"core_id"`
	Endpoint       string   `json:"endpoint"`
	PublicKey      string   `json:"public_key"`
	CAFile         string   `json:"ca_file,omitempty"`
	AllowedDepts   []string `json:"allowed_depts"`
	MaxSensitivity string   `json:"max_sensitivity,omitempty"`
	Note           string   `json:"note,omitempty"`
	Enabled        *bool    `json:"enabled,omitempty"`
}

type PeerPatch struct {
	CoreID         *string   `json:"core_id,omitempty"`
	Endpoint       *string   `json:"endpoint,omitempty"`
	PublicKey      *string   `json:"public_key,omitempty"`
	CAFile         *string   `json:"ca_file,omitempty"`
	AllowedDepts   *[]string `json:"allowed_depts,omitempty"`
	MaxSensitivity *string   `json:"max_sensitivity,omitempty"`
	Note           *string   `json:"note,omitempty"`
	Enabled        *bool     `json:"enabled,omitempty"`
}

type JoinStartInput struct {
	Endpoint       string   `json:"endpoint"`
	InviteCode     string   `json:"invite_code"`
	AllowedDepts   []string `json:"allowed_depts"`
	MaxSensitivity string   `json:"max_sensitivity,omitempty"`
	Note           string   `json:"note,omitempty"`
	OriginEndpoint string   `json:"origin_endpoint,omitempty"`
}

type CapabilityGrantBudget struct {
	Owner    string `json:"owner,omitempty"`
	MaxSteps int    `json:"max_steps,omitempty"`
}

type CapabilityGrantApproval struct {
	Subject     string `json:"subject"`
	Decision    string `json:"decision"`
	DecidedAtMs int64  `json:"decided_at_ms"`
	ApprovalRef string `json:"approval_ref,omitempty"`
	Revision    int    `json:"revision,omitempty"`
	Comment     string `json:"comment,omitempty"`
}

type CapabilityGrant struct {
	GrantID               string                    `json:"grant_id"`
	PeerID                string                    `json:"peer_id"`
	Direction             string                    `json:"direction"`
	Domain                string                    `json:"domain"`
	SkillID               string                    `json:"skill_id"`
	VersionConstraint     string                    `json:"version_constraint"`
	LocalDept             string                    `json:"local_dept,omitempty"`
	AllowedRequesterDepts []string                  `json:"allowed_requester_depts"`
	ManifestDigest        string                    `json:"manifest_digest,omitempty"`
	MaxSensitivity        string                    `json:"max_sensitivity"`
	Budget                *CapabilityGrantBudget    `json:"budget,omitempty"`
	AllowSubdelegation    bool                      `json:"allow_subdelegation,omitempty"`
	MaxHops               int                       `json:"max_hops,omitempty"`
	State                 string                    `json:"state"`
	RequestedBy           string                    `json:"requested_by"`
	Approvals             []CapabilityGrantApproval `json:"approvals,omitempty"`
	CreatedAtMs           int64                     `json:"created_at_ms"`
	EffectiveAtMs         int64                     `json:"effective_at_ms,omitempty"`
	ExpiresAtMs           int64                     `json:"expires_at_ms,omitempty"`
	UpdatedAtMs           int64                     `json:"updated_at_ms"`
	RevokedAtMs           int64                     `json:"revoked_at_ms,omitempty"`
	RevokeReason          string                    `json:"revoke_reason,omitempty"`
	Revision              int                       `json:"revision"`
}

type CapabilityGrantInput struct {
	Direction             string                 `json:"direction"`
	Domain                string                 `json:"domain"`
	SkillID               string                 `json:"skill_id"`
	VersionConstraint     string                 `json:"version_constraint"`
	LocalDept             string                 `json:"local_dept,omitempty"`
	AllowedRequesterDepts []string               `json:"allowed_requester_depts,omitempty"`
	ManifestDigest        string                 `json:"manifest_digest,omitempty"`
	MaxSensitivity        string                 `json:"max_sensitivity,omitempty"`
	Budget                *CapabilityGrantBudget `json:"budget,omitempty"`
	AllowSubdelegation    bool                   `json:"allow_subdelegation,omitempty"`
	MaxHops               int                    `json:"max_hops,omitempty"`
	ExpiresAtMs           int64                  `json:"expires_at_ms,omitempty"`
}

type CapabilityGrantDecisionItem struct {
	PeerID  string `json:"peer_id"`
	GrantID string `json:"grant_id"`
}

type CapabilityGrantPatch struct {
	VersionConstraint     *string                `json:"version_constraint,omitempty"`
	LocalDept             *string                `json:"local_dept,omitempty"`
	AllowedRequesterDepts *[]string              `json:"allowed_requester_depts,omitempty"`
	ManifestDigest        *string                `json:"manifest_digest,omitempty"`
	MaxSensitivity        *string                `json:"max_sensitivity,omitempty"`
	Budget                *CapabilityGrantBudget `json:"budget,omitempty"`
	AllowSubdelegation    *bool                  `json:"allow_subdelegation,omitempty"`
	MaxHops               *int                   `json:"max_hops,omitempty"`
	ExpiresAtMs           *int64                 `json:"expires_at_ms,omitempty"`
}
