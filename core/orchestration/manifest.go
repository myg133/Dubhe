package orchestration

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"strings"

	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func verifySkillDocument(pub ed25519.PublicKey, doc *pb.SkillDocument) error {
	if doc == nil {
		return errors.New("empty skill document")
	}
	if err := sign.VerifySkillDocument(pub, doc); err != nil {
		return err
	}
	if !doc.Found {
		return fmt.Errorf("skill document not found: %s", doc.Error)
	}

	computed := sign.PackageDigest(doc.FileDigests)
	if computed != doc.Digest {
		return fmt.Errorf("skill digest mismatch: computed %s got %s", computed, doc.Digest)
	}
	foundMain := false
	for _, f := range doc.FileDigests {
		if f.Path == "SKILL.md" {
			foundMain = true
			if got := sign.FileSHA256Hex([]byte(doc.Content)); got != f.Sha256 || int64(len([]byte(doc.Content))) != f.Size {
				return errors.New("SKILL.md content does not match file digest")
			}
		}
	}
	if !foundMain {
		return errors.New("skill package missing SKILL.md digest")
	}
	return nil
}

func parseSkillRef(ref string) (tpID, skillID, version, digest string, err error) {
	slash := strings.Index(ref, "/")
	at := strings.LastIndex(ref, "@")
	hash := strings.LastIndex(ref, "#")
	if slash <= 0 || at <= slash || hash <= at {
		return "", "", "", "", fmt.Errorf("invalid skill ref %q (want touchpoint/skill@version#digest)", ref)
	}
	return ref[:slash], ref[slash+1 : at], ref[at+1 : hash], ref[hash+1:], nil
}

func contextCacheKey(m *Manifest) string {
	if m == nil || m.Context == nil {
		return ""
	}
	return m.Context.CacheKey
}

func contextMemoryRefs(m *Manifest) int {
	if m == nil || m.Context == nil {
		return 0
	}
	return len(m.Context.MemoryRefs)
}

func manifestHash(m *Manifest) string {
	c := *m
	c.ManifestHash = ""
	d, _ := sign.DigestValue(&c)
	return d
}

func manifestID(t *TaskState) string {
	if t.Manifest == nil {
		return ""
	}
	return t.Manifest.ManifestID
}

func appendUnique(list []string, v string) []string {
	if v == "" {
		return list
	}
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}
