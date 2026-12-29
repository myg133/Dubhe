package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"agentos/shared/identity"
	"agentos/shared/sign"
)

func main() {
	keyFile := flag.String("key", "var/cabin1/certs/idp.key", "local IdP key file")
	keyID := flag.String("kid", "local-idp-1", "local IdP key id")
	issuer := flag.String("issuer", "agentos-local-idp", "token issuer")
	subject := flag.String("sub", "user/it-ops", "approver subject")
	dept := flag.String("dept", "it-ops", "department id")
	rolesCSV := flag.String("roles", "approver", "comma separated roles")
	scopeCSV := flag.String("scope", "*", "comma separated scopes")
	maxSens := flag.String("max-sensitivity", "S1", "max sensitivity")
	ttl := flag.Duration("ttl", 2*time.Hour, "token lifetime")
	initOnly := flag.Bool("init", false, "only ensure the local IdP key exists")
	flag.Parse()
	if _, err := sign.LoadOrCreateKeyPair(*keyFile); err != nil {
		fmt.Fprintln(os.Stderr, "idp-mint: key:", err)
		os.Exit(2)
	}
	if *initOnly {
		return
	}
	signer, err := identity.LoadLocalSigner(*issuer, *keyID, *keyFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "idp-mint: signer:", err)
		os.Exit(2)
	}
	now := time.Now()
	claims := identity.Claims{
		Issuer:         *issuer,
		Subject:        strings.TrimSpace(*subject),
		Audience:       []string{"agentos"},
		IssuedAt:       now.Unix(),
		NotBefore:      now.Add(-5 * time.Second).Unix(),
		ExpiresAt:      now.Add(*ttl).Unix(),
		DeptID:         strings.TrimSpace(*dept),
		Roles:          splitCSV(*rolesCSV),
		Scope:          splitCSV(*scopeCSV),
		MaxSensitivity: strings.ToUpper(strings.TrimSpace(*maxSens)),
	}
	token, err := signer.Sign(claims)
	if err != nil {
		fmt.Fprintln(os.Stderr, "idp-mint: sign:", err)
		os.Exit(2)
	}
	fmt.Println(token)
}

func splitCSV(in string) []string {
	out := []string{}
	for _, part := range strings.Split(in, ",") {
		if v := strings.TrimSpace(part); v != "" {
			out = append(out, v)
		}
	}
	return out
}
