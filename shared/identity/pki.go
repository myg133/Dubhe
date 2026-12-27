package identity

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

type LocalCA struct {
	Cert        *x509.Certificate
	CertPEM     []byte
	Key         *ecdsa.PrivateKey
	KeyPEM      []byte
	TrustDomain string
	Now         func() time.Time
}

type CertRequest struct {
	Kind        string
	ID          string
	OwnerDept   string
	Scope       string
	Roles       []string
	TTL         time.Duration
	DNSNames    []string
	IPAddresses []net.IP
	Server      bool
}

type IssuedCert struct {
	Cert      *x509.Certificate
	CertPEM   []byte
	KeyPEM    []byte
	TLSCert   tls.Certificate
	SerialHex string
	Identity  *PeerIdentity
}

func randomSerial() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 126)
	n, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return nil, err
	}
	return n.Add(n, big.NewInt(1)), nil
}

func NewLocalCA(commonName, trustDomain string) (*LocalCA, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: commonName, Organization: []string{trustDomain}},
		NotBefore:             now.Add(-1 * time.Hour),
		NotAfter:              now.Add(10 * 365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        false,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	return &LocalCA{
		Cert:        cert,
		CertPEM:     pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		Key:         key,
		KeyPEM:      pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
		TrustDomain: trustDomain,
	}, nil
}

func loopbackIPs() []net.IP {
	return []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}
}

func (ca *LocalCA) Issue(req CertRequest) (*IssuedCert, error) {
	if req.ID == "" {
		return nil, errors.New("identity: certificate request requires id")
	}
	if req.Kind == "" {
		req.Kind = "service"
	}
	if ca.TrustDomain == "" {
		ca.TrustDomain = "agentos.local"
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if ca.Now != nil {
		now = ca.Now()
	}
	ttl := req.TTL
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	ou := []string{"kind=" + req.Kind}
	if req.OwnerDept != "" {
		ou = append(ou, "owner_dept="+req.OwnerDept)
	}
	if req.Scope != "" {
		ou = append(ou, "scope="+req.Scope)
	}
	for _, r := range req.Roles {
		if r != "" {
			ou = append(ou, "role="+r)
		}
	}
	uri, err := url.Parse("spiffe://" + ca.TrustDomain + "/" + req.Kind + "/" + req.ID)
	if err != nil {
		return nil, err
	}
	extUsage := []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	if req.Server {
		extUsage = append(extUsage, x509.ExtKeyUsageServerAuth)
	}
	ips := req.IPAddresses
	if req.Server && len(req.DNSNames) == 0 && len(ips) == 0 {
		req.DNSNames = []string{"localhost"}
		ips = loopbackIPs()
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: req.ID, OrganizationalUnit: ou},
		NotBefore:             now.Add(-1 * time.Minute),
		NotAfter:              now.Add(ttl),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           extUsage,
		BasicConstraintsValid: true,
		URIs:                  []*url.URL{uri},
		DNSNames:              req.DNSNames,
		IPAddresses:           ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.Cert, &key.PublicKey, ca.Key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	pe := &PeerIdentity{
		ID:           req.ID,
		Kind:         req.Kind,
		TrustDomain:  ca.TrustDomain,
		URI:          uri.String(),
		Subject:      req.ID,
		OwnerDept:    req.OwnerDept,
		Scope:        req.Scope,
		Roles:        append([]string(nil), req.Roles...),
		SerialHex:    CertSerialHex(cert),
		NotAfterUnix: cert.NotAfter.UnixMilli(),
	}
	return &IssuedCert{
		Cert:      cert,
		CertPEM:   certPEM,
		KeyPEM:    keyPEM,
		TLSCert:   tlsCert,
		SerialHex: pe.SerialHex,
		Identity:  pe,
	}, nil
}

func (ca *LocalCA) IssueTouchpoint(id, ownerDept, scope string, ttl time.Duration) (*IssuedCert, error) {
	return ca.Issue(CertRequest{Kind: "touchpoint", ID: id, OwnerDept: ownerDept, Scope: scope, TTL: ttl})
}

func (ca *LocalCA) IssueServer(id string, ttl time.Duration) (*IssuedCert, error) {
	return ca.Issue(CertRequest{Kind: "service", ID: id, TTL: ttl, Server: true})
}

func (ca *LocalCA) IssueControlClient(id string, roles []string, ttl time.Duration) (*IssuedCert, error) {
	return ca.Issue(CertRequest{Kind: "control", ID: id, Roles: roles, TTL: ttl})
}

func WriteFile(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, mode)
}

func (ca *LocalCA) SaveCert(path string) error {
	return WriteFile(path, ca.CertPEM, 0o644)
}

func (ca *LocalCA) SaveKey(path string) error {
	return WriteFile(path, ca.KeyPEM, 0o600)
}

func (ic *IssuedCert) Save(certPath, keyPath string) error {
	if err := WriteFile(certPath, ic.CertPEM, 0o644); err != nil {
		return err
	}
	return WriteFile(keyPath, ic.KeyPEM, 0o600)
}

func LoadCertPEM(path string) (*x509.Certificate, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("identity: %s is not a PEM certificate", path)
	}
	return x509.ParseCertificate(block.Bytes)
}

func LoadCertPool(path string) (*x509.CertPool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(raw) {
		return nil, fmt.Errorf("identity: no certificate found in %s", path)
	}
	return pool, nil
}

func LoadTLSCertificate(certPath, keyPath string) (tls.Certificate, error) {
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return tls.Certificate{}, err
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.X509KeyPair(certPEM, keyPEM)
}

func (ca *LocalCA) CRL(serials []*big.Int, ttl time.Duration) ([]byte, error) {
	now := time.Now()
	if ca.Now != nil {
		now = ca.Now()
	}
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	entries := make([]x509.RevocationListEntry, 0, len(serials))
	for _, s := range serials {
		if s == nil {
			continue
		}
		entries = append(entries, x509.RevocationListEntry{SerialNumber: s, RevocationTime: now})
	}
	tmpl := &x509.RevocationList{
		Number:                    big.NewInt(1),
		ThisUpdate:                now,
		NextUpdate:                now.Add(ttl),
		RevokedCertificateEntries: entries,
	}
	der, err := x509.CreateRevocationList(rand.Reader, tmpl, ca.Cert, ca.Key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: der}), nil
}

func LoadCRLFile(path string) (*x509.RevocationList, error) {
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
	der := raw
	if block, _ := pem.Decode(raw); block != nil {
		der = block.Bytes
	}
	crl, err := x509.ParseRevocationList(der)
	if err != nil {
		return nil, fmt.Errorf("identity: parse CRL %s: %w", path, err)
	}
	return crl, nil
}

func CRLRejects(crl *x509.RevocationList, serialHex string, now time.Time) (bool, error) {
	if crl == nil {
		return false, nil
	}
	if !crl.NextUpdate.IsZero() && now.After(crl.NextUpdate) {
		return true, errors.New("identity: CRL is expired")
	}
	want := NormalizeSerial(serialHex)
	for _, e := range crl.RevokedCertificateEntries {
		if NormalizeSerial(CertSerialHex(&x509.Certificate{SerialNumber: e.SerialNumber})) == want {
			return true, nil
		}
	}
	for _, e := range crl.RevokedCertificates {
		if NormalizeSerial(CertSerialHex(&x509.Certificate{SerialNumber: e.SerialNumber})) == want {
			return true, nil
		}
	}
	return false, nil
}
