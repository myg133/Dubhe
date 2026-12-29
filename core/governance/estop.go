package governance

import (
	"encoding/json"
	"fmt"

	"agentos/core/audit"
	"agentos/core/store"
	"agentos/shared/obs"
)

type EstopRecord struct {
	Scope       string `json:"scope"`
	Target      string `json:"target,omitempty"`
	Actor       string `json:"actor"`
	Reason      string `json:"reason"`
	EngagedAtMs int64  `json:"engaged_at_ms"`
}

func estopKey(scope, target string) string {
	switch scope {
	case "global":
		return "global"
	case "touchpoint", "task":
		return scope + ":" + target
	default:
		return scope + ":" + target
	}
}

func (g *Governance) EngageEstop(scope, target, actor, reason string) error {
	if scope != "global" && scope != "dept" && scope != "touchpoint" && scope != "task" {
		return fmt.Errorf("invalid estop scope %q", scope)
	}
	if scope != "global" && target == "" {
		return fmt.Errorf("estop scope %s requires target", scope)
	}
	_, err := g.audit.Append(audit.Record{
		EventType:   audit.TypeEstop,
		RequesterID: actor,
		Principal:   &audit.Principal{UserID: actor, AgentID: "star-core"},
		Decision:    "engaged",
		Detail:      fmt.Sprintf("scope=%s target=%s reason=%s", scope, target, reason),
	})
	if err != nil {
		return err
	}
	rec := EstopRecord{Scope: scope, Target: target, Actor: actor, Reason: reason, EngagedAtMs: g.now().UnixMilli()}
	err = g.st.Update(func(tx *store.Tx) error {
		return store.PutJSON(tx.Bucket([]byte(store.BEstop)), estopKey(scope, target), rec)
	})
	if err == nil {
		obs.Default().Counter("agentos.estop.events", map[string]string{"action": "engaged", "scope": scope}, 1)
		obs.Default().Log("info", "core.governance", "estop_engaged", map[string]any{"scope": scope, "actor": actor})
	}
	return err
}

func (g *Governance) ReleaseEstop(scope, target, actor string) error {
	key := estopKey(scope, target)
	err := g.st.View(func(tx *store.Tx) error {
		if tx.Bucket([]byte(store.BEstop)).Get([]byte(key)) == nil {
			return fmt.Errorf("estop %s not engaged", key)
		}
		return nil
	})
	if err != nil {
		return err
	}
	_, err = g.audit.Append(audit.Record{
		EventType:   audit.TypeEstop,
		RequesterID: actor,
		Principal:   &audit.Principal{UserID: actor, AgentID: "star-core"},
		Decision:    "released",
		Detail:      fmt.Sprintf("scope=%s target=%s", scope, target),
	})
	if err != nil {
		return err
	}
	obs.Default().Counter("agentos.estop.events", map[string]string{"action": "released", "scope": scope}, 1)
	return g.st.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BEstop)).Delete([]byte(key))
	})
}

func (g *Governance) EstopState() ([]EstopRecord, error) {
	var out []EstopRecord
	err := g.st.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BEstop)).ForEach(func(k, v []byte) error {
			var r EstopRecord
			if err := json.Unmarshal(v, &r); err != nil {
				return err
			}
			out = append(out, r)
			return nil
		})
	})
	return out, err
}

func (g *Governance) EstopBlocking(touchpointID, taskID string) (bool, string) {
	recs, err := g.EstopState()
	if err != nil {

		return true, "estop_state_unreadable"
	}
	for _, r := range recs {
		switch r.Scope {
		case "global":
			return true, "global_estop: " + r.Reason
		case "touchpoint":
			if touchpointID != "" && r.Target == touchpointID {
				return true, "touchpoint_estop: " + r.Target
			}
		case "task":
			if taskID != "" && r.Target == taskID {
				return true, "task_estop: " + r.Target
			}
		}
	}
	return false, ""
}

func (g *Governance) EstopBlockingDept(deptID string) (bool, string) {
	recs, err := g.EstopState()
	if err != nil {
		return true, "estop_state_unreadable"
	}
	for _, r := range recs {
		if r.Scope == "dept" && deptID != "" && r.Target == deptID {
			return true, "dept_estop: " + r.Target
		}
	}
	return false, ""
}
