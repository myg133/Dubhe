package bridge

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"sort"
	"strings"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	"agentos/core/store"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

const (
	KeyRotationStatusPending   = "pending_approval"
	KeyRotationStatusCompleted = "completed"
	KeyRotationStatusRejected  = "rejected"
)

type keyRotationApproval struct {
	Subject     string `json:"subject"`
	Decision    string `json:"decision"`
	DecidedAtMs int64  `json:"decided_at_ms"`
	Comment     string `json:"comment,omitempty"`
}

type keyRotationRecord struct {
	RotationID     string                `json:"rotation_id"`
	RequestedBy    string                `json:"requested_by"`
	RequestedAtMs  int64                 `json:"requested_at_ms"`
	Reason         string                `json:"reason"`
	Status         string                `json:"status"`
	Approvals      []keyRotationApproval `json:"approvals,omitempty"`
	OldFingerprint string                `json:"old_fingerprint,omitempty"`
	NewFingerprint string                `json:"new_fingerprint,omitempty"`
	DecidedBy      string                `json:"decided_by,omitempty"`
	DecidedAtMs    int64                 `json:"decided_at_ms,omitempty"`
	CompletedAtMs  int64                 `json:"completed_at_ms,omitempty"`
	Comment        string                `json:"comment,omitempty"`
}

func keyRotationKey(id string) string {
	return "bridge:key_rotation:" + id
}

func (b *Bridge) keyRotationView(rec keyRotationRecord) map[string]any {
	approvals := make([]map[string]any, 0, len(rec.Approvals))
	for _, a := range rec.Approvals {
		approvals = append(approvals, map[string]any{
			"subject": a.Subject, "decision": a.Decision, "decided_at_ms": a.DecidedAtMs, "comment": a.Comment,
		})
	}
	return map[string]any{
		"rotation_id": rec.RotationID, "requested_by": rec.RequestedBy, "requested_at_ms": rec.RequestedAtMs,
		"reason": rec.Reason, "status": rec.Status, "approvals": approvals,
		"old_fingerprint": rec.OldFingerprint, "new_fingerprint": rec.NewFingerprint,
		"decided_by": rec.DecidedBy, "decided_at_ms": rec.DecidedAtMs,
		"completed_at_ms": rec.CompletedAtMs, "comment": rec.Comment,
	}
}

func (b *Bridge) listKeyRotationsLocked() []keyRotationRecord {
	out := []keyRotationRecord{}
	for _, raw := range b.kvList("bridge:key_rotation:") {
		var rec keyRotationRecord
		if json.Unmarshal([]byte(raw), &rec) == nil && rec.RotationID != "" {
			out = append(out, rec)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].RequestedAtMs != out[j].RequestedAtMs {
			return out[i].RequestedAtMs > out[j].RequestedAtMs
		}
		return out[i].RotationID > out[j].RotationID
	})
	return out
}

func (b *Bridge) loadKeyRotationLocked(rotationID string) (keyRotationRecord, error) {
	raw, ok := b.kvGet(keyRotationKey(rotationID))
	if !ok || strings.TrimSpace(raw) == "" {
		return keyRotationRecord{}, adminErr(http.StatusNotFound, "not_found", "key rotation request not found: "+rotationID)
	}
	var rec keyRotationRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil || rec.RotationID == "" {
		return keyRotationRecord{}, adminErr(http.StatusInternalServerError, "internal", "key rotation record unreadable")
	}
	return rec, nil
}

func (b *Bridge) KeyRotationOverview() map[string]any {
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	all := b.listKeyRotationsLocked()
	history := make([]map[string]any, 0, len(all))
	var pending any
	for _, rec := range all {
		view := b.keyRotationView(rec)
		history = append(history, view)
		if rec.Status == KeyRotationStatusPending && pending == nil {
			pending = view
		}
	}
	if len(history) > 20 {
		history = history[:20]
	}
	return map[string]any{
		"pending": pending, "history": history,
		"current_fingerprint": KeyFingerprint(b.PublicKey()),
	}
}

func (b *Bridge) RequestKeyRotation(actor, reason string) (map[string]any, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "admin"
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "key rotation requires a non-empty reason")
	}
	if len(reason) > 512 {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "reason is too long")
	}
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	for _, rec := range b.listKeyRotationsLocked() {
		if rec.Status == KeyRotationStatusPending {
			return nil, adminErr(http.StatusConflict, "conflict", "a key rotation request is already pending approval")
		}
	}
	nowMs := b.nowMs()
	rec := keyRotationRecord{
		RotationID:  "kr-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12],
		RequestedBy: actor, RequestedAtMs: nowMs, Reason: reason, Status: KeyRotationStatusPending,
		OldFingerprint: KeyFingerprint(b.PublicKey()),
	}
	if err := b.kvPutJSON(keyRotationKey(rec.RotationID), rec); err != nil {
		return nil, adminErr(http.StatusInternalServerError, "internal", "persist key rotation request: "+err.Error())
	}
	b.auditAdmin(actor, "bridge_identity_key_rotation_requested", map[string]string{
		"rotation_id": rec.RotationID, "requested_by": actor, "reason": truncate(reason, 160),
		"old_fingerprint": rec.OldFingerprint, "status": rec.Status,
	})
	return b.keyRotationView(rec), nil
}

func writeKeyFileAtomic(path string, data []byte, mode os.FileMode) error {
	tmp := path + ".new"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func saveRotatedKeyFile(path string, kp *sign.KeyPair) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("bridge key_file is required")
	}
	if raw, err := os.ReadFile(path); err == nil {
		if werr := writeKeyFileAtomic(path+".prev", raw, 0o600); werr != nil {
			return werr
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	tmp := path + ".new"
	if err := kp.Save(tmp); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func restoreRotatedKeyFiles(path string, oldKey, oldPrev []byte, hadKey, hadPrev bool) error {
	var firstErr error
	if hadPrev {
		if err := writeKeyFileAtomic(path+".prev", oldPrev, 0o600); err != nil {
			firstErr = err
		}
	} else if err := os.Remove(path + ".prev"); err != nil && !os.IsNotExist(err) {
		firstErr = err
	}
	if hadKey {
		if err := writeKeyFileAtomic(path, oldKey, 0o600); err != nil && firstErr == nil {
			firstErr = err
		}
	} else if err := os.Remove(path); err != nil && !os.IsNotExist(err) && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

func (b *Bridge) resignManifestForRotation(kp *sign.KeyPair) (*pb.CapabilityManifest, error) {
	b.mu.Lock()
	cur := b.manifest
	b.mu.Unlock()
	if cur == nil {
		return nil, errors.New("bridge manifest unavailable")
	}
	cp := proto.Clone(cur).(*pb.CapabilityManifest)
	if err := sign.PrepareManifest(kp, cp); err != nil {
		return nil, err
	}
	return cp, nil
}

func (b *Bridge) snapshotLocalCardPointersLocked() map[string]capabilityCardPointer {
	out := map[string]capabilityCardPointer{}
	b.mu.Lock()
	ids := make([]string, 0, len(b.peers))
	for id := range b.peers {
		ids = append(ids, id)
	}
	b.mu.Unlock()
	for _, id := range ids {
		raw, ok := b.kvGet(cardCurrentKey(id))
		if !ok {
			continue
		}
		var cur capabilityCardPointer
		if json.Unmarshal([]byte(raw), &cur) == nil && cur.Version > 0 {
			out[id] = cur
		}
	}
	return out
}

func (b *Bridge) restoreLocalCardPointersLocked(snapshot map[string]capabilityCardPointer) {
	for id, cur := range snapshot {
		_ = b.kvPutJSON(cardCurrentKey(id), cur)
	}
}

func (b *Bridge) invalidateLocalCardPointersLocked() {
	for id, cur := range b.snapshotLocalCardPointersLocked() {
		cur.ExpiresAtMs = 0
		_ = b.kvPutJSON(cardCurrentKey(id), cur)
	}
}

func normalizeKeyRotationDecision(decision, comment string) (string, string, error) {
	decision = strings.ToLower(strings.TrimSpace(decision))
	switch decision {
	case "approve", "approved":
		decision = "approved"
	case "reject", "rejected":
		decision = "rejected"
	default:
		return "", "", adminErr(http.StatusBadRequest, "bad_request", "decision must be approved or rejected")
	}
	comment = strings.TrimSpace(comment)
	if decision == "rejected" && comment == "" {
		return "", "", adminErr(http.StatusBadRequest, "bad_request", "rejection requires a non-empty comment")
	}
	return decision, comment, nil
}

func (b *Bridge) rejectKeyRotationLocked(rec keyRotationRecord, actor, comment string) (map[string]any, error) {
	rec.Status = KeyRotationStatusRejected
	if perr := b.kvPutJSON(keyRotationKey(rec.RotationID), rec); perr != nil {
		return nil, adminErr(http.StatusInternalServerError, "internal", "persist key rotation decision: "+perr.Error())
	}
	b.auditAdmin(actor, "bridge_identity_key_rotation_rejected", map[string]string{
		"rotation_id": rec.RotationID, "requested_by": rec.RequestedBy, "approved_by": actor,
		"reason": truncate(comment, 160), "status": rec.Status,
	})
	return b.keyRotationView(rec), nil
}

type keyRotationRollback struct {
	path        string
	oldKP       *sign.KeyPair
	oldManifest *pb.CapabilityManifest
	oldKeyRaw   []byte
	oldPrevRaw  []byte
	hadKey      bool
	hadPrev     bool
	pointers    map[string]capabilityCardPointer
	gwRotated   bool
}

func (b *Bridge) restoreKeyRotationLocked(rb keyRotationRollback) error {
	var firstErr error
	if err := restoreRotatedKeyFiles(rb.path, rb.oldKeyRaw, rb.oldPrevRaw, rb.hadKey, rb.hadPrev); err != nil {
		firstErr = err
	}
	b.setKeyPair(rb.oldKP)
	b.mu.Lock()
	b.manifest = rb.oldManifest
	b.mu.Unlock()
	if rb.gwRotated {
		if err := b.gw.RotateBuiltinKey(b.bc.TouchpointID, rb.oldKP.Public, rb.oldManifest); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	b.restoreLocalCardPointersLocked(rb.pointers)
	return firstErr
}

func (b *Bridge) persistKeyRotationCompletionLocked(rec keyRotationRecord, actor, oldFingerprint string) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	approved := b.adminAuditRecord(actor, "bridge_identity_key_rotation_approved", map[string]string{
		"rotation_id": rec.RotationID, "requested_by": rec.RequestedBy, "approved_by": actor,
		"old_fingerprint": oldFingerprint, "new_fingerprint": rec.NewFingerprint, "status": rec.Status,
	})
	rotated := b.adminAuditRecord(actor, "bridge_identity_key_rotated", map[string]string{
		"rotation_id": rec.RotationID, "old_fingerprint": oldFingerprint, "new_fingerprint": rec.NewFingerprint,
		"reason": truncate(rec.Reason, 160),
	})
	return b.st.Update(func(tx *store.Tx) error {
		bk := tx.Bucket([]byte(store.BKv))
		if bk == nil {
			return errors.New("bridge: kv bucket missing")
		}
		if err := bk.Put([]byte(keyRotationKey(rec.RotationID)), raw); err != nil {
			return err
		}
		if _, err := b.au.AppendTx(tx, approved); err != nil {
			return err
		}
		if _, err := b.au.AppendTx(tx, rotated); err != nil {
			return err
		}
		return nil
	})
}

func (b *Bridge) prepareKeyRotationRollbackLocked() (keyRotationRollback, error) {
	path := strings.TrimSpace(b.bc.KeyFile)
	if path == "" {
		return keyRotationRollback{}, errors.New("bridge key_file is required")
	}
	rb := keyRotationRollback{path: path, oldKP: b.keyPair()}
	b.mu.Lock()
	rb.oldManifest = b.manifest
	b.mu.Unlock()
	oldKey, kerr := os.ReadFile(path)
	if kerr == nil {
		rb.hadKey = true
		rb.oldKeyRaw = oldKey
	} else if !os.IsNotExist(kerr) {
		return keyRotationRollback{}, kerr
	}
	oldPrev, perr := os.ReadFile(path + ".prev")
	if perr == nil {
		rb.hadPrev = true
		rb.oldPrevRaw = oldPrev
	} else if !os.IsNotExist(perr) {
		return keyRotationRollback{}, perr
	}
	return rb, nil
}

func (b *Bridge) failKeyRotationLocked(rb keyRotationRollback, msg string) (map[string]any, error) {
	if rerr := b.restoreKeyRotationLocked(rb); rerr != nil {
		return nil, adminErr(http.StatusInternalServerError, "internal", msg+" (rollback failed: "+rerr.Error()+")")
	}
	return nil, adminErr(http.StatusInternalServerError, "internal", msg)
}

func (b *Bridge) completeKeyRotationLocked(rec keyRotationRecord, actor string) (map[string]any, error) {
	if b.gw == nil || !b.gw.BuiltinAvailable(b.bc.TouchpointID) {
		return nil, adminErr(http.StatusConflict, "conflict", "bridge builtin touchpoint unavailable for key rotation")
	}
	newKP, gerr := sign.GenerateKeyPair()
	if gerr != nil {
		return nil, adminErr(http.StatusInternalServerError, "internal", "generate bridge key: "+gerr.Error())
	}
	newManifest, merr := b.resignManifestForRotation(newKP)
	if merr != nil {
		return nil, adminErr(http.StatusInternalServerError, "internal", "sign bridge manifest: "+merr.Error())
	}
	rb, rerr := b.prepareKeyRotationRollbackLocked()
	if rerr != nil {
		return nil, adminErr(http.StatusInternalServerError, "internal", "snapshot bridge key state: "+rerr.Error())
	}
	if serr := saveRotatedKeyFile(rb.path, newKP); serr != nil {
		return nil, adminErr(http.StatusInternalServerError, "internal", "persist bridge key: "+serr.Error())
	}
	rb.pointers = b.snapshotLocalCardPointersLocked()
	oldFingerprint := KeyFingerprint(rb.oldKP.Public)
	b.setKeyPair(newKP)
	b.mu.Lock()
	b.manifest = newManifest
	b.mu.Unlock()
	if syncErr := b.gw.RotateBuiltinKey(b.bc.TouchpointID, newKP.Public, newManifest); syncErr != nil {
		return b.failKeyRotationLocked(rb, "sync bridge builtin key: "+syncErr.Error())
	}
	rb.gwRotated = true
	b.invalidateLocalCardPointersLocked()
	rec.NewFingerprint = KeyFingerprint(newKP.Public)
	rec.Status = KeyRotationStatusCompleted
	rec.CompletedAtMs = b.nowMs()
	if perr := b.persistKeyRotationCompletionLocked(rec, actor, oldFingerprint); perr != nil {
		return b.failKeyRotationLocked(rb, "persist key rotation completion: "+perr.Error())
	}
	return b.keyRotationView(rec), nil
}

func (b *Bridge) DecideKeyRotation(actor, rotationID, decision, comment string) (map[string]any, error) {
	actor = strings.TrimSpace(actor)
	rotationID = strings.TrimSpace(rotationID)
	if actor == "" {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "approver subject is required")
	}
	decision, comment, derr := normalizeKeyRotationDecision(decision, comment)
	if derr != nil {
		return nil, derr
	}
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	rec, err := b.loadKeyRotationLocked(rotationID)
	if err != nil {
		return nil, err
	}
	if rec.Status != KeyRotationStatusPending {
		return nil, adminErr(http.StatusConflict, "conflict", "key rotation request is not pending approval (status="+rec.Status+")")
	}
	if actor == rec.RequestedBy {
		return nil, adminErr(http.StatusForbidden, "self_approval_forbidden", "applicant cannot approve their own key rotation request")
	}
	nowMs := b.nowMs()
	rec.Approvals = append(append([]keyRotationApproval(nil), rec.Approvals...), keyRotationApproval{
		Subject: actor, Decision: decision, DecidedAtMs: nowMs, Comment: comment,
	})
	rec.DecidedBy = actor
	rec.DecidedAtMs = nowMs
	rec.Comment = comment
	if decision == "rejected" {
		return b.rejectKeyRotationLocked(rec, actor, comment)
	}
	return b.completeKeyRotationLocked(rec, actor)
}
