package tests

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"agentos/core/audit"
	"agentos/core/retention"
	"agentos/core/store"
)

func TestCallbackRetentionCleanup(t *testing.T) {
	cfg := baseCoreConfig(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	au := audit.New(st)
	nowMs := time.Now().UnixMilli()
	day := int64(86400000)
	expiredInbox := []byte(`{"expires_at_ms":` + strInt64(nowMs-1000) + `,"state":"delivered"}`)
	futureInbox := []byte(`{"expires_at_ms":` + strInt64(nowMs+100000) + `,"state":"queued"}`)
	expiredChall := []byte(`{"expires_at_ms":` + strInt64(nowMs-1000) + `,"state":"verified"}`)
	futureChall := []byte(`{"expires_at_ms":` + strInt64(nowMs+100000) + `,"state":"pending"}`)
	revokedOld := []byte(`{"state":"revoked","updated_at_ms":` + strInt64(nowMs-8*day) + `}`)
	revokedRecent := []byte(`{"state":"revoked","updated_at_ms":` + strInt64(nowMs-day) + `}`)
	activeOld := []byte(`{"state":"active","updated_at_ms":` + strInt64(nowMs-30*day) + `}`)
	if err := st.Update(func(tx *store.Tx) error {
		inbox := tx.Bucket([]byte(store.BCallbackInbox))
		if err := inbox.Put([]byte("cb-1\x00\x00\x00\x00\x00\x00\x00\x00\x00\x01"), expiredInbox); err != nil {
			return err
		}
		if err := inbox.Put([]byte("cb-1\x00\x00\x00\x00\x00\x00\x00\x00\x00\x02"), futureInbox); err != nil {
			return err
		}
		ch := tx.Bucket([]byte(store.BCallbackChalls))
		if err := ch.Put([]byte("chl-old"), expiredChall); err != nil {
			return err
		}
		if err := ch.Put([]byte("chl-new"), futureChall); err != nil {
			return err
		}
		subs := tx.Bucket([]byte(store.BCallbackSubs))
		if err := subs.Put([]byte("cb-revoked-old"), revokedOld); err != nil {
			return err
		}
		if err := subs.Put([]byte("cb-revoked-recent"), revokedRecent); err != nil {
			return err
		}
		return subs.Put([]byte("cb-active-old"), activeOld)
	}); err != nil {
		t.Fatal(err)
	}
	stats, err := retention.Cleanup(cfg, st, au, nowMs)
	if err != nil {
		t.Fatalf("retention cleanup: %v", err)
	}
	if stats.CallbackInboxDel != 1 || stats.CallbackChallsDel != 1 || stats.CallbackSubsDel != 1 {
		t.Fatalf("callback cleanup stats unexpected: %+v", stats)
	}
	remaining := map[string]int{}
	if err := st.View(func(tx *store.Tx) error {
		for name, bucket := range map[string]string{"inbox": store.BCallbackInbox, "challs": store.BCallbackChalls, "subs": store.BCallbackSubs} {
			n := 0
			_ = tx.Bucket([]byte(bucket)).ForEach(func(k, v []byte) error {
				n++
				return nil
			})
			remaining[name] = n
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if remaining["inbox"] != 1 || remaining["challs"] != 1 || remaining["subs"] != 2 {
		t.Fatalf("remaining callback records unexpected: %v", remaining)
	}
	recs, _ := au.List(0)
	foundRetention := false
	for _, r := range recs {
		if r.EventType == audit.TypeAdmin && r.Decision == "retention_cleanup" && strings.Contains(r.Detail, "callback_inbox_deleted") {
			foundRetention = true
		}
	}
	if !foundRetention {
		t.Fatal("retention cleanup audit missing")
	}
	verify, verr := au.Verify()
	if verr != nil || !verify.Valid {
		t.Fatalf("audit chain invalid after retention: %+v err=%v", verify, verr)
	}
}

func strInt64(v int64) string {
	return strconv.FormatInt(v, 10)
}
