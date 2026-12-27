package touchpoint

import (
	"crypto/tls"
	"fmt"

	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	"agentos/shared/identity"
)

func (t *Touchpoint) transportCredentials() (credentials.TransportCredentials, error) {
	mode := t.cfg.Transport.Mode
	if mode == "" {
		mode = "mtls"
	}
	switch mode {
	case "dev_plaintext":
		return insecure.NewCredentials(), nil
	case "mtls":
		cert, err := identity.LoadTLSCertificate(t.cfg.Transport.CertFile, t.cfg.Transport.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("touchpoint: load client certificate: %w", err)
		}
		pool, err := identity.LoadCertPool(t.cfg.Transport.CAFile)
		if err != nil {
			return nil, fmt.Errorf("touchpoint: load ca certificate: %w", err)
		}
		serverName := t.cfg.Transport.ServerName
		if serverName == "" {
			serverName = "localhost"
		}
		tlsCfg := &tls.Config{
			MinVersion:   tls.VersionTLS12,
			RootCAs:      pool,
			Certificates: []tls.Certificate{cert},
			ServerName:   serverName,
		}
		return credentials.NewTLS(tlsCfg), nil
	default:
		return nil, fmt.Errorf("touchpoint: unknown transport mode %q", mode)
	}
}

func (cfg *Config) verifyTransportIdentity() error {
	mode := cfg.Transport.Mode
	if mode == "" {
		mode = "mtls"
	}
	if mode != "mtls" {
		return nil
	}
	cert, err := identity.LoadCertPEM(cfg.Transport.CertFile)
	if err != nil {
		return fmt.Errorf("touchpoint: load client certificate: %w", err)
	}
	td := cfg.Transport.TrustDomain
	if td == "" {
		td = "agentos.local"
	}
	wi, err := identity.NewWorkloadIdentity("local", td)
	if err != nil {
		return err
	}
	pe, err := wi.MapCertificate(cert)
	if err != nil {
		return fmt.Errorf("touchpoint: certificate workload identity invalid: %w", err)
	}
	if pe.ID != cfg.TouchpointID {
		return fmt.Errorf("touchpoint: certificate identity %q does not match touchpoint_id %q", pe.ID, cfg.TouchpointID)
	}
	if pe.OwnerDept != "" && pe.OwnerDept != cfg.OwnerDept {
		return fmt.Errorf("touchpoint: certificate owner_dept %q does not match %q", pe.OwnerDept, cfg.OwnerDept)
	}
	if pe.Scope != "" && pe.Scope != cfg.Scope {
		return fmt.Errorf("touchpoint: certificate scope %q does not match %q", pe.Scope, cfg.Scope)
	}
	return nil
}
