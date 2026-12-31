package skillpack

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPackOptionErrorsKeygenAndMissingPaths(t *testing.T) {
	tmp := t.TempDir()
	skillDir := writeValidSkill(t, filepath.Join(tmp, "skills"), "demo.skill", "1.0.0", "")
	keyPath := filepath.Join(tmp, "publisher.key")
	key := testKey(t, tmp, "publisher.key")
	trustPath := writeTrustFile(t, filepath.Join(tmp, "trust.json"), []TrustKey{trustKeyOf(key, "dept-ops")}, nil, nil)

	_, err := Pack(PackOptions{SkillDir: skillDir, OutDir: filepath.Join(tmp, "o1"), Unsigned: true, Tier: TierOfficial})
	expectCode(t, err, CodeTierConflict)
	_, err = Pack(PackOptions{SkillDir: skillDir, OutDir: filepath.Join(tmp, "o2"), Tier: "bogus"})
	expectCode(t, err, CodePackTierInvalid)
	_, err = Pack(PackOptions{SkillDir: skillDir, OutDir: filepath.Join(tmp, "o3"), Tier: TierSystemOwner, KeyFile: keyPath})
	expectCode(t, err, CodePublisherRequired)
	_, err = Pack(PackOptions{SkillDir: skillDir, OutDir: filepath.Join(tmp, "o4"), Tier: TierSystemOwner, KeyFile: filepath.Join(tmp, "missing.key"), PublisherID: "dept-ops"})
	expectCode(t, err, CodeKeyFileMissing)
	badKey := filepath.Join(tmp, "bad.key")
	if werr := os.WriteFile(badKey, []byte(`{"private_key":"AAAA","public_key":"BBBB"}`), 0o600); werr != nil {
		t.Fatal(werr)
	}
	_, err = Pack(PackOptions{SkillDir: skillDir, OutDir: filepath.Join(tmp, "o5"), Tier: TierSystemOwner, KeyFile: badKey, PublisherID: "dept-ops"})
	expectCode(t, err, CodeKeyFileInvalid)
	_, err = Pack(PackOptions{SkillDir: skillDir, OutDir: filepath.Join(tmp, "o6"), Tier: TierSystemOwner, KeyFile: keyPath, PublisherID: "dept-ops"})
	expectCode(t, err, CodeTrustStoreMissing)
	badTrust := filepath.Join(tmp, "bad-trust.json")
	if werr := os.WriteFile(badTrust, []byte(`not-json`), 0o644); werr != nil {
		t.Fatal(werr)
	}
	_, err = Pack(PackOptions{SkillDir: skillDir, OutDir: filepath.Join(tmp, "o7"), Tier: TierSystemOwner, KeyFile: keyPath, PublisherID: "dept-ops", TrustFile: badTrust})
	expectCode(t, err, CodeTrustStoreInvalid)
	_, err = Pack(PackOptions{SkillDir: skillDir, OutDir: filepath.Join(tmp, "o8"), Tier: TierOfficial, KeyFile: keyPath, PublisherID: "dept-ops", Reviewer: "alice"})
	expectCode(t, err, CodeReviewNotAllowed)

	wrapperPath := filepath.Join(tmp, "anchor-policy.json")
	wrapper := map[string]any{
		"skills": map[string]any{"store_dir": "skills"},
		"skill_trust": map[string]any{
			"system_owner_keys": []TrustKey{trustKeyOf(key, "dept-ops")},
		},
	}
	wrapperRaw, err := json.Marshal(wrapper)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wrapperPath, wrapperRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	outWrapper := filepath.Join(tmp, "o-wrapper")
	mustPack(t, PackOptions{SkillDir: skillDir, OutDir: outWrapper, Tier: TierSystemOwner, KeyFile: keyPath, PublisherID: "dept-ops", TrustFile: wrapperPath})
	mustVerify(t, VerifyOptions{Path: filepath.Join(outWrapper, "demo.skill-1.0.0.tar.gz"), TrustFile: wrapperPath})

	genPath := filepath.Join(tmp, "gen.key")
	info, err := GenerateKeyFile(genPath)
	if err != nil {
		t.Fatal(err)
	}
	if !info.OK || info.KeyID == "" || info.PublicKey == "" {
		t.Fatalf("unexpected key info: %+v", info)
	}
	pubRaw, err := base64.StdEncoding.DecodeString(info.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if info.KeyID != KeyIDForPublicKey(pubRaw) {
		t.Fatalf("key id mismatch: %s", info.KeyID)
	}
	loaded, err := LoadPublisherKey(genPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.KeyID != info.KeyID {
		t.Fatalf("loaded key id mismatch")
	}
	_, err = GenerateKeyFile(genPath)
	expectCode(t, err, CodeKeyExists)
	_, err = GenerateKeyFile("")
	expectCode(t, err, CodeKeyFileMissing)

	_, err = Verify(VerifyOptions{Path: filepath.Join(tmp, "does-not-exist.tar.gz")})
	expectCode(t, err, CodePackNotFound)
	emptyDir := filepath.Join(tmp, "empty-dir")
	if merr := os.MkdirAll(emptyDir, 0o755); merr != nil {
		t.Fatal(merr)
	}
	_, err = Verify(VerifyOptions{Path: emptyDir})
	expectCode(t, err, CodeManifestMissing)
	notTar := filepath.Join(tmp, "plain.txt")
	if werr := os.WriteFile(notTar, []byte("x"), 0o644); werr != nil {
		t.Fatal(werr)
	}
	_, err = Verify(VerifyOptions{Path: notTar})
	expectCode(t, err, CodePackPathInvalid)
	_, err = Verify(VerifyOptions{Path: ""})
	expectCode(t, err, CodePackPathInvalid)

	trustMissing := filepath.Join(tmp, "no-such-trust.json")
	packOut := filepath.Join(tmp, "o-owner")
	mustPack(t, PackOptions{SkillDir: skillDir, OutDir: packOut, Tier: TierSystemOwner, KeyFile: keyPath, PublisherID: "dept-ops", TrustFile: trustPath})
	_, err = Verify(VerifyOptions{Path: filepath.Join(packOut, "demo.skill-1.0.0.tar.gz"), TrustFile: trustMissing})
	expectCode(t, err, CodeTrustStoreMissing)
}
