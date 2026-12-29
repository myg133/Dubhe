package gateway

import (
	"crypto/tls"
	"fmt"

	"google.golang.org/grpc/credentials"

	"agentos/core/audit"
	"agentos/core/store"
	"agentos/shared/identity"
)

func (g *Gateway) transportMode() string {
	m := g.cfg.Security.Transport.Mode
	if m == "" {
		m = "mtls"
	}
	return m
}

func (g *Gateway) loadRevocation() error {
	rev := map[string]bool{}
	if err := g.st.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BRevoked)).ForEach(func(k, v []byte) error {
			if n := identity.NormalizeSerial(string(k)); n != "" {
				rev[n] = true
			}
			return nil
		})
	}); err != nil {
		return err
	}
	fileSerials, err := identity.LoadRevocationFile(g.cfg.Security.Transport.RevocationFile)
	if err != nil {
		return err
	}
	for _, s := range fileSerials {
		rev[identity.NormalizeSerial(s)] = true
	}
	crl, err := identity.LoadCRLFile(g.cfg.Security.Transport.CRLFile)
	if err != nil {
		return err
	}
	g.revMu.Lock()
	g.revoked = rev
	g.crl = crl
	g.revMu.Unlock()
	return nil
}

func (g *Gateway) workloadIdentity() identity.WorkloadIdentity {
	if g.wi != nil {
		return g.wi
	}
	wi, err := identity.NewWorkloadIdentity(g.cfg.Security.Identity.Provider, g.cfg.Security.Identity.TrustDomain)
	if err == nil {
		return wi
	}
	wi, _ = identity.NewWorkloadIdentity("local", "agentos.local")
	return wi
}

func (g *Gateway) isRevoked(serial string) bool {
	n := identity.NormalizeSerial(serial)
	g.revMu.RLock()
	defer g.revMu.RUnlock()
	return g.revoked[n]
}

func (g *Gateway) crlRejects(serial string) bool {
	g.revMu.RLock()
	crl := g.crl
	g.revMu.RUnlock()
	if crl == nil {
		return false
	}
	rejected, err := identity.CRLRejects(crl, serial, g.now())
	if err != nil {
		return true
	}
	return rejected
}

func (g *Gateway) verifyPeerConnection(cs tls.ConnectionState) error {
	if len(cs.PeerCertificates) == 0 {
		g.stats.MTLSRejected.Add(1)
		return identity.NewAuthError(identity.CodeMTLSHandshake, "client certificate required")
	}
	leaf := cs.PeerCertificates[0]
	serial := identity.CertSerialHex(leaf)
	pe, err := g.workloadIdentity().MapCertificate(leaf)
	if err != nil {
		g.stats.MTLSRejected.Add(1)
		_, _ = g.audit.Append(audit.Record{EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"}, Decision: "mtls_rejected", Detail: "code=" + identity.CodeWorkloadIdentityMismatch + " " + err.Error() + " serial=" + serial})
		return err
	}
	if g.isRevoked(serial) || g.crlRejects(serial) {
		g.stats.CertRevokedRejected.Add(1)
		g.stats.MTLSRejected.Add(1)
		_, _ = g.audit.Append(audit.Record{EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"}, TouchpointID: pe.ID, Decision: "mtls_rejected", Detail: "code=" + identity.CodeCertRevoked + " serial=" + serial + " subject=" + pe.Subject})
		return identity.NewAuthError(identity.CodeCertRevoked, "client certificate revoked")
	}
	return nil
}

func (g *Gateway) serverCredentials() (credentials.TransportCredentials, error) {
	tr := g.cfg.Security.Transport
	cert, err := identity.LoadTLSCertificate(tr.ServerCertFile, tr.ServerKeyFile)
	if err != nil {
		return nil, fmt.Errorf("gateway: load server certificate: %w", err)
	}
	caPath := tr.ClientCAFile
	if caPath == "" {
		caPath = tr.CAFile
	}
	pool, err := identity.LoadCertPool(caPath)
	if err != nil {
		return nil, fmt.Errorf("gateway: load client ca: %w", err)
	}
	tlsCfg := &tls.Config{
		MinVersion:       tls.VersionTLS12,
		Certificates:     []tls.Certificate{cert},
		ClientAuth:       tls.RequireAndVerifyClientCert,
		ClientCAs:        pool,
		VerifyConnection: g.verifyPeerConnection,
	}
	return credentials.NewTLS(tlsCfg), nil
}
