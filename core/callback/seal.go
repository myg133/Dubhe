package callback

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"agentos/core/hub"
)

func loadOrCreateKey(path string) ([]byte, error) {
	if raw, err := os.ReadFile(path); err == nil {
		if len(raw) != 32 {
			return nil, errors.New("callback push key must be 32 bytes")
		}
		return raw, nil
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if os.IsExist(err) {
			raw, rerr := os.ReadFile(path)
			if rerr != nil {
				return nil, rerr
			}
			if len(raw) != 32 {
				return nil, errors.New("callback push key must be 32 bytes")
			}
			return raw, nil
		}
		return nil, err
	}
	if _, werr := f.Write(key); werr != nil {
		_ = f.Close()
		return nil, werr
	}
	if cerr := f.Close(); cerr != nil {
		return nil, cerr
	}
	return key, nil
}

func sealCredential(key []byte, aad string, cred hub.CallbackCredential) (string, error) {
	raw, err := json.Marshal(cred)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, raw, []byte(aad))
	return base64.RawStdEncoding.EncodeToString(sealed), nil
}

func openCredential(key []byte, aad, sealed string) (hub.CallbackCredential, error) {
	var cred hub.CallbackCredential
	raw, err := base64.RawStdEncoding.DecodeString(sealed)
	if err != nil {
		return cred, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return cred, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return cred, err
	}
	if len(raw) < gcm.NonceSize() {
		return cred, errors.New("sealed credential too short")
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte(aad))
	if err != nil {
		return cred, err
	}
	if err := json.Unmarshal(plain, &cred); err != nil {
		return cred, err
	}
	return cred, nil
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return hex.EncodeToString(make([]byte, n))
	}
	return hex.EncodeToString(buf)
}

func randomToken(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}
