package governance

import (
	"sort"
	"strconv"
	"strings"

	"agentos/core/config"
	"agentos/core/store"
)

func (g *Governance) AllowWakeup(key string, perMinute int) bool {
	if perMinute <= 0 {
		return true
	}
	ok, _ := g.AllowWakeupLayers("", "", key, perMinute, 0)
	return ok
}

type quotaCounter struct {
	key   string
	limit int
}

func (g *Governance) WakeupTotalCount(triggerID string) (int, error) {
	triggerID = strings.TrimSpace(triggerID)
	if triggerID == "" {
		return 0, nil
	}
	var cur uint64
	err := g.st.View(func(tx *store.Tx) error {
		cur = store.DecodeBE64(tx.Bucket([]byte(store.BQuota)).Get([]byte("trigger:" + triggerID + ":total")))
		return nil
	})
	if err != nil {
		return 0, err
	}
	return int(cur), nil
}

func (g *Governance) AllowWakeupLayers(deptID, source, triggerID string, perMinute int, maxWakeups int32) (bool, string) {
	if perMinute <= 0 && maxWakeups <= 0 &&
		g.cfg.Quota.Dept.PerMin == 0 && g.cfg.Quota.Dept.PerHour == 0 && g.cfg.Quota.Dept.PerDay == 0 &&
		g.cfg.Quota.Source.PerMin == 0 && g.cfg.Quota.Source.PerHour == 0 && g.cfg.Quota.Source.PerDay == 0 &&
		g.cfg.Quota.Trigger.PerMin == 0 && g.cfg.Quota.Trigger.PerHour == 0 && g.cfg.Quota.Trigger.PerDay == 0 {
		return true, ""
	}
	nowMs := g.now().UnixMilli()
	minute := nowMs / 60_000
	hour := nowMs / 3_600_000
	day := nowMs / 86_400_000
	merged := map[string]int{}
	add := func(key string, limit int) {
		if limit <= 0 || key == "" {
			return
		}
		if cur, ok := merged[key]; !ok || limit < cur {
			merged[key] = limit
		}
	}
	windowKeys := func(layer, id string, q config.WindowQuota, includeLegacyMin bool) {
		if id == "" {
			return
		}
		pm := q.PerMin
		if includeLegacyMin && perMinute > 0 {
			if pm == 0 || perMinute < pm {
				pm = perMinute
			}
		}
		add(layer+":"+id+":min:"+strconv.FormatInt(minute, 10), pm)
		add(layer+":"+id+":hour:"+strconv.FormatInt(hour, 10), q.PerHour)
		add(layer+":"+id+":day:"+strconv.FormatInt(day, 10), q.PerDay)
	}
	if triggerID != "" {
		windowKeys("trigger", triggerID, g.cfg.Quota.Trigger, true)
	} else if perMinute > 0 {
		add("trigger:"+":min:"+strconv.FormatInt(minute, 10), 0)
	}
	if deptID != "" {
		windowKeys("dept", deptID, g.cfg.Quota.Dept, false)
	}
	if source != "" {
		windowKeys("source", source, g.cfg.Quota.Source, false)
	}
	counters := make([]quotaCounter, 0, len(merged))
	for k, lim := range merged {
		counters = append(counters, quotaCounter{key: k, limit: lim})
	}
	sort.Slice(counters, func(i, j int) bool { return counters[i].key < counters[j].key })
	totalKey := "trigger:" + triggerID + ":total"
	allowed := false
	reason := ""
	err := g.st.Update(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BQuota))
		for _, c := range counters {
			cur := store.DecodeBE64(b.Get([]byte(c.key)))
			if cur >= uint64(c.limit) {
				reason = "quota_exceeded"
				return nil
			}
		}
		if maxWakeups > 0 {
			cur := store.DecodeBE64(b.Get([]byte(totalKey)))
			if cur >= uint64(maxWakeups) {
				reason = "max_wakeups_exhausted"
				return nil
			}
		}
		for _, c := range counters {
			cur := store.DecodeBE64(b.Get([]byte(c.key)))
			if err := b.Put([]byte(c.key), quotaBe64(cur+1)); err != nil {
				return err
			}
		}
		if maxWakeups > 0 {
			cur := store.DecodeBE64(b.Get([]byte(totalKey)))
			if err := b.Put([]byte(totalKey), quotaBe64(cur+1)); err != nil {
				return err
			}
		}
		allowed = true
		return nil
	})
	if err != nil {
		return false, "quota_store_error"
	}
	return allowed, reason
}

func quotaBe64(v uint64) []byte {
	b := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		b[i] = byte(v)
		v >>= 8
	}
	return b
}
