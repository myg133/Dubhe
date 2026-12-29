package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type receiver struct {
	mu       sync.Mutex
	secret   []byte
	bearer   string
	outPath  string
	windowMs int64
	seen     map[string]bool
}

type recEvent struct {
	AtMs             int64    `json:"at_ms"`
	Kind             string   `json:"kind"`
	Path             string   `json:"path"`
	CallbackID       string   `json:"callback_id,omitempty"`
	ChallengeID      string   `json:"challenge_id,omitempty"`
	DeliveryID       string   `json:"delivery_id,omitempty"`
	Seq              string   `json:"seq,omitempty"`
	NotificationType string   `json:"notification_type,omitempty"`
	Attempt          string   `json:"attempt,omitempty"`
	SignatureValid   bool     `json:"signature_valid"`
	TimestampWindow  bool     `json:"timestamp_window_ok"`
	BearerValid      bool     `json:"bearer_valid"`
	Duplicate        bool     `json:"duplicate_delivery,omitempty"`
	BodyBytes        int      `json:"body_bytes"`
	PayloadKeys      []string `json:"payload_keys,omitempty"`
	Outcome          string   `json:"outcome"`
}

func main() {
	addr := flag.String("addr", "127.0.0.1:18443", "listen address")
	certDir := flag.String("cert-dir", "var/callback-receiver-certs", "certificate directory")
	secretFile := flag.String("secret-file", "", "file containing base64url HMAC secret")
	bearerFile := flag.String("bearer-file", "", "file containing expected bearer token")
	outPath := flag.String("out", "", "JSONL event output file")
	readyFile := flag.String("ready-file", "", "file written with listen address after TLS listener is ready")
	windowMs := flag.Int64("window-ms", 300000, "timestamp window in milliseconds")
	flag.Parse()
	cert, err := ensureCert(*certDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "callback-receiver:", err)
		os.Exit(1)
	}
	r := &receiver{outPath: *outPath, windowMs: *windowMs, seen: map[string]bool{}}
	if err := r.loadSecrets(*secretFile, *bearerFile); err != nil {
		fmt.Fprintln(os.Stderr, "callback-receiver:", err)
		os.Exit(1)
	}
	ln, err := tls.Listen("tcp", *addr, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}})
	if err != nil {
		fmt.Fprintln(os.Stderr, "callback-receiver:", err)
		os.Exit(1)
	}
	if *readyFile != "" {
		_ = os.WriteFile(*readyFile, []byte(ln.Addr().String()), 0o600)
	}
	fmt.Println("listening", ln.Addr().String())
	mux := http.NewServeMux()
	mux.HandleFunc("/", r.handle)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	if err := srv.Serve(ln); err != nil {
		fmt.Fprintln(os.Stderr, "callback-receiver:", err)
		os.Exit(1)
	}
}

func (r *receiver) loadSecrets(secretFile, bearerFile string) error {
	if strings.TrimSpace(secretFile) != "" {
		raw, err := os.ReadFile(secretFile)
		if err != nil {
			return err
		}
		secret, derr := base64.RawURLEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if derr != nil {
			return fmt.Errorf("decode secret: %w", derr)
		}
		r.secret = secret
	}
	if strings.TrimSpace(bearerFile) != "" {
		raw, err := os.ReadFile(bearerFile)
		if err != nil {
			return err
		}
		r.bearer = strings.TrimSpace(string(raw))
	}
	return nil
}

func (r *receiver) handle(w http.ResponseWriter, rq *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(rq.Body, 1<<20))
	bodyMap := map[string]any{}
	_ = json.Unmarshal(body, &bodyMap)
	ev := recEvent{
		AtMs: time.Now().UnixMilli(), Path: rq.URL.Path,
		CallbackID: rq.Header.Get("X-Dubhe-Callback-Id"), ChallengeID: rq.Header.Get("X-Dubhe-Challenge-Id"),
		DeliveryID: rq.Header.Get("X-Dubhe-Delivery-Id"), Seq: rq.Header.Get("X-Dubhe-Seq"),
		NotificationType: rq.Header.Get("X-Dubhe-Notification-Type"), Attempt: rq.Header.Get("X-Dubhe-Attempt"),
		BodyBytes: len(body),
	}
	ev.Kind, _ = bodyMap["kind"].(string)
	if ev.Kind == "" && ev.NotificationType == "challenge" {
		ev.Kind = "challenge"
	}
	if ev.Kind == "notification" {
		if payload, ok := bodyMap["payload"].(map[string]any); ok {
			for k := range payload {
				ev.PayloadKeys = append(ev.PayloadKeys, k)
			}
			sort.Strings(ev.PayloadKeys)
		}
	}
	ev.SignatureValid = r.verifySig(rq.Header.Get("X-Dubhe-Timestamp"), body, rq.Header.Get("X-Dubhe-Signature"))
	ev.TimestampWindow = r.timestampOK(rq.Header.Get("X-Dubhe-Timestamp"), bodyMap)
	ev.BearerValid = r.bearerOK(rq.Header.Get("Authorization"))
	status, respBody, outcome, dup := r.decide(&ev, bodyMap)
	ev.Outcome = outcome
	ev.Duplicate = dup
	r.appendEvent(ev)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(respBody)
}

func (r *receiver) decide(ev *recEvent, bodyMap map[string]any) (int, []byte, string, bool) {
	if !ev.SignatureValid || !ev.TimestampWindow || !ev.BearerValid {
		return http.StatusUnauthorized, []byte(`{"error":"verification_failed"}`), "rejected", false
	}
	if ev.Kind == "challenge" {
		raw, _ := json.Marshal(map[string]any{"challenge_id": bodyMap["challenge_id"], "nonce": bodyMap["nonce"]})
		return http.StatusOK, raw, "challenge_echoed", false
	}
	r.mu.Lock()
	dup := ev.DeliveryID != "" && r.seen[ev.DeliveryID]
	if ev.DeliveryID != "" {
		r.seen[ev.DeliveryID] = true
	}
	r.mu.Unlock()
	if dup {
		return http.StatusOK, []byte(`{"ok":true,"duplicate":true}`), "duplicate_ack", true
	}
	return http.StatusOK, []byte(`{"ok":true}`), "accepted", false
}

func (r *receiver) verifySig(ts string, body []byte, sig string) bool {
	if len(r.secret) == 0 || ts == "" || !strings.HasPrefix(sig, "sha256=") {
		return false
	}
	got, err := hex.DecodeString(strings.TrimPrefix(sig, "sha256="))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, r.secret)
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write(body)
	return subtle.ConstantTimeCompare(got, mac.Sum(nil)) == 1
}

func (r *receiver) timestampOK(tsHeader string, bodyMap map[string]any) bool {
	ts, err := strconv.ParseInt(strings.TrimSpace(tsHeader), 10, 64)
	if err != nil {
		return false
	}
	if bodyTs, ok := bodyMap["ts_ms"].(float64); ok && int64(bodyTs) != ts {
		return false
	}
	diff := time.Now().UnixMilli() - ts
	if diff < 0 {
		diff = -diff
	}
	return diff <= r.windowMs
}

func (r *receiver) bearerOK(authz string) bool {
	if r.bearer == "" {
		return true
	}
	want := "Bearer " + r.bearer
	return subtle.ConstantTimeCompare([]byte(authz), []byte(want)) == 1
}

func (r *receiver) appendEvent(ev recEvent) {
	if strings.TrimSpace(r.outPath) == "" {
		return
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	f, oerr := os.OpenFile(r.outPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if oerr != nil {
		return
	}
	_, _ = f.Write(append(raw, '\n'))
	_ = f.Close()
}

func ensureCert(dir string) (tls.Certificate, error) {
	caPath := filepath.Join(dir, "ca.pem")
	certPath := filepath.Join(dir, "server.crt")
	keyPath := filepath.Join(dir, "server.key")
	if fileExists(caPath) && fileExists(certPath) && fileExists(keyPath) {
		return tls.LoadX509KeyPair(certPath, keyPath)
	}
	pair, caPEM, err := generateCert()
	if err != nil {
		return tls.Certificate{}, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return tls.Certificate{}, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]})
	keyRaw, err := x509.MarshalECPrivateKey(pair.PrivateKey.(*ecdsa.PrivateKey))
	if err != nil {
		return tls.Certificate{}, err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyRaw})
	if err := os.WriteFile(caPath, caPEM, 0o600); err != nil {
		return tls.Certificate{}, err
	}
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		return tls.Certificate{}, err
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		return tls.Certificate{}, err
	}
	return tls.LoadX509KeyPair(certPath, keyPath)
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func generateCert() (tls.Certificate, []byte, error) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	now := time.Now()
	caTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1001), Subject: pkix.Name{CommonName: "dubhe-callback-receiver-ca"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(30 * 24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1002), Subject: pkix.Name{CommonName: "127.0.0.1"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(30 * 24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, DNSNames: []string{"localhost"},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	pair := tls.Certificate{Certificate: [][]byte{leafDER, caDER}, PrivateKey: leafKey}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	return pair, caPEM, nil
}
