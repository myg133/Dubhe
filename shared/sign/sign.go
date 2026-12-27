package sign

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"

	"google.golang.org/protobuf/proto"

	pb "agentos/var/gen/proto/touchpoint/v1"
)

type KeyPair struct {
	Private ed25519.PrivateKey
	Public  ed25519.PublicKey
}

type keyFile struct {
	PrivateKey string `json:"private_key"`
	PublicKey  string `json:"public_key"`
}

func GenerateKeyPair() (*KeyPair, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &KeyPair{Private: priv, Public: pub}, nil
}

func (k *KeyPair) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(keyFile{
		PrivateKey: base64.StdEncoding.EncodeToString(k.Private),
		PublicKey:  base64.StdEncoding.EncodeToString(k.Public),
	}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

func LoadKeyPair(path string) (*KeyPair, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var kf keyFile
	if err := json.Unmarshal(b, &kf); err != nil {
		return nil, err
	}
	priv, err := base64.StdEncoding.DecodeString(kf.PrivateKey)
	if err != nil {
		return nil, err
	}
	pub, err := base64.StdEncoding.DecodeString(kf.PublicKey)
	if err != nil {
		return nil, err
	}
	if len(priv) != ed25519.PrivateKeySize || len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("sign: invalid key length")
	}
	return &KeyPair{Private: ed25519.PrivateKey(priv), Public: ed25519.PublicKey(pub)}, nil
}

func LoadOrCreateKeyPair(path string) (*KeyPair, error) {
	if _, err := os.Stat(path); err == nil {
		return LoadKeyPair(path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	kp, err := GenerateKeyPair()
	if err != nil {
		return nil, err
	}
	if err := kp.Save(path); err != nil {
		return nil, err
	}
	return kp, nil
}

func EncodePublicKey(pub ed25519.PublicKey) string {
	return base64.StdEncoding.EncodeToString(pub)
}

func DecodePublicKey(s string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}
	if len(b) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("sign: invalid public key length %d", len(b))
	}
	return ed25519.PublicKey(b), nil
}

func (k *KeyPair) Sign(msg []byte) []byte {
	return ed25519.Sign(k.Private, msg)
}

func Verify(pub ed25519.PublicKey, msg, sig []byte) bool {
	if len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(pub, msg, sig)
}

func CanonicalizeJSON(raw []byte) ([]byte, error) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}

	norm := normalizeNumbers(v)
	return json.Marshal(norm)
}

func normalizeNumbers(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, vv := range t {
			t[k] = normalizeNumbers(vv)
		}
		return t
	case []any:
		for i, vv := range t {
			t[i] = normalizeNumbers(vv)
		}
		return t
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		if f, err := t.Float64(); err == nil {
			return f
		}
		return t.String()
	default:
		return v
	}
}

func DigestBytes(b []byte) string {
	h := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(h[:])
}

func DigestJSON(raw []byte) (string, error) {
	c, err := CanonicalizeJSON(raw)
	if err != nil {
		return "", err
	}
	return DigestBytes(c), nil
}

func DigestValue(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return DigestJSON(b)
}

func FileSHA256Hex(content []byte) string {
	h := sha256.Sum256(content)
	return hex.EncodeToString(h[:])
}

func PackageDigest(files []*pb.FileDigest) string {
	cp := make([]*pb.FileDigest, 0, len(files))
	for _, f := range files {
		if f != nil {
			cp = append(cp, f)
		}
	}
	sort.Slice(cp, func(i, j int) bool { return cp[i].Path < cp[j].Path })
	h := sha256.New()
	for _, f := range cp {
		fmt.Fprintf(h, "%s\x00%s\x00%d\n", f.Path, f.Sha256, f.Size)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func HelloSignMessage(touchpointID, protocolVersion string, timestampMs int64) []byte {
	return []byte("agentos-touchpoint-hello|" + touchpointID + "|" + protocolVersion + "|" + strconv.FormatInt(timestampMs, 10))
}

func ManifestVersionBytes(m *pb.CapabilityManifest) ([]byte, error) {
	c := proto.Clone(m).(*pb.CapabilityManifest)
	c.Signature = nil
	c.ManifestVersion = ""
	return proto.MarshalOptions{Deterministic: true}.Marshal(c)
}

func ManifestSigningBytes(m *pb.CapabilityManifest) ([]byte, error) {
	c := proto.Clone(m).(*pb.CapabilityManifest)
	c.Signature = nil
	return proto.MarshalOptions{Deterministic: true}.Marshal(c)
}

func PrepareManifest(k *KeyPair, m *pb.CapabilityManifest) error {
	vb, err := ManifestVersionBytes(m)
	if err != nil {
		return err
	}
	m.ManifestVersion = DigestBytes(vb)
	sb, err := ManifestSigningBytes(m)
	if err != nil {
		return err
	}
	m.Signature = k.Sign(sb)
	return nil
}

func VerifyManifest(pub ed25519.PublicKey, m *pb.CapabilityManifest) error {
	vb, err := ManifestVersionBytes(m)
	if err != nil {
		return err
	}
	want := DigestBytes(vb)
	if m.ManifestVersion != want {
		return fmt.Errorf("sign: manifest_version mismatch: got %s want %s", m.ManifestVersion, want)
	}
	sb, err := ManifestSigningBytes(m)
	if err != nil {
		return err
	}
	if !Verify(pub, sb, m.Signature) {
		return errors.New("sign: manifest signature invalid")
	}
	return nil
}

func SkillSummarySigningBytes(s *pb.SkillSummary) ([]byte, error) {
	c := proto.Clone(s).(*pb.SkillSummary)
	c.TouchpointSignature = nil
	return proto.MarshalOptions{Deterministic: true}.Marshal(c)
}

func SignSkillSummary(k *KeyPair, s *pb.SkillSummary) error {
	c := proto.Clone(s).(*pb.SkillSummary)
	c.TouchpointSignature = nil
	sb, err := proto.MarshalOptions{Deterministic: true}.Marshal(c)
	if err != nil {
		return err
	}
	s.TouchpointSignature = k.Sign(sb)
	return nil
}

func VerifySkillSummary(pub ed25519.PublicKey, s *pb.SkillSummary) error {
	sb, err := SkillSummarySigningBytes(s)
	if err != nil {
		return err
	}
	if !Verify(pub, sb, s.TouchpointSignature) {
		return errors.New("sign: skill summary signature invalid")
	}
	return nil
}

func SkillDocumentSigningBytes(d *pb.SkillDocument) ([]byte, error) {
	c := proto.Clone(d).(*pb.SkillDocument)
	c.TouchpointSignature = nil
	return proto.MarshalOptions{Deterministic: true}.Marshal(c)
}

func SignSkillDocument(k *KeyPair, d *pb.SkillDocument) error {
	c := proto.Clone(d).(*pb.SkillDocument)
	c.TouchpointSignature = nil
	sb, err := proto.MarshalOptions{Deterministic: true}.Marshal(c)
	if err != nil {
		return err
	}
	d.TouchpointSignature = k.Sign(sb)
	return nil
}

func VerifySkillDocument(pub ed25519.PublicKey, d *pb.SkillDocument) error {
	sb, err := SkillDocumentSigningBytes(d)
	if err != nil {
		return err
	}
	if !Verify(pub, sb, d.TouchpointSignature) {
		return errors.New("sign: skill document signature invalid")
	}
	return nil
}

func TokenSigningBytes(t *pb.RequesterToken) ([]byte, error) {
	c := proto.Clone(t).(*pb.RequesterToken)
	c.Signature = nil
	return proto.MarshalOptions{Deterministic: true}.Marshal(c)
}

func SignToken(k *KeyPair, t *pb.RequesterToken) error {
	b, err := TokenSigningBytes(t)
	if err != nil {
		return err
	}
	t.Signature = k.Sign(b)
	return nil
}

func VerifyTokenSignature(pub ed25519.PublicKey, t *pb.RequesterToken) error {
	b, err := TokenSigningBytes(t)
	if err != nil {
		return err
	}
	if !Verify(pub, b, t.Signature) {
		return errors.New("sign: requester token signature invalid")
	}
	return nil
}

func ApprovalSigningBytes(a *pb.ApprovalCredential) ([]byte, error) {
	c := proto.Clone(a).(*pb.ApprovalCredential)
	c.Signature = nil
	return proto.MarshalOptions{Deterministic: true}.Marshal(c)
}

func SignApprovalCredential(k *KeyPair, a *pb.ApprovalCredential) error {
	b, err := ApprovalSigningBytes(a)
	if err != nil {
		return err
	}
	a.Signature = k.Sign(b)
	return nil
}

func VerifyApprovalCredential(pub ed25519.PublicKey, a *pb.ApprovalCredential) error {
	b, err := ApprovalSigningBytes(a)
	if err != nil {
		return err
	}
	if !Verify(pub, b, a.Signature) {
		return errors.New("sign: approval credential signature invalid")
	}
	return nil
}

func ReceiptSigningBytes(r *pb.Receipt) ([]byte, error) {
	c := proto.Clone(r).(*pb.Receipt)
	c.TouchpointSignature = nil
	return proto.MarshalOptions{Deterministic: true}.Marshal(c)
}

func SignReceipt(k *KeyPair, r *pb.Receipt) error {
	b, err := ReceiptSigningBytes(r)
	if err != nil {
		return err
	}
	r.TouchpointSignature = k.Sign(b)
	return nil
}

func VerifyReceipt(pub ed25519.PublicKey, r *pb.Receipt) error {
	b, err := ReceiptSigningBytes(r)
	if err != nil {
		return err
	}
	if !Verify(pub, b, r.TouchpointSignature) {
		return errors.New("sign: receipt signature invalid")
	}
	return nil
}
