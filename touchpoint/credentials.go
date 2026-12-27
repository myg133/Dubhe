package touchpoint

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
)

const (
	DefaultCredentialKeyPrefix = "AGENTOS_SYS_"
	DefaultCredentialEnvFile   = "secrets/keys.env"
)

type CredentialRequest struct {
	DeptID     string
	Connection string
	Name       string
}

type SystemCredential struct {
	Name        string
	Value       string
	ExpiresAtMs int64
	LeaseID     string
	Source      string
	Renewable   bool
}

func (c *SystemCredential) Redacted() map[string]any {
	if c == nil {
		return nil
	}
	return map[string]any{
		"name": c.Name, "expires_at_ms": c.ExpiresAtMs, "lease_id": c.LeaseID,
		"source": c.Source, "renewable": c.Renewable, "configured": c.Value != "",
	}
}

func (c SystemCredential) MarshalJSON() ([]byte, error) {
	type safeCredential struct {
		Name        string `json:"name"`
		ExpiresAtMs int64  `json:"expires_at_ms"`
		LeaseID     string `json:"lease_id,omitempty"`
		Source      string `json:"source,omitempty"`
		Renewable   bool   `json:"renewable"`
		Configured  bool   `json:"configured"`
	}
	return json.Marshal(safeCredential{
		Name: c.Name, ExpiresAtMs: c.ExpiresAtMs, LeaseID: c.LeaseID,
		Source: c.Source, Renewable: c.Renewable, Configured: c.Value != "",
	})
}

type CredentialProvider interface {
	Name() string
	Resolve(ctx context.Context, req CredentialRequest) (*SystemCredential, error)
}

type EnvCredentialProvider struct {
	Prefix  string
	EnvFile string
	Lookup  func(string) (string, bool)

	mu         sync.Mutex
	fileLoaded bool
	fileValues map[string]string
}

func NewEnvCredentialProvider(prefix, envFile string) *EnvCredentialProvider {
	prefix = strings.ToUpper(strings.TrimSpace(prefix))
	if prefix == "" {
		prefix = DefaultCredentialKeyPrefix
	}
	return &EnvCredentialProvider{
		Prefix: prefix, EnvFile: strings.TrimSpace(envFile), Lookup: os.LookupEnv,
	}
}

func (p *EnvCredentialProvider) Name() string { return "env" }

func sanitizeCredentialPart(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(s)) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
		if b.Len() >= 64 {
			break
		}
	}
	return b.String()
}

func credentialEnvKey(prefix string, req CredentialRequest) string {
	if prefix == "" {
		prefix = DefaultCredentialKeyPrefix
	}
	return prefix + sanitizeCredentialPart(req.DeptID) + "__" + sanitizeCredentialPart(req.Connection) + "__" + sanitizeCredentialPart(req.Name)
}

func parseCredentialEnvFile(path, prefix string) (map[string]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]string{}, nil
		}
		return nil, err
	}
	out := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		i := strings.Index(line, "=")
		if i <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:i])
		val := strings.Trim(strings.TrimSpace(line[i+1:]), "\"'")
		if key != "" && val != "" && strings.HasPrefix(key, prefix) {
			out[key] = val
		}
	}
	return out, nil
}

func (p *EnvCredentialProvider) fileLookup(key string) (string, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.fileLoaded {
		prefix := strings.ToUpper(strings.TrimSpace(p.Prefix))
		if prefix == "" {
			prefix = DefaultCredentialKeyPrefix
		}
		values, err := parseCredentialEnvFile(p.EnvFile, prefix)
		if err != nil {
			return "", false, err
		}
		p.fileValues = values
		p.fileLoaded = true
	}
	v, ok := p.fileValues[key]
	return v, ok, nil
}

func (p *EnvCredentialProvider) Resolve(ctx context.Context, req CredentialRequest) (*SystemCredential, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if strings.TrimSpace(req.DeptID) == "" || strings.TrimSpace(req.Connection) == "" || strings.TrimSpace(req.Name) == "" {
		return nil, errors.New("credential request requires dept_id, connection and name")
	}
	prefix := strings.ToUpper(strings.TrimSpace(p.Prefix))
	if prefix == "" {
		prefix = DefaultCredentialKeyPrefix
	}
	key := credentialEnvKey(prefix, req)
	lookup := p.Lookup
	if lookup == nil {
		lookup = os.LookupEnv
	}
	if v, ok := lookup(key); ok && strings.TrimSpace(v) != "" {
		return &SystemCredential{Name: req.Name, Value: v, Source: "env", Renewable: true}, nil
	}
	if strings.TrimSpace(p.EnvFile) != "" {
		v, ok, err := p.fileLookup(key)
		if err != nil {
			return nil, fmt.Errorf("credential source env_file unavailable")
		}
		if ok && strings.TrimSpace(v) != "" {
			return &SystemCredential{Name: req.Name, Value: v, Source: "env_file", Renewable: true}, nil
		}
	}
	return nil, fmt.Errorf("credential not found for %s/%s/%s", sanitizeCredentialPart(req.DeptID), sanitizeCredentialPart(req.Connection), sanitizeCredentialPart(req.Name))
}
