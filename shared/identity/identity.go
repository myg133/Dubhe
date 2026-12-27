package identity

import (
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
)

type PeerIdentity struct {
	ID           string
	Kind         string
	TrustDomain  string
	URI          string
	Subject      string
	OwnerDept    string
	Scope        string
	Roles        []string
	SerialHex    string
	NotAfterUnix int64
}

type WorkloadIdentity interface {
	Name() string
	MapCertificate(cert *x509.Certificate) (*PeerIdentity, error)
}

type schemeWorkloadIdentity struct {
	name        string
	trustDomain string
	schemes     []string
}

func (w *schemeWorkloadIdentity) Name() string { return w.name }

func (w *schemeWorkloadIdentity) MapCertificate(cert *x509.Certificate) (*PeerIdentity, error) {
	if cert == nil {
		return nil, NewAuthError(CodeWorkloadIdentityNotPresent, "missing peer certificate")
	}
	var chosen *url.URL
	for _, u := range cert.URIs {
		if u == nil {
			continue
		}
		for _, s := range w.schemes {
			if strings.EqualFold(u.Scheme, s) {
				chosen = u
				break
			}
		}
		if chosen != nil {
			break
		}
	}
	if chosen == nil {
		return nil, NewAuthError(CodeWorkloadIdentityMismatch, "certificate missing workload identity URI SAN")
	}
	if w.trustDomain != "" && chosen.Host != w.trustDomain {
		return nil, NewAuthError(CodeWorkloadIdentityMismatch, fmt.Sprintf("certificate trust domain %q does not match %q", chosen.Host, w.trustDomain))
	}
	path := strings.Trim(chosen.Path, "/")
	parts := strings.Split(path, "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return nil, NewAuthError(CodeWorkloadIdentityMismatch, "certificate workload identity URI path must be /<kind>/<id>")
	}
	pe := &PeerIdentity{
		ID:           parts[len(parts)-1],
		Kind:         parts[0],
		TrustDomain:  chosen.Host,
		URI:          chosen.String(),
		Subject:      cert.Subject.CommonName,
		SerialHex:    CertSerialHex(cert),
		NotAfterUnix: cert.NotAfter.UnixMilli(),
		Roles:        []string{},
	}
	for _, ou := range cert.Subject.OrganizationalUnit {
		switch {
		case strings.HasPrefix(ou, "owner_dept="):
			pe.OwnerDept = strings.TrimPrefix(ou, "owner_dept=")
		case strings.HasPrefix(ou, "scope="):
			pe.Scope = strings.TrimPrefix(ou, "scope=")
		case strings.HasPrefix(ou, "role="):
			pe.Roles = append(pe.Roles, strings.TrimPrefix(ou, "role="))
		}
	}
	return pe, nil
}

type internalCAWorkloadIdentity struct {
	trustDomain string
}

func (w *internalCAWorkloadIdentity) Name() string { return "internal_ca" }

func (w *internalCAWorkloadIdentity) MapCertificate(cert *x509.Certificate) (*PeerIdentity, error) {
	if cert == nil {
		return nil, NewAuthError(CodeWorkloadIdentityNotPresent, "missing peer certificate")
	}
	id := cert.Subject.CommonName
	if id == "" {
		return nil, NewAuthError(CodeWorkloadIdentityMismatch, "certificate common name is required as workload id")
	}
	pe := &PeerIdentity{
		ID:           id,
		Kind:         "service",
		TrustDomain:  w.trustDomain,
		Subject:      id,
		SerialHex:    CertSerialHex(cert),
		NotAfterUnix: cert.NotAfter.UnixMilli(),
		Roles:        []string{},
	}
	for _, ou := range cert.Subject.OrganizationalUnit {
		switch {
		case strings.HasPrefix(ou, "kind="):
			pe.Kind = strings.TrimPrefix(ou, "kind=")
		case strings.HasPrefix(ou, "owner_dept="):
			pe.OwnerDept = strings.TrimPrefix(ou, "owner_dept=")
		case strings.HasPrefix(ou, "scope="):
			pe.Scope = strings.TrimPrefix(ou, "scope=")
		case strings.HasPrefix(ou, "role="):
			pe.Roles = append(pe.Roles, strings.TrimPrefix(ou, "role="))
		}
	}
	return pe, nil
}

func NewWorkloadIdentity(provider, trustDomain string) (WorkloadIdentity, error) {
	if trustDomain == "" {
		trustDomain = "agentos.local"
	}
	switch provider {
	case "", "local":
		return &schemeWorkloadIdentity{name: "local", trustDomain: trustDomain, schemes: []string{"spiffe", "agentos"}}, nil
	case "spiffe":
		return &schemeWorkloadIdentity{name: "spiffe", trustDomain: trustDomain, schemes: []string{"spiffe"}}, nil
	case "internal_ca", "internal-ca", "internalca":
		return &internalCAWorkloadIdentity{trustDomain: trustDomain}, nil
	default:
		return nil, fmt.Errorf("identity: unknown workload identity provider %q", provider)
	}
}

func CertSerialHex(cert *x509.Certificate) string {
	if cert == nil || cert.SerialNumber == nil {
		return ""
	}
	return strings.ToLower(hex.EncodeToString(cert.SerialNumber.Bytes()))
}

func NormalizeSerial(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "0x")
	s = strings.ReplaceAll(s, ":", "")
	return s
}

type RevocationFile struct {
	Serials []string `json:"serials"`
}

func LoadRevocationFile(path string) ([]string, error) {
	if path == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var rf RevocationFile
	if err := json.Unmarshal(raw, &rf); err != nil {
		return nil, fmt.Errorf("identity: parse revocation file %s: %w", path, err)
	}
	out := make([]string, 0, len(rf.Serials))
	for _, s := range rf.Serials {
		if n := NormalizeSerial(s); n != "" {
			out = append(out, n)
		}
	}
	return out, nil
}
