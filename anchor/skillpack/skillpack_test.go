package skillpack

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPackVerifySystemOwnerSharedAndDraft(t *testing.T) {
	tmp := t.TempDir()
	skillDir := writeValidSkill(t, filepath.Join(tmp, "skills"), "demo.skill", "1.0.0", "")
	keyPath := filepath.Join(tmp, "publisher.key")
	key := testKey(t, tmp, "publisher.key")
	trustPath := writeTrustFile(t, filepath.Join(tmp, "trust.json"),
		[]TrustKey{trustKeyOf(key, "dept-ops")},
		[]TrustKey{trustKeyOf(key, "dept-ops")}, nil)

	ownerOut := filepath.Join(tmp, "out-owner")
	ownerRes := mustPack(t, PackOptions{
		SkillDir: skillDir, OutDir: ownerOut, Tier: TierSystemOwner,
		KeyFile: keyPath, PublisherID: "dept-ops", TrustFile: trustPath, CreatedAtMs: 1700000000000,
	})
	if ownerRes.TrustTier != TierSystemOwner || ownerRes.Draft || ownerRes.KeyID != key.KeyID {
		t.Fatalf("unexpected owner pack result: %+v", ownerRes)
	}
	tarPath := filepath.Join(ownerOut, "demo.skill-1.0.0.tar.gz")
	vr := mustVerify(t, VerifyOptions{Path: tarPath, TrustFile: trustPath})
	if vr.Mode != "archive" || !vr.ArchiveVerified || vr.TrustTier != TierSystemOwner || vr.Draft || vr.UnsignedDraft {
		t.Fatalf("unexpected owner verify result: %+v", vr)
	}
	vrDir := mustVerify(t, VerifyOptions{Path: ownerOut, TrustFile: trustPath})
	if vrDir.Mode != "archive" || !vrDir.OK {
		t.Fatalf("out dir verify failed: %+v", vrDir)
	}

	sharedOut := filepath.Join(tmp, "out-shared")
	sharedRes := mustPack(t, PackOptions{
		SkillDir: skillDir, OutDir: sharedOut, Tier: TierShared,
		KeyFile: keyPath, PublisherID: "dept-ops", TrustFile: trustPath,
		Reviewer: "alice", ReviewedAtMs: 1700000001000, ReviewNote: "strict lint reviewed",
	})
	if sharedRes.TrustTier != TierShared {
		t.Fatalf("unexpected shared tier: %+v", sharedRes)
	}
	mShared := readManifestFile(t, filepath.Join(sharedOut, ManifestFileName))
	if mShared.Review == nil || mShared.Review.Reviewer != "alice" || mShared.Review.Note != "strict lint reviewed" || mShared.Review.ReviewedAtMs != 1700000001000 {
		t.Fatalf("shared review missing in manifest: %+v", mShared.Review)
	}
	mustVerify(t, VerifyOptions{Path: filepath.Join(sharedOut, "demo.skill-1.0.0.tar.gz"), TrustFile: trustPath})

	draftOut := filepath.Join(tmp, "out-draft")
	draftRes := mustPack(t, PackOptions{SkillDir: skillDir, OutDir: draftOut, Unsigned: true})
	if !draftRes.Draft || draftRes.TrustTier != TierDraft {
		t.Fatalf("draft pack not marked draft: %+v", draftRes)
	}
	mDraft := readManifestFile(t, filepath.Join(draftOut, ManifestFileName))
	if !mDraft.Draft || mDraft.TrustTier != TierDraft || mDraft.SignatureAlg != AlgNone || mDraft.Signature != "" || mDraft.KeyID != "" {
		t.Fatalf("draft manifest marker invalid: %+v", mDraft)
	}
	draftTar := filepath.Join(draftOut, "demo.skill-1.0.0.tar.gz")
	dvr, derr := Verify(VerifyOptions{Path: draftTar})
	expectCode(t, derr, CodeUnsignedDraft)
	if dvr == nil || !dvr.Draft || !dvr.UnsignedDraft || dvr.OK {
		t.Fatalf("draft verify result not flagged: %+v", dvr)
	}
	okDraft, okDraftErr := Verify(VerifyOptions{Path: draftTar, AllowDraft: true})
	if okDraftErr != nil {
		t.Fatalf("allowed draft verify returned error: %v", okDraftErr)
	}
	if okDraft == nil || !okDraft.Draft || !okDraft.UnsignedDraft || okDraft.OK || okDraft.Trusted || !okDraft.StructuralOnly || okDraft.ReasonCode != CodeUnsignedDraft {
		t.Fatalf("allowed draft must be structural-only and untrusted: %+v", okDraft)
	}
	if dvr.Trusted || dvr.StructuralOnly {
		t.Fatalf("default draft rejection must not be structural-only: %+v", dvr)
	}
	entries := readArchiveEntries(t, draftTar)
	extractDir := extractToDirectory(t, filepath.Join(tmp, "draft-dir"), entries, filepath.Join(draftOut, ManifestFileName))
	okDirDraft, okDirDraftErr := Verify(VerifyOptions{Path: extractDir, AllowDraft: true})
	if okDirDraftErr != nil {
		t.Fatalf("draft directory verify returned error: %v", okDirDraftErr)
	}
	if okDirDraft.Mode != "directory" || okDirDraft.OK || okDirDraft.Trusted || !okDirDraft.StructuralOnly {
		t.Fatalf("draft directory verify must be structural-only and untrusted: %+v", okDirDraft)
	}
}

func TestDeterministicBytesAndVersionImmutability(t *testing.T) {
	tmp := t.TempDir()
	skillsRoot := filepath.Join(tmp, "skills")
	skillDir := writeValidSkill(t, skillsRoot, "demo.skill", "1.0.0", "")
	keyPath := filepath.Join(tmp, "publisher.key")
	key := testKey(t, tmp, "publisher.key")
	trustPath := writeTrustFile(t, filepath.Join(tmp, "trust.json"), []TrustKey{trustKeyOf(key, "dept-ops")}, nil, nil)
	base := PackOptions{
		SkillDir: skillDir, Tier: TierSystemOwner, KeyFile: keyPath,
		PublisherID: "dept-ops", TrustFile: trustPath, CreatedAtMs: 1700000002000,
	}
	out1 := filepath.Join(tmp, "out1")
	out2 := filepath.Join(tmp, "out2")
	base.OutDir = out1
	mustPack(t, base)
	base.OutDir = out2
	mustPack(t, base)
	a1, err := os.ReadFile(filepath.Join(out1, "demo.skill-1.0.0.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	a2, err := os.ReadFile(filepath.Join(out2, "demo.skill-1.0.0.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a1, a2) {
		t.Fatal("archive bytes differ for identical inputs")
	}
	m1, err := os.ReadFile(filepath.Join(out1, ManifestFileName))
	if err != nil {
		t.Fatal(err)
	}
	m2, err := os.ReadFile(filepath.Join(out2, ManifestFileName))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(m1, m2) {
		t.Fatal("manifest bytes differ for identical inputs")
	}
	base.OutDir = out1
	mustPack(t, base)

	store := filepath.Join(tmp, "store")
	storePkg := filepath.Join(store, "demo.skill", "1.0.0")
	entries := readArchiveEntries(t, filepath.Join(out1, "demo.skill-1.0.0.tar.gz"))
	for name, data := range entries {
		if name == LintReportName {
			continue
		}
		target := filepath.Join(storePkg, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	storeOpts := base
	storeOpts.OutDir = filepath.Join(tmp, "out-store-ok")
	storeOpts.DigestStore = store
	mustPack(t, storeOpts)

	writeValidSkill(t, skillsRoot, "demo.skill", "1.0.0", "\nsecond revision\n")
	changed1 := base
	changed1.OutDir = out1
	_, err = Pack(changed1)
	expectCode(t, err, CodeVersionDigestMismatch)
	changed2 := base
	changed2.OutDir = filepath.Join(tmp, "out3")
	changed2.DigestStore = store
	_, err = Pack(changed2)
	expectCode(t, err, CodeVersionDigestMismatch)
}

func TestPackLintStrictPrecondition(t *testing.T) {
	tmp := t.TempDir()
	skillDir := writeValidSkill(t, filepath.Join(tmp, "skills"), "demo.skill", "1.0.0", "")
	manifestPath := filepath.Join(skillDir, "manifest.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m["tags"] = []string{"BAD_TAG"}
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, append(out, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = Pack(PackOptions{SkillDir: skillDir, OutDir: filepath.Join(tmp, "out"), Unsigned: true})
	expectCode(t, err, CodePackLintFailed)

	emptyDir := filepath.Join(tmp, "empty")
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = Pack(PackOptions{SkillDir: emptyDir, OutDir: filepath.Join(tmp, "out-empty"), Unsigned: true})
	expectCode(t, err, CodePackLintFailed)
}

func TestOfficialTierAndDowngrade(t *testing.T) {
	originalRoots := builtinOfficialRoots
	defer func() { builtinOfficialRoots = originalRoots }()
	tmp := t.TempDir()
	skillDir := writeValidSkill(t, filepath.Join(tmp, "skills"), "demo.skill", "1.0.0", "")
	ownerKeyPath := filepath.Join(tmp, "owner.key")
	testKey(t, tmp, "owner.key")
	_, err := Pack(PackOptions{
		SkillDir: skillDir, OutDir: filepath.Join(tmp, "out-bad-official"),
		Tier: TierOfficial, KeyFile: ownerKeyPath, PublisherID: "platform-official",
	})
	expectCode(t, err, CodeTrustRootMismatch)

	officialKeyPath := filepath.Join(tmp, "official.key")
	officialKey := testKey(t, tmp, "official.key")
	builtinOfficialRoots = []TrustKey{trustKeyOf(officialKey, "platform-official")}
	officialOut := filepath.Join(tmp, "out-official")
	mustPack(t, PackOptions{
		SkillDir: skillDir, OutDir: officialOut,
		Tier: TierOfficial, KeyFile: officialKeyPath, PublisherID: "platform-official",
	})
	officialTar := filepath.Join(officialOut, "demo.skill-1.0.0.tar.gz")
	vr := mustVerify(t, VerifyOptions{Path: officialTar})
	if vr.TrustTier != TierOfficial || vr.KeyID != officialKey.KeyID {
		t.Fatalf("unexpected official verify result: %+v", vr)
	}

	m, _, _ := craftManifestFromPack(t, officialOut)
	entries := readArchiveEntries(t, officialTar)
	m.TrustTier = TierSystemOwner
	m.PublisherID = "dept-ops"
	archiveData := archiveFromMap(t, entries)
	trustEmpty := writeTrustFile(t, filepath.Join(tmp, "trust-empty.json"), nil, nil, nil)
	downgradeDir := filepath.Join(tmp, "out-downgrade")
	downgradeTar, _ := resignAndWrite(t, downgradeDir, m, officialKey, archiveData)
	_, err = Verify(VerifyOptions{Path: downgradeTar, TrustFile: trustEmpty})
	expectCode(t, err, CodeTierDowngradeDenied)

	builtinOfficialRoots = originalRoots
	_, err = Verify(VerifyOptions{Path: officialTar})
	expectCode(t, err, CodeTrustRootMismatch)

	ownerKeyPath2 := filepath.Join(tmp, "owner2.key")
	ownerKey := testKey(t, tmp, "owner2.key")
	trustOwnersOnly := writeTrustFile(t, filepath.Join(tmp, "trust-owners.json"), []TrustKey{trustKeyOf(ownerKey, "dept-ops")}, nil, nil)
	_, err = Pack(PackOptions{
		SkillDir: skillDir, OutDir: filepath.Join(tmp, "out-shared-downgrade"),
		Tier: TierShared, KeyFile: ownerKeyPath2, PublisherID: "dept-ops", TrustFile: trustOwnersOnly,
		Reviewer: "alice", ReviewedAtMs: 1700000000000, ReviewNote: "review",
	})
	expectCode(t, err, CodeTierDowngradeDenied)
}

func TestTrustRootMismatchRevokedExpiredAndPublisher(t *testing.T) {
	tmp := t.TempDir()
	skillDir := writeValidSkill(t, filepath.Join(tmp, "skills"), "demo.skill", "1.0.0", "")
	keyPath := filepath.Join(tmp, "publisher.key")
	key := testKey(t, tmp, "publisher.key")
	otherKey := testKey(t, tmp, "other.key")
	trustPath := writeTrustFile(t, filepath.Join(tmp, "trust.json"), []TrustKey{trustKeyOf(key, "dept-ops")}, nil, nil)
	outDir := filepath.Join(tmp, "out-owner")
	packRes := mustPack(t, PackOptions{
		SkillDir: skillDir, OutDir: outDir, Tier: TierSystemOwner,
		KeyFile: keyPath, PublisherID: "dept-ops", TrustFile: trustPath,
	})
	tarPath := filepath.Join(outDir, "demo.skill-1.0.0.tar.gz")
	mustVerify(t, VerifyOptions{Path: tarPath, TrustFile: trustPath})

	sharedOnlyTrust := writeTrustFile(t, filepath.Join(tmp, "trust-shared-only.json"), nil, []TrustKey{trustKeyOf(key, "dept-ops")}, nil)
	_, err := Verify(VerifyOptions{Path: tarPath, TrustFile: sharedOnlyTrust})
	expectCode(t, err, CodeTrustRootMismatch)

	unknownTrust := writeTrustFile(t, filepath.Join(tmp, "trust-unknown.json"), []TrustKey{trustKeyOf(otherKey, "dept-ops")}, nil, nil)
	_, err = Verify(VerifyOptions{Path: tarPath, TrustFile: unknownTrust})
	expectCode(t, err, CodeKeyUnknown)

	revoked := trustKeyOf(key, "dept-ops")
	revoked.Revoked = true
	revokedTrust := writeTrustFile(t, filepath.Join(tmp, "trust-revoked.json"), []TrustKey{revoked}, nil, nil)
	_, err = Verify(VerifyOptions{Path: tarPath, TrustFile: revokedTrust})
	expectCode(t, err, CodeKeyRevoked)

	expiring := trustKeyOf(key, "dept-ops")
	expiring.NotAfterMs = time.Now().Add(time.Hour).UnixMilli()
	expiringTrust := writeTrustFile(t, filepath.Join(tmp, "trust-expiring.json"), []TrustKey{expiring}, nil, nil)
	expOut := filepath.Join(tmp, "out-expiring")
	mustPack(t, PackOptions{
		SkillDir: skillDir, OutDir: expOut, Tier: TierSystemOwner,
		KeyFile: keyPath, PublisherID: "dept-ops", TrustFile: expiringTrust,
	})
	expTar := filepath.Join(expOut, "demo.skill-1.0.0.tar.gz")
	_, err = Verify(VerifyOptions{Path: expTar, TrustFile: expiringTrust, NowMs: time.Now().Add(2 * time.Hour).UnixMilli()})
	expectCode(t, err, CodeKeyExpired)

	wrongPublisher := writeTrustFile(t, filepath.Join(tmp, "trust-publisher.json"), []TrustKey{trustKeyOf(key, "someone-else")}, nil, nil)
	_, err = Pack(PackOptions{
		SkillDir: skillDir, OutDir: filepath.Join(tmp, "out-pub"), Tier: TierSystemOwner,
		KeyFile: keyPath, PublisherID: "dept-ops", TrustFile: wrongPublisher,
	})
	expectCode(t, err, CodePublisherMismatch)

	_, err = Pack(PackOptions{
		SkillDir: skillDir, OutDir: filepath.Join(tmp, "out-unknown"), Tier: TierSystemOwner,
		KeyFile: filepath.Join(tmp, "other.key"), PublisherID: "dept-ops", TrustFile: trustPath,
	})
	expectCode(t, err, CodeKeyUnknown)
	if packRes.PackageDigest == "" {
		t.Fatal("pack result missing digest")
	}
}

func TestSharedReviewStrictLintAndPins(t *testing.T) {
	tmp := t.TempDir()
	skillDir := writeValidSkill(t, filepath.Join(tmp, "skills"), "demo.skill", "1.0.0", "")
	keyPath := filepath.Join(tmp, "publisher.key")
	key := testKey(t, tmp, "publisher.key")
	trustPath := writeTrustFile(t, filepath.Join(tmp, "trust.json"),
		[]TrustKey{trustKeyOf(key, "dept-ops")}, []TrustKey{trustKeyOf(key, "dept-ops")}, nil)
	base := PackOptions{
		SkillDir: skillDir, OutDir: filepath.Join(tmp, "out"), Tier: TierShared,
		KeyFile: keyPath, PublisherID: "dept-ops", TrustFile: trustPath,
	}
	_, err := Pack(base)
	expectCode(t, err, CodeSharedReviewMissing)
	base.Reviewer = "alice"
	_, err = Pack(base)
	expectCode(t, err, CodeSharedReviewIncomplete)
	base.ReviewedAtMs = 1700000000000
	base.ReviewNote = "reviewed"
	sharedOut := filepath.Join(tmp, "out-shared")
	base.OutDir = sharedOut
	mustPack(t, base)
	tarPath := filepath.Join(sharedOut, "demo.skill-1.0.0.tar.gz")
	mustVerify(t, VerifyOptions{Path: tarPath, TrustFile: trustPath})

	m, entries, raw := craftManifestFromPack(t, sharedOut)
	clone := *m
	clone.Review = nil
	tarPath2, _ := resignAndWrite(t, filepath.Join(tmp, "out-no-review"), &clone, key, raw)
	_, err = Verify(VerifyOptions{Path: tarPath2, TrustFile: trustPath})
	expectCode(t, err, CodeSharedReviewMissing)

	clone2 := *m
	clone2.Review = &Review{Reviewer: "", ReviewedAtMs: 1700000000000, Note: "note"}
	tarPath3, _ := resignAndWrite(t, filepath.Join(tmp, "out-partial-review"), &clone2, key, raw)
	_, err = Verify(VerifyOptions{Path: tarPath3, TrustFile: trustPath})
	expectCode(t, err, CodeSharedReviewIncomplete)

	modifiedEntries := map[string][]byte{}
	for k, v := range entries {
		modifiedEntries[k] = v
	}
	var report map[string]any
	if err := json.Unmarshal(entries[LintReportName], &report); err != nil {
		t.Fatal(err)
	}
	report["strict"] = false
	reportRaw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	modifiedEntries[LintReportName] = reportRaw
	clone3 := *m
	updateManifestFile(&clone3, LintReportName, reportRaw)
	archiveData := archiveFromMap(t, modifiedEntries)
	tarPath4, _ := resignAndWrite(t, filepath.Join(tmp, "out-not-strict"), &clone3, key, archiveData)
	_, err = Verify(VerifyOptions{Path: tarPath4, TrustFile: trustPath})
	expectCode(t, err, CodeSharedRequiresStrict)

	pins := map[string]string{"demo.skill@1.0.0": strings.Repeat("0", 64)}
	pinnedTrust := writeTrustFile(t, filepath.Join(tmp, "trust-pinned.json"), nil, []TrustKey{trustKeyOf(key, "dept-ops")}, pins)
	_, err = Verify(VerifyOptions{Path: tarPath, TrustFile: pinnedTrust})
	expectCode(t, err, CodePinDigestMismatch)

	goodPins := map[string]string{"demo.skill@1.0.0": m.PackageDigest}
	goodTrust := writeTrustFile(t, filepath.Join(tmp, "trust-good-pin.json"), nil, []TrustKey{trustKeyOf(key, "dept-ops")}, goodPins)
	mustVerify(t, VerifyOptions{Path: tarPath, TrustFile: goodTrust})
}

func TestTamperDraftConfusionAndSerials(t *testing.T) {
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
	m, _, archiveRaw := craftManifestFromPack(t, outDir)

	tamperedArchive := append([]byte(nil), archiveRaw...)
	tamperedArchive[len(tamperedArchive)-1] ^= 0xff
	dir1 := filepath.Join(tmp, "out-tamper-archive")
	writeCraftedPack(t, dir1, m, tamperedArchive)
	_, err := Verify(VerifyOptions{Path: filepath.Join(dir1, "demo.skill-1.0.0.tar.gz"), TrustFile: trustPath})
	expectCode(t, err, CodeArchiveDigestMismatch)

	mPub := *m
	mPub.CreatedAtMs = m.CreatedAtMs + 1
	dir2 := filepath.Join(tmp, "out-tamper-manifest")
	writeCraftedPack(t, dir2, &mPub, archiveRaw)
	_, err = Verify(VerifyOptions{Path: filepath.Join(dir2, "demo.skill-1.0.0.tar.gz"), TrustFile: trustPath})
	expectCode(t, err, CodeSignatureInvalid)

	manifestRaw, err := os.ReadFile(filepath.Join(outDir, ManifestFileName))
	if err != nil {
		t.Fatal(err)
	}
	var rawMap map[string]any
	if err := json.Unmarshal(manifestRaw, &rawMap); err != nil {
		t.Fatal(err)
	}
	rawMap["unknown_extra"] = "x"
	unknownRaw, err := json.Marshal(rawMap)
	if err != nil {
		t.Fatal(err)
	}
	dir3 := filepath.Join(tmp, "out-unknown-field")
	if err := os.MkdirAll(dir3, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir3, ManifestFileName), unknownRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir3, "demo.skill-1.0.0.tar.gz"), archiveRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = Verify(VerifyOptions{Path: filepath.Join(dir3, "demo.skill-1.0.0.tar.gz"), TrustFile: trustPath})
	expectCode(t, err, CodeManifestUnknownField)

	mDraft := *m
	mDraft.Draft = true
	mDraft.TrustTier = TierDraft
	mDraft.PublisherID = TierDraft
	mDraft.SignatureAlg = AlgNone
	mDraft.KeyID = ""
	mDraft.Signature = ""
	dir4 := filepath.Join(tmp, "out-draft-confusion")
	writeCraftedPack(t, dir4, &mDraft, archiveRaw)
	dvr, derr := Verify(VerifyOptions{Path: filepath.Join(dir4, "demo.skill-1.0.0.tar.gz"), TrustFile: trustPath})
	expectCode(t, derr, CodeUnsignedDraft)
	if dvr == nil || !dvr.UnsignedDraft || dvr.OK || dvr.Trusted || dvr.StructuralOnly {
		t.Fatalf("draft confusion not flagged: %+v", dvr)
	}
	sdvr, sderr := Verify(VerifyOptions{Path: filepath.Join(dir4, "demo.skill-1.0.0.tar.gz"), AllowDraft: true})
	if sderr != nil || sdvr.OK || sdvr.Trusted || !sdvr.StructuralOnly {
		t.Fatalf("draft confusion allow-draft must remain untrusted structural-only: %+v err=%v", sdvr, sderr)
	}

	mDraftSig := mDraft
	mDraftSig.Signature = "abc"
	dir5 := filepath.Join(tmp, "out-draft-marker")
	writeCraftedPack(t, dir5, &mDraftSig, archiveRaw)
	_, err = Verify(VerifyOptions{Path: filepath.Join(dir5, "demo.skill-1.0.0.tar.gz")})
	expectCode(t, err, CodeDraftMarkerInvalid)

	mTierDraft := *m
	mTierDraft.TrustTier = TierDraft
	dir6 := filepath.Join(tmp, "out-tier-draft")
	writeCraftedPack(t, dir6, &mTierDraft, archiveRaw)
	_, err = Verify(VerifyOptions{Path: filepath.Join(dir6, "demo.skill-1.0.0.tar.gz"), AllowDraft: true})
	expectCode(t, err, CodeTrustTierInvalid)

	mBadSig := *m
	mBadSig.Signature = "!!!not-base64!!!"
	dir7 := filepath.Join(tmp, "out-bad-sig")
	writeCraftedPack(t, dir7, &mBadSig, archiveRaw)
	_, err = Verify(VerifyOptions{Path: filepath.Join(dir7, "demo.skill-1.0.0.tar.gz"), TrustFile: trustPath})
	expectCode(t, err, CodeSignatureInvalid)
}

func TestArchiveAndDirectoryNegatives(t *testing.T) {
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

	extraEntries := map[string][]byte{}
	for k, v := range entries {
		extraEntries[k] = v
	}
	extraEntries["extra.txt"] = []byte("extra")
	extraTar, _ := resignAndWrite(t, filepath.Join(tmp, "out-extra"), m, key, archiveFromMap(t, extraEntries))
	_, err := Verify(VerifyOptions{Path: extraTar, TrustFile: trustPath})
	expectCode(t, err, CodeFileExtra)

	missingEntries := map[string][]byte{}
	for k, v := range entries {
		missingEntries[k] = v
	}
	delete(missingEntries, "SKILL.md")
	missingTar, _ := resignAndWrite(t, filepath.Join(tmp, "out-missing"), m, key, archiveFromMap(t, missingEntries))
	_, err = Verify(VerifyOptions{Path: missingTar, TrustFile: trustPath})
	expectCode(t, err, CodeFileMissing)

	changedEntries := map[string][]byte{}
	for k, v := range entries {
		changedEntries[k] = v
	}
	changedEntries["SKILL.md"] = append(append([]byte(nil), entries["SKILL.md"]...), []byte("\ntampered\n")...)
	changedTar, _ := resignAndWrite(t, filepath.Join(tmp, "out-file-digest"), m, key, archiveFromMap(t, changedEntries))
	_, err = Verify(VerifyOptions{Path: changedTar, TrustFile: trustPath})
	expectCode(t, err, CodeFileDigestMismatch)

	baseRaw := mapToRawEntries(entries)
	traversalRaw := append(rawEntriesCopy(baseRaw), rawEntry{Header: rawTarHeader("../evil.txt"), Data: []byte("evil")})
	traversalTar, _ := resignAndWrite(t, filepath.Join(tmp, "out-traversal"), m, key, rawTarArchive(t, traversalRaw))
	_, err = Verify(VerifyOptions{Path: traversalTar, TrustFile: trustPath})
	expectCode(t, err, CodeTarPathTraversal)

	absRaw := append(rawEntriesCopy(baseRaw), rawEntry{Header: rawTarHeader("/abs.txt"), Data: []byte("abs")})
	absTar, _ := resignAndWrite(t, filepath.Join(tmp, "out-abs"), m, key, rawTarArchive(t, absRaw))
	_, err = Verify(VerifyOptions{Path: absTar, TrustFile: trustPath})
	expectCode(t, err, CodeTarAbsolutePath)

	dupRaw := append(rawEntriesCopy(baseRaw), rawEntry{Header: rawTarHeader("manifest.json"), Data: []byte("dup")})
	dupTar, _ := resignAndWrite(t, filepath.Join(tmp, "out-dup"), m, key, rawTarArchive(t, dupRaw))
	_, err = Verify(VerifyOptions{Path: dupTar, TrustFile: trustPath})
	expectCode(t, err, CodeTarDuplicateEntry)

	symHeader := rawTarHeader("link")
	symHeader.Typeflag = tar.TypeSymlink
	symHeader.Linkname = "manifest.json"
	symRaw := append(rawEntriesCopy(baseRaw), rawEntry{Header: symHeader})
	symTar, _ := resignAndWrite(t, filepath.Join(tmp, "out-symlink"), m, key, rawTarArchive(t, symRaw))
	_, err = Verify(VerifyOptions{Path: symTar, TrustFile: trustPath})
	expectCode(t, err, CodeTarSymlinkEntry)

	dirHeader := rawTarHeader("somedir")
	dirHeader.Typeflag = tar.TypeDir
	nonRegularRaw := append(rawEntriesCopy(baseRaw), rawEntry{Header: dirHeader})
	nonRegularTar, _ := resignAndWrite(t, filepath.Join(tmp, "out-nonregular"), m, key, rawTarArchive(t, nonRegularRaw))
	_, err = Verify(VerifyOptions{Path: nonRegularTar, TrustFile: trustPath})
	expectCode(t, err, CodeTarNonRegular)

	extractDir := extractToDirectory(t, filepath.Join(tmp, "dir-ok"), entries, filepath.Join(outDir, ManifestFileName))
	dvr := mustVerify(t, VerifyOptions{Path: extractDir, TrustFile: trustPath})
	if dvr.Mode != "directory" || !dvr.OK {
		t.Fatalf("directory verify unexpected: %+v", dvr)
	}
	extraDir := extractToDirectory(t, filepath.Join(tmp, "dir-extra"), entries, filepath.Join(outDir, ManifestFileName))
	if err := os.WriteFile(filepath.Join(extraDir, "extra.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = Verify(VerifyOptions{Path: extraDir, TrustFile: trustPath})
	expectCode(t, err, CodeFileExtra)

	missingDir := extractToDirectory(t, filepath.Join(tmp, "dir-missing"), entries, filepath.Join(outDir, ManifestFileName))
	if err := os.Remove(filepath.Join(missingDir, "procedure.json")); err != nil {
		t.Fatal(err)
	}
	_, err = Verify(VerifyOptions{Path: missingDir, TrustFile: trustPath})
	expectCode(t, err, CodeFileMissing)

	tamperDir := extractToDirectory(t, filepath.Join(tmp, "dir-tamper"), entries, filepath.Join(outDir, ManifestFileName))
	if err := os.WriteFile(filepath.Join(tamperDir, "SKILL.md"), []byte("# changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = Verify(VerifyOptions{Path: tamperDir, TrustFile: trustPath})
	expectCode(t, err, CodeFileDigestMismatch)

	if len(raw) == 0 || m.SkillID == "" {
		t.Fatal("unexpected empty fixture")
	}
}
