package federation

import (
	"strings"

	"agentos/shared/sign"
)

const SchemaDelegationV2 = "bridge.delegation.v2"

type OriginTaskRef struct {
	CoreID         string `json:"core_id"`
	TaskID         string `json:"task_id"`
	RunID          string `json:"run_id"`
	StepID         string `json:"step_id"`
	IdempotencyKey string `json:"idempotency_key"`
}

type CapabilityRef struct {
	Domain         string `json:"domain"`
	SkillID        string `json:"skill_id"`
	Version        string `json:"version"`
	ManifestDigest string `json:"manifest_digest,omitempty"`
	CardDigest     string `json:"card_digest,omitempty"`
	CardVersion    int64  `json:"card_version,omitempty"`
}

type Budget struct {
	Owner    string `json:"owner,omitempty"`
	MaxSteps int    `json:"max_steps,omitempty"`
}

type HopEntry struct {
	CoreID       string `json:"core_id"`
	BridgeID     string `json:"bridge_id,omitempty"`
	DelegationID string `json:"delegation_id,omitempty"`
	ReceivedAtMs int64  `json:"received_at_ms,omitempty"`
}

type HopChain struct {
	HopIndex           int        `json:"hop_index"`
	MaxHops            int        `json:"max_hops"`
	AllowSubdelegation bool       `json:"allow_subdelegation"`
	Path               []HopEntry `json:"path"`
}

type EnvelopeSignature struct {
	Alg   string `json:"alg"`
	KeyID string `json:"key_id"`
	Value string `json:"value"`
}

type TaskContext struct {
	CorrelationID      string         `json:"correlation_id,omitempty"`
	RootCoreID         string         `json:"root_core_id,omitempty"`
	OriginTaskRef      *OriginTaskRef `json:"origin_task_ref,omitempty"`
	FederatedSubject   string         `json:"federated_subject,omitempty"`
	HopIndex           int            `json:"hop_index,omitempty"`
	MaxHops            int            `json:"max_hops,omitempty"`
	AllowSubdelegation bool           `json:"allow_subdelegation,omitempty"`
	Path               []HopEntry     `json:"path,omitempty"`
	Inbound            bool           `json:"inbound,omitempty"`
}

func DeriveCorrelationID(coreID, taskID, runID, stepID, idemKey string) string {
	d := sign.DigestBytes([]byte("federation-correlation-v1|" + strings.TrimSpace(coreID) + "|" + strings.TrimSpace(taskID) + "|" + strings.TrimSpace(runID) + "|" + strings.TrimSpace(stepID) + "|" + strings.TrimSpace(idemKey)))
	hexPart := strings.TrimPrefix(d, "sha256:")
	if len(hexPart) > 24 {
		hexPart = hexPart[:24]
	}
	return "fcor-" + hexPart
}

func ValidCorrelationID(v string) bool {
	v = strings.TrimSpace(v)
	if !strings.HasPrefix(v, "fcor-") || len(v) != 29 {
		return false
	}
	for _, r := range v[5:] {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') {
			continue
		}
		return false
	}
	return true
}
