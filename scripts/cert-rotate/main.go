package main

import (
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agentos/shared/identity"
)

func fail(msg string, err error) {
	fmt.Fprintln(os.Stderr, "cert-rotate:", msg, err)
	os.Exit(2)
}

func parseIPs(csv string) ([]net.IP, error) {
	out := []net.IP{}
	for _, part := range strings.Split(csv, ",") {
		s := strings.TrimSpace(part)
		if s == "" {
			continue
		}
		ip := net.ParseIP(s)
		if ip == nil {
			return nil, fmt.Errorf("invalid ip %q", s)
		}
		out = append(out, ip)
	}
	return out, nil
}

func parseCSV(csv string) []string {
	out := []string{}
	for _, part := range strings.Split(csv, ",") {
		if s := strings.TrimSpace(part); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func backupFile(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	mode := os.FileMode(0o644)
	if strings.HasSuffix(path, ".key") || strings.HasSuffix(path, ".prev") && strings.HasSuffix(strings.TrimSuffix(path, ".prev"), ".key") {
		mode = 0o600
	}
	return os.WriteFile(path+".prev", raw, mode)
}

type certSummary struct {
	Name      string  `json:"name"`
	Role      string  `json:"role"`
	CertPath  string  `json:"cert_path"`
	KeyPath   string  `json:"key_path"`
	Serial    string  `json:"serial"`
	NotBefore string  `json:"not_before"`
	NotAfter  string  `json:"not_after"`
	Days      float64 `json:"days"`
}

func main() {
	caCertPath := flag.String("ca-cert", "var/cabin1/certs/ca.crt", "CA certificate path")
	caKeyPath := flag.String("ca-key", "var/cabin1/certs/ca.key", "CA private key path")
	certDir := flag.String("cert-dir", "var/cabin1/certs", "output certificate directory")
	southboundID := flag.String("southbound-id", "core-cabin1", "southbound server certificate id")
	northboundID := flag.String("northbound-id", "core-cabin1-northbound", "northbound server certificate id")
	touchpointID := flag.String("touchpoint-id", "cabin1-vm", "touchpoint client certificate id")
	ownerDept := flag.String("owner-dept", "it-ops", "touchpoint owner department")
	scope := flag.String("scope", "dept-private", "touchpoint scope")
	trustDomain := flag.String("trust-domain", "agentos.local", "trust domain")
	dnsCSV := flag.String("dns", "localhost", "comma separated server dns names")
	ipsCSV := flag.String("ips", "192.168.31.156,127.0.0.1,::1", "comma separated server ip addresses")
	ttl := flag.Duration("ttl", 90*24*time.Hour, "leaf certificate lifetime")
	backup := flag.Bool("backup", true, "keep previous cert/key as .prev")
	flag.Parse()

	certPEM, err := os.ReadFile(*caCertPath)
	if err != nil {
		fail("read ca cert", err)
	}
	cert, err := identity.LoadCertPEM(*caCertPath)
	if err != nil {
		fail("parse ca cert", err)
	}
	keyPEM, err := os.ReadFile(*caKeyPath)
	if err != nil {
		fail("read ca key", err)
	}
	block, _ := pem.Decode(keyPEM)
	if block == nil {
		fail("decode ca key", fmt.Errorf("no pem block"))
	}
	var key *ecdsa.PrivateKey
	if k, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
		key = k
	} else {
		pk, err2 := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err2 != nil {
			fail("parse ca key", err2)
		}
		ek, ok := pk.(*ecdsa.PrivateKey)
		if !ok {
			fail("parse ca key", fmt.Errorf("not ecdsa key"))
		}
		key = ek
	}
	ips, err := parseIPs(*ipsCSV)
	if err != nil {
		fail("parse ips", err)
	}
	dnsNames := parseCSV(*dnsCSV)
	if err := os.MkdirAll(*certDir, 0o755); err != nil {
		fail("mkdir cert dir", err)
	}
	ca := &identity.LocalCA{Cert: cert, CertPEM: certPEM, Key: key, KeyPEM: keyPEM, TrustDomain: *trustDomain}
	type target struct {
		name string
		role string
		req  identity.CertRequest
		cert string
		key  string
	}
	targets := []target{
		{
			name: *southboundID, role: "southbound",
			req:  identity.CertRequest{Kind: "service", ID: *southboundID, TTL: *ttl, Server: true, DNSNames: dnsNames, IPAddresses: ips},
			cert: filepath.Join(*certDir, "core.crt"), key: filepath.Join(*certDir, "core.key"),
		},
		{
			name: *northboundID, role: "northbound",
			req:  identity.CertRequest{Kind: "northbound", ID: *northboundID, TTL: *ttl, Server: true, DNSNames: dnsNames, IPAddresses: ips},
			cert: filepath.Join(*certDir, "northbound.crt"), key: filepath.Join(*certDir, "northbound.key"),
		},
		{
			name: *touchpointID, role: "touchpoint_client",
			req:  identity.CertRequest{Kind: "touchpoint", ID: *touchpointID, OwnerDept: *ownerDept, Scope: *scope, TTL: *ttl},
			cert: filepath.Join(*certDir, *touchpointID+".crt"), key: filepath.Join(*certDir, *touchpointID+".key"),
		},
	}
	out := make([]certSummary, 0, len(targets))
	now := time.Now()
	for _, t := range targets {
		issued, ierr := ca.Issue(t.req)
		if ierr != nil {
			fail("issue "+t.role, ierr)
		}
		if *backup {
			if err := backupFile(t.cert); err != nil {
				fail("backup cert "+t.role, err)
			}
			if err := backupFile(t.key); err != nil {
				fail("backup key "+t.role, err)
			}
		}
		if err := issued.Save(t.cert, t.key); err != nil {
			fail("save "+t.role, err)
		}
		out = append(out, certSummary{
			Name: t.name, Role: t.role, CertPath: t.cert, KeyPath: t.key,
			Serial: issued.SerialHex, NotBefore: issued.Cert.NotBefore.UTC().Format(time.RFC3339),
			NotAfter: issued.Cert.NotAfter.UTC().Format(time.RFC3339),
			Days:     issued.Cert.NotAfter.Sub(now).Hours() / 24,
		})
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(map[string]any{
		"rotated_at": now.UTC().Format(time.RFC3339), "ttl_hours": ttl.Hours(), "certs": out,
	}); err != nil {
		fail("output", err)
	}
}
