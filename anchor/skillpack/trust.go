package skillpack

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"strings"
)

var builtinOfficialRoots = []TrustKey{
	{
		KeyID:       "ed25519:7d0e79b15deab873ea7610e2",
		PublisherID: "platform-official",
		PublicKey:   "SB0kuFhM85EiDhYwH5bVWrSbSOZAve/NcRXpNc1SPnY=",
	},
}

type trustFileDoc struct {
	SystemOwnerKeys []TrustKey        `json:"system_owner_keys"`
	SharedKeys      []TrustKey        `json:"shared_keys"`
	PinnedDigests   map[string]string `json:"pinned_digests"`
	SkillTrust      *TrustStore       `json:"skill_trust"`
}

func decodePublicKeyString(s string) (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil, err
	}
	if len(raw) != ed25519.PublicKeySize {
		return nil, newError(CodeTrustStoreInvalid, "invalid public key length %d", len(raw))
	}
	return ed25519.PublicKey(raw), nil
}

func validateTrustKeys(keys []TrustKey, label string) error {
	seen := map[string]bool{}
	for i := range keys {
		k := &keys[i]
		k.KeyID = strings.TrimSpace(k.KeyID)
		if k.KeyID == "" {
			return newError(CodeTrustStoreInvalid, "%s[%d] missing key_id", label, i)
		}
		if seen[k.KeyID] {
			return newError(CodeTrustStoreInvalid, "%s contains duplicate key_id %s", label, k.KeyID)
		}
		seen[k.KeyID] = true
		if k.NotAfterMs < 0 {
			return newError(CodeTrustStoreInvalid, "%s key %s has negative not_after_ms", label, k.KeyID)
		}
		pub, err := decodePublicKeyString(k.PublicKey)
		if err != nil {
			return newError(CodeTrustStoreInvalid, "%s key %s has invalid public_key: %v", label, k.KeyID, err)
		}
		if derived := KeyIDForPublicKey(pub); derived != k.KeyID {
			return newError(CodeTrustKeyIDMismatch, "%s key_id %s does not match public_key derived key_id %s", label, k.KeyID, derived)
		}
	}
	return nil
}

func validateTrustStore(store *TrustStore) error {
	if store == nil {
		return newError(CodeTrustStoreMissing, "trust store is required")
	}
	if err := validateTrustKeys(store.SystemOwnerKeys, "system_owner_keys"); err != nil {
		return err
	}
	if err := validateTrustKeys(store.SharedKeys, "shared_keys"); err != nil {
		return err
	}
	for k, v := range store.PinnedDigests {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v) == "" {
			return newError(CodeTrustStoreInvalid, "pinned_digests contains empty key or digest")
		}
	}
	return nil
}

func LoadTrustStore(path string) (*TrustStore, error) {
	if strings.TrimSpace(path) == "" {
		return nil, newError(CodeTrustStoreMissing, "trust store path is required")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, newError(CodeTrustStoreMissing, "trust store not found: %s", path)
		}
		return nil, newError(CodeTrustStoreInvalid, "read trust store: %v", err)
	}
	var doc trustFileDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, newError(CodeTrustStoreInvalid, "parse trust store: %v", err)
	}
	store := &TrustStore{}
	if doc.SkillTrust != nil {
		if len(doc.SystemOwnerKeys) > 0 || len(doc.SharedKeys) > 0 || len(doc.PinnedDigests) > 0 {
			return nil, newError(CodeTrustStoreInvalid, "trust store mixes skill_trust wrapper with top-level fields")
		}
		store = doc.SkillTrust
	} else {
		store.SystemOwnerKeys = doc.SystemOwnerKeys
		store.SharedKeys = doc.SharedKeys
		store.PinnedDigests = doc.PinnedDigests
	}
	if err := validateTrustStore(store); err != nil {
		return nil, err
	}
	return store, nil
}

func findTrustKey(keys []TrustKey, keyID string) (TrustKey, bool) {
	for _, k := range keys {
		if k.KeyID == keyID {
			return k, true
		}
	}
	return TrustKey{}, false
}

func authorizeTrustKey(tier, keyID string, store *TrustStore) (TrustKey, error) {
	if strings.TrimSpace(keyID) == "" {
		return TrustKey{}, newError(CodeKeyUnknown, "manifest key_id is empty")
	}
	switch tier {
	case TierOfficial:
		if k, ok := findTrustKey(builtinOfficialRoots, keyID); ok {
			return k, nil
		}
		return TrustKey{}, newError(CodeTrustRootMismatch, "official tier only accepts built-in official root keys, got %s", keyID)
	case TierSystemOwner:
		if store == nil {
			return TrustKey{}, newError(CodeTrustStoreMissing, "system-owner tier requires --trust trust store")
		}
		if _, ok := findTrustKey(builtinOfficialRoots, keyID); ok {
			return TrustKey{}, newError(CodeTierDowngradeDenied, "official key_id %s is reserved for official tier and cannot sign system-owner", keyID)
		}
		if k, ok := findTrustKey(store.SystemOwnerKeys, keyID); ok {
			return k, nil
		}
		if _, ok := findTrustKey(store.SharedKeys, keyID); ok {
			return TrustKey{}, newError(CodeTrustRootMismatch, "key %s is registered for shared tier, not system-owner", keyID)
		}
		return TrustKey{}, newError(CodeKeyUnknown, "key %s is not in system_owner_keys trust root", keyID)
	case TierShared:
		if store == nil {
			return TrustKey{}, newError(CodeTrustStoreMissing, "shared tier requires --trust trust store")
		}
		if _, ok := findTrustKey(builtinOfficialRoots, keyID); ok {
			return TrustKey{}, newError(CodeTierDowngradeDenied, "official key_id %s is reserved for official tier and cannot sign shared", keyID)
		}
		if k, ok := findTrustKey(store.SharedKeys, keyID); ok {
			return k, nil
		}
		if _, ok := findTrustKey(store.SystemOwnerKeys, keyID); ok {
			return TrustKey{}, newError(CodeTierDowngradeDenied, "system-owner key %s cannot sign shared tier without shared_keys registration", keyID)
		}
		return TrustKey{}, newError(CodeKeyUnknown, "key %s is not in shared_keys trust root", keyID)
	default:
		return TrustKey{}, newError(CodeTrustTierInvalid, "unsupported trust tier %q", tier)
	}
}

func checkTrustKeyUsable(key TrustKey, publisherID string, nowMs int64) error {
	if key.Revoked {
		return newError(CodeKeyRevoked, "key %s is revoked", key.KeyID)
	}
	if key.NotAfterMs > 0 && nowMs >= key.NotAfterMs {
		return newError(CodeKeyExpired, "key %s expired at %d", key.KeyID, key.NotAfterMs)
	}
	if strings.TrimSpace(key.PublisherID) != "" && strings.TrimSpace(publisherID) != "" && key.PublisherID != publisherID {
		return newError(CodePublisherMismatch, "publisher_id %q does not match trust key publisher %q", publisherID, key.PublisherID)
	}
	return nil
}

func publicKeyOfTrustKey(key TrustKey) (ed25519.PublicKey, error) {
	pub, err := decodePublicKeyString(key.PublicKey)
	if err != nil {
		return nil, newError(CodeTrustStoreInvalid, "trust key %s public_key invalid: %v", key.KeyID, err)
	}
	return pub, nil
}
