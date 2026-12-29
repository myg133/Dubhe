package retention

import (
	"encoding/json"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/memory"
	"agentos/core/store"
	"agentos/shared/obs"
)

func cleanupAux(cfg *config.Config, st *store.Store, au *audit.Logger, nowMs int64, dryRun bool, stats *Stats) error {
	if memStats, merr := memory.CleanupWithOptions(cfg, st, au, nowMs, dryRun); merr == nil {
		stats.MemoriesArchived = memStats.EpisodicDeleted + memStats.SemanticArchived
	}
	cbStats, cbErr := cleanupCallbacks(st, nowMs, dryRun)
	if cbErr != nil {
		return cbErr
	}
	stats.CallbackInboxDel = cbStats.InboxDeleted
	stats.CallbackSubsDel = cbStats.SubsDeleted
	stats.CallbackChallsDel = cbStats.ChallengesDeleted
	return nil
}

type callbackCleanupStats struct {
	InboxDeleted      int
	SubsDeleted       int
	ChallengesDeleted int
}

type callbackExpiryRecord struct {
	ExpiresAtMs int64  `json:"expires_at_ms"`
	State       string `json:"state"`
	UpdatedAtMs int64  `json:"updated_at_ms"`
}

func callbackExpiredAt(v []byte, nowMs int64) bool {
	var rec callbackExpiryRecord
	if json.Unmarshal(v, &rec) != nil {
		return false
	}
	return rec.ExpiresAtMs > 0 && rec.ExpiresAtMs <= nowMs
}

func callbackTerminalBefore(v []byte, retainCutMs int64) bool {
	var rec callbackExpiryRecord
	if json.Unmarshal(v, &rec) != nil {
		return false
	}
	switch rec.State {
	case "revoked", "expired", "rejected":
	default:
		return false
	}
	return rec.UpdatedAtMs > 0 && rec.UpdatedAtMs <= retainCutMs
}

func deleteMatching(b *store.Bucket, dryRun bool, match func([]byte) bool) int {
	if b == nil {
		return 0
	}
	var del [][]byte
	_ = b.ForEach(func(k, v []byte) error {
		if match(v) {
			del = append(del, append([]byte(nil), k...))
		}
		return nil
	})
	if dryRun {
		return len(del)
	}
	n := 0
	for _, k := range del {
		if err := b.Delete(k); err == nil {
			n++
		}
	}
	return n
}

func cleanupCallbacks(st *store.Store, nowMs int64, dryRun bool) (callbackCleanupStats, error) {
	var out callbackCleanupStats
	if st == nil {
		return out, nil
	}
	retainCut := nowMs - 7*dayMs
	err := st.Update(func(tx *store.Tx) error {
		out.InboxDeleted = deleteMatching(tx.Bucket([]byte(store.BCallbackInbox)), dryRun, func(v []byte) bool {
			return callbackExpiredAt(v, nowMs)
		})
		out.ChallengesDeleted = deleteMatching(tx.Bucket([]byte(store.BCallbackChalls)), dryRun, func(v []byte) bool {
			return callbackExpiredAt(v, nowMs)
		})
		out.SubsDeleted = deleteMatching(tx.Bucket([]byte(store.BCallbackSubs)), dryRun, func(v []byte) bool {
			return callbackTerminalBefore(v, retainCut)
		})
		return nil
	})
	if err != nil {
		return out, err
	}
	if !dryRun {
		obs.Default().GaugeAdd("agentos.callback.cleaned", map[string]string{"bucket": "inbox"}, float64(out.InboxDeleted))
		obs.Default().GaugeAdd("agentos.callback.cleaned", map[string]string{"bucket": "subs"}, float64(out.SubsDeleted))
		obs.Default().GaugeAdd("agentos.callback.cleaned", map[string]string{"bucket": "challenges"}, float64(out.ChallengesDeleted))
	}
	return out, nil
}
