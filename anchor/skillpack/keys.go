package skillpack

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

type PublisherKey struct {
	Private ed25519.PrivateKey
	Public  ed25519.PublicKey
	KeyID   string
}

type keyFileDoc struct {
	PrivateKey string `json:"private_key"`
	PublicKey  string `json:"public_key"`
}

func KeyIDForPublicKey(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "ed25519:" + hex.EncodeToString(sum[:12])
}

func LoadPublisherKey(path string) (*PublisherKey, error) {
	if strings.TrimSpace(path) == "" {
		return nil, newError(CodeKeyFileMissing, "key file path is required")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, newError(CodeKeyFileMissing, "key file not found: %s", path)
		}
		return nil, newError(CodeKeyFileInvalid, "read key file: %v", err)
	}
	var doc keyFileDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, newError(CodeKeyFileInvalid, "parse key file: %v", err)
	}
	privRaw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(doc.PrivateKey))
	if err != nil {
		return nil, newError(CodeKeyFileInvalid, "decode private key: %v", err)
	}
	var priv ed25519.PrivateKey
	switch len(privRaw) {
	case ed25519.PrivateKeySize:
		priv = ed25519.PrivateKey(privRaw)
	case ed25519.SeedSize:
		priv = ed25519.NewKeyFromSeed(privRaw)
	default:
		return nil, newError(CodeKeyFileInvalid, "invalid private key length %d", len(privRaw))
	}
	pub := priv.Public().(ed25519.PublicKey)
	if strings.TrimSpace(doc.PublicKey) != "" {
		pubRaw, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(doc.PublicKey))
		if derr != nil {
			return nil, newError(CodeKeyFileInvalid, "decode public key: %v", derr)
		}
		if len(pubRaw) != ed25519.PublicKeySize {
			return nil, newError(CodeKeyFileInvalid, "invalid public key length %d", len(pubRaw))
		}
		if !ed25519.PublicKey(pubRaw).Equal(pub) {
			return nil, newError(CodeKeyFileInvalid, "public key does not match private key")
		}
	}
	return &PublisherKey{Private: priv, Public: pub, KeyID: KeyIDForPublicKey(pub)}, nil
}

func SaveKeyFile(path string, priv ed25519.PrivateKey, pub ed25519.PublicKey) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	raw, err := json.MarshalIndent(keyFileDoc{
		PrivateKey: base64.StdEncoding.EncodeToString(priv),
		PublicKey:  base64.StdEncoding.EncodeToString(pub),
	}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

func GenerateKeyFile(path string) (*KeyInfo, error) {
	if strings.TrimSpace(path) == "" {
		return nil, newError(CodeKeyFileMissing, "output key path is required")
	}
	if _, err := os.Stat(path); err == nil {
		return nil, newError(CodeKeyExists, "key file already exists: %s", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, newError(CodeKeyFileInvalid, "stat key path: %v", err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, newError(CodeKeyFileInvalid, "generate ed25519 key: %v", err)
	}
	if err := SaveKeyFile(path, priv, pub); err != nil {
		return nil, newError(CodeKeyFileInvalid, "write key file: %v", err)
	}
	abs, _ := filepath.Abs(path)
	return &KeyInfo{
		OK:        true,
		KeyID:     KeyIDForPublicKey(pub),
		PublicKey: base64.StdEncoding.EncodeToString(pub),
		Path:      abs,
	}, nil
}
