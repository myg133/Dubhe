package audit

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"agentos/core/store"
)

func TestAuditHashChainAndTamperDetection(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	au := New(st)
	for i := 0; i < 3; i++ {
		if _, err := au.Append(Record{EventType: TypeCommand, TaskID: "task-1", Decision: "dispatched", Detail: "step"}); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	res, err := au.Verify()
	if err != nil {
		t.Fatal(err)
	}
	if !res.Valid || res.Count != 3 {
		t.Fatalf("expected valid chain of 3, got %+v", res)
	}
	recs, err := au.List(10)
	if err != nil || len(recs) != 3 {
		t.Fatalf("list: %v len=%d", err, len(recs))
	}
	if recs[0].PrevHash != genesisHash || recs[1].PrevHash != recs[0].RecordHash || recs[2].PrevHash != recs[1].RecordHash {
		t.Fatalf("hash chain links broken: %+v", recs)
	}

	if err := st.Update(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BAudit))
		var rec Record
		if err := json.Unmarshal(b.Get(be64(2)), &rec); err != nil {
			return err
		}
		rec.Decision = "tampered"
		raw, _ := json.Marshal(&rec)
		return b.Put(be64(2), raw)
	}); err != nil {
		t.Fatal(err)
	}
	res, err = au.Verify()
	if err != nil {
		t.Fatal(err)
	}
	if res.Valid || res.BrokenSeq != 2 {
		t.Fatalf("tamper should be detected at seq 2, got %+v", res)
	}
}
