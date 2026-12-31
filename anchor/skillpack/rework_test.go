package skillpack

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTrustStoreKeyBindingAndOfficialReservation(t *testing.T) {
	tmp := t.TempDir()
	skillDir := writeValidSkill(t, filepath.Join(tmp, "skills"), "demo.skill", "1.0.0", "")
	keyPath := filepath.Join(tmp, "publisher.key")
	key := testKey(t, tmp, "publisher.key")
	otherPath := filepath.Join(tmp, "other.key")
	other := testKey(t, tmp, "other.key")
	validTrust := writeTrustFile(t, filepath.Join(tmp, "trust.json"),
		[]TrustKey{trustKeyOf(key, "dept-ops")},
		[]TrustKey{trustKeyOf(key, "dept-ops")}, nil)
	ownerOut := filepath.Join(tmp, "owner")
	mustPack(t, PackOptions{
		SkillDir: skillDir, OutDir: ownerOut, Tier: TierSystemOwner,
		KeyFile: keyPath, PublisherID: "dept-ops", TrustFile: validTrust,
	})
	sharedOut := filepath.Join(tmp, "shared")
	mustPack(t, PackOptions{
		SkillDir: skillDir, OutDir: sharedOut, Tier: TierShared,
		KeyFile: keyPath, PublisherID: "dept-ops", TrustFile: validTrust,
		Reviewer: "alice", ReviewedAtMs: 1700000000000, ReviewNote: "reviewed",
	})
	ownerTar := filepath.Join(ownerOut, "demo.skill-1.0.0.tar.gz")
	sharedTar := filepath.Join(sharedOut, "demo.skill-1.0.0.tar.gz")

	officialID := builtinOfficialRoots[0].KeyID
	attackerPub := base64.StdEncoding.EncodeToString(other.Public)
	badOfficialIDTrust := writeTrustFile(t, filepath.Join(tmp, "trust-bad-official-id.json"),
		[]TrustKey{{KeyID: officialID, PublisherID: "dept-ops", PublicKey: attackerPub}},
		[]TrustKey{{KeyID: officialID, PublisherID: "dept-ops", PublicKey: attackerPub}}, nil)
	_, err := LoadTrustStore(badOfficialIDTrust)
	expectCode(t, err, CodeTrustKeyIDMismatch)
	_, err = Verify(VerifyOptions{Path: ownerTar, TrustFile: badOfficialIDTrust})
	expectCode(t, err, CodeTrustKeyIDMismatch)
	_, err = Verify(VerifyOptions{Path: sharedTar, TrustFile: badOfficialIDTrust})
	expectCode(t, err, CodeTrustKeyIDMismatch)
	_, err = Pack(PackOptions{
		SkillDir: skillDir, OutDir: filepath.Join(tmp, "bad-owner-pack"), Tier: TierSystemOwner,
		KeyFile: keyPath, PublisherID: "dept-ops", TrustFile: badOfficialIDTrust,
	})
	expectCode(t, err, CodeTrustKeyIDMismatch)

	mismatchTrust := writeTrustFile(t, filepath.Join(tmp, "trust-key-mismatch.json"),
		[]TrustKey{{KeyID: key.KeyID, PublisherID: "dept-ops", PublicKey: base64.StdEncoding.EncodeToString(other.Public)}}, nil, nil)
	_, err = Pack(PackOptions{
		SkillDir: skillDir, OutDir: filepath.Join(tmp, "mismatch-pack"), Tier: TierSystemOwner,
		KeyFile: keyPath, PublisherID: "dept-ops", TrustFile: mismatchTrust,
	})
	expectCode(t, err, CodeTrustKeyIDMismatch)

	originalRoots := builtinOfficialRoots
	defer func() { builtinOfficialRoots = originalRoots }()
	officialKeyPath := filepath.Join(tmp, "official.key")
	officialKey := testKey(t, tmp, "official.key")
	officialRoot := trustKeyOf(officialKey, "platform-official")
	builtinOfficialRoots = []TrustKey{officialRoot}
	trustWithOfficial := writeTrustFile(t, filepath.Join(tmp, "trust-with-official.json"),
		[]TrustKey{officialRoot}, []TrustKey{officialRoot}, nil)
	_, err = Pack(PackOptions{
		SkillDir: skillDir, OutDir: filepath.Join(tmp, "official-as-owner"),
		Tier: TierSystemOwner, KeyFile: officialKeyPath, PublisherID: "platform-official", TrustFile: trustWithOfficial,
	})
	expectCode(t, err, CodeTierDowngradeDenied)
	_, err = Pack(PackOptions{
		SkillDir: skillDir, OutDir: filepath.Join(tmp, "official-as-shared"),
		Tier: TierShared, KeyFile: officialKeyPath, PublisherID: "platform-official", TrustFile: trustWithOfficial,
		Reviewer: "alice", ReviewedAtMs: 1700000000000, ReviewNote: "reviewed",
	})
	expectCode(t, err, CodeTierDowngradeDenied)

	officialOut := filepath.Join(tmp, "official")
	mustPack(t, PackOptions{
		SkillDir: skillDir, OutDir: officialOut, Tier: TierOfficial,
		KeyFile: officialKeyPath, PublisherID: "platform-official",
	})
	officialTar := filepath.Join(officialOut, "demo.skill-1.0.0.tar.gz")
	mustVerify(t, VerifyOptions{Path: officialTar, TrustFile: trustWithOfficial})
	mOfficial, entries, raw := craftManifestFromPack(t, officialOut)
	downgraded := *mOfficial
	downgraded.TrustTier = TierSystemOwner
	downgraded.PublisherID = "platform-official"
	downgradedTar, _ := resignAndWrite(t, filepath.Join(tmp, "downgraded"), &downgraded, officialKey, raw)
	_, err = Verify(VerifyOptions{Path: downgradedTar, TrustFile: trustWithOfficial})
	expectCode(t, err, CodeTierDowngradeDenied)
	_ = entries

	_, err = Pack(PackOptions{
		SkillDir: skillDir, OutDir: filepath.Join(tmp, "official-inject"),
		Tier: TierOfficial, KeyFile: otherPath, PublisherID: "platform-official", TrustFile: trustWithOfficial,
	})
	expectCode(t, err, CodeTrustRootMismatch)
}

func TestDraftIdentityAndAllowDraftSemantics(t *testing.T) {
	tmp := t.TempDir()
	skillDir := writeValidSkill(t, filepath.Join(tmp, "skills"), "demo.skill", "1.0.0", "")
	keyPath := filepath.Join(tmp, "publisher.key")
	testKey(t, tmp, "publisher.key")
	draftOut := filepath.Join(tmp, "draft")
	mustPack(t, PackOptions{SkillDir: skillDir, OutDir: draftOut, Unsigned: true})
	draftTar := filepath.Join(draftOut, "demo.skill-1.0.0.tar.gz")
	dvr, derr := Verify(VerifyOptions{Path: draftTar})
	expectCode(t, derr, CodeUnsignedDraft)
	if dvr == nil || dvr.OK || dvr.Trusted || dvr.StructuralOnly {
		t.Fatalf("default draft result wrong: %+v", dvr)
	}
	sv, serr := Verify(VerifyOptions{Path: draftTar, AllowDraft: true})
	if serr != nil {
		t.Fatalf("allow-draft structural verify error: %v", serr)
	}
	if sv == nil || sv.OK || sv.Trusted || !sv.StructuralOnly || sv.ReasonCode != CodeUnsignedDraft || !sv.Draft {
		t.Fatalf("allow-draft must be structural-only untrusted: %+v", sv)
	}

	_, err := Pack(PackOptions{SkillDir: skillDir, OutDir: filepath.Join(tmp, "draft-spoof"), Unsigned: true, PublisherID: "platform-official"})
	expectCode(t, err, CodeDraftIdentityConflict)
	_, err = Pack(PackOptions{SkillDir: skillDir, OutDir: filepath.Join(tmp, "draft-review"), Unsigned: true, Reviewer: "alice"})
	expectCode(t, err, CodeTierConflict)

	mDraft, _, raw := craftManifestFromPack(t, draftOut)
	spoof := *mDraft
	spoof.PublisherID = "platform-official"
	spoofDir := filepath.Join(tmp, "draft-spoof-pack")
	writeCraftedPack(t, spoofDir, &spoof, raw)
	_, err = Verify(VerifyOptions{Path: filepath.Join(spoofDir, "demo.skill-1.0.0.tar.gz"), AllowDraft: true})
	expectCode(t, err, CodeDraftPublisherInvalid)
	_, err = Verify(VerifyOptions{Path: filepath.Join(spoofDir, "demo.skill-1.0.0.tar.gz")})
	expectCode(t, err, CodeDraftPublisherInvalid)

	withReview := *mDraft
	withReview.Review = &Review{Reviewer: "alice", ReviewedAtMs: 1700000000000, Note: "fake"}
	reviewDir := filepath.Join(tmp, "draft-review-pack")
	writeCraftedPack(t, reviewDir, &withReview, raw)
	_, err = Verify(VerifyOptions{Path: filepath.Join(reviewDir, "demo.skill-1.0.0.tar.gz"), AllowDraft: true})
	expectCode(t, err, CodeDraftReviewInvalid)

	emptyPub := *mDraft
	emptyPub.PublisherID = ""
	emptyDir := filepath.Join(tmp, "draft-empty-pub")
	writeCraftedPack(t, emptyDir, &emptyPub, raw)
	ev, eerr := Verify(VerifyOptions{Path: filepath.Join(emptyDir, "demo.skill-1.0.0.tar.gz"), AllowDraft: true})
	if eerr != nil || ev.OK || ev.Trusted || !ev.StructuralOnly {
		t.Fatalf("draft with empty publisher should remain untrusted structural-only: %+v err=%v", ev, eerr)
	}
	_ = keyPath
}

func TestManifestDuplicateAndCaseKeys(t *testing.T) {
	tmp := t.TempDir()
	skillDir := writeValidSkill(t, filepath.Join(tmp, "skills"), "demo.skill", "1.0.0", "")
	keyPath := filepath.Join(tmp, "publisher.key")
	key := testKey(t, tmp, "publisher.key")
	trustPath := writeTrustFile(t, filepath.Join(tmp, "trust.json"), []TrustKey{trustKeyOf(key, "dept-ops")}, nil, nil)
	outDir := filepath.Join(tmp, "out")
	mustPack(t, PackOptions{
		SkillDir: skillDir, OutDir: outDir, Tier: TierSystemOwner,
		KeyFile: keyPath, PublisherID: "dept-ops", TrustFile: trustPath,
	})
	raw, err := os.ReadFile(filepath.Join(outDir, ManifestFileName))
	if err != nil {
		t.Fatal(err)
	}
	tarRaw, err := os.ReadFile(filepath.Join(outDir, "demo.skill-1.0.0.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	verifyRawManifest := func(name string, manifestRaw []byte) (string, error) {
		dir := filepath.Join(tmp, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ManifestFileName), manifestRaw, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "demo.skill-1.0.0.tar.gz"), tarRaw, 0o644); err != nil {
			t.Fatal(err)
		}
		res, verr := Verify(VerifyOptions{Path: filepath.Join(dir, "demo.skill-1.0.0.tar.gz"), TrustFile: trustPath})
		if res != nil {
			return res.ReasonCode, verr
		}
		return "", verr
	}
	dup := append([]byte(`{"schema":"agentos.skillpack/v1",`), raw[1:]...)
	_, err = verifyRawManifest("dup", dup)
	expectCode(t, err, CodeManifestDuplicateKey)
	if !bytes.Contains(raw, []byte(`"skill_id":`)) {
		t.Fatal("fixture manifest missing skill_id key")
	}
	caseVariant := bytes.Replace(raw, []byte(`"skill_id":`), []byte(`"Skill_ID":`), 1)
	_, err = verifyRawManifest("case", caseVariant)
	expectCode(t, err, CodeManifestUnknownField)
	nestedDup := bytes.Replace(raw, []byte(`"files":[{"path":`), []byte(`"files":[{"path":"dup","path":`), 1)
	if bytes.Equal(nestedDup, raw) {
		t.Fatal("fixture manifest missing files[0].path prefix")
	}
	_, err = verifyRawManifest("nested-dup", nestedDup)
	expectCode(t, err, CodeManifestDuplicateKey)
}

func TestArchiveTrailingAndDirectoryArchiveDigest(t *testing.T) {
	tmp := t.TempDir()
	skillDir := writeValidSkill(t, filepath.Join(tmp, "skills"), "demo.skill", "1.0.0", "")
	keyPath := filepath.Join(tmp, "publisher.key")
	key := testKey(t, tmp, "publisher.key")
	trustPath := writeTrustFile(t, filepath.Join(tmp, "trust.json"), []TrustKey{trustKeyOf(key, "dept-ops")}, nil, nil)
	outDir := filepath.Join(tmp, "out")
	mustPack(t, PackOptions{
		SkillDir: skillDir, OutDir: outDir, Tier: TierSystemOwner,
		KeyFile: keyPath, PublisherID: "dept-ops", TrustFile: trustPath,
	})
	m, entries, raw := craftManifestFromPack(t, outDir)

	trailing := append(append([]byte(nil), raw...), []byte("trailing-junk")...)
	trailingTar, _ := resignAndWrite(t, filepath.Join(tmp, "trailing"), m, key, trailing)
	_, err := Verify(VerifyOptions{Path: trailingTar, TrustFile: trustPath})
	expectCode(t, err, CodeArchiveInvalid)

	badDigest := *m
	badDigest.ArchiveSHA256 = "sha256:" + strings.Repeat("0", 64)
	signCraftedManifest(t, &badDigest, key)
	dir := extractToDirectory(t, filepath.Join(tmp, "dir-bad-archive-sha"), entries, filepath.Join(outDir, ManifestFileName))
	rawManifest, err := encodeManifestFile(&badDigest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestFileName), rawManifest, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = Verify(VerifyOptions{Path: dir, TrustFile: trustPath})
	expectCode(t, err, CodeArchiveDigestMismatch)
}
