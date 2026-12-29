package governance

import (
	"encoding/json"
	"sort"
	"strings"

	"agentos/core/store"
)

type takeoverRecord struct {
	Scope  string `json:"scope"`
	Target string `json:"target"`
	Actor  string `json:"actor"`
	Reason string `json:"reason,omitempty"`
	AtMs   int64  `json:"at_ms"`
}

func (g *Governance) TakeoverState() ([]takeoverRecord, error) {
	var out []takeoverRecord
	err := g.st.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BKv)).ForEach(func(k, v []byte) error {
			if !strings.HasPrefix(string(k), "takeover:") {
				return nil
			}
			var r takeoverRecord
			if err := json.Unmarshal(v, &r); err != nil {
				return err
			}
			out = append(out, r)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Scope != out[j].Scope {
			return out[i].Scope < out[j].Scope
		}
		return out[i].Target < out[j].Target
	})
	return out, nil
}

func (g *Governance) TakeoverBlocking(touchpointID, taskID string) (bool, string) {
	recs, err := g.TakeoverState()
	if err != nil {
		return true, "takeover_state_unreadable"
	}
	for _, r := range recs {
		switch r.Scope {
		case "task":
			if taskID != "" && r.Target == taskID {
				return true, "task_takeover: " + r.Target
			}
		case "touchpoint":
			if touchpointID != "" && r.Target == touchpointID {
				return true, "touchpoint_takeover: " + r.Target
			}
		}
	}
	return false, ""
}
