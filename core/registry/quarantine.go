package registry

import (
	"sync"

	pb "agentos/var/gen/proto/touchpoint/v1"
)

type QuarantineState struct {
	TouchpointID    string `json:"touchpoint_id"`
	Serial          string `json:"serial,omitempty"`
	Reason          string `json:"reason,omitempty"`
	Actor           string `json:"actor,omitempty"`
	AtMs            int64  `json:"at_ms"`
	Builtin         bool   `json:"builtin,omitempty"`
	Kind            string `json:"kind,omitempty"`
	ManifestVersion string `json:"manifest_version,omitempty"`
}

type quarantineRegistry struct {
	mu   sync.RWMutex
	data map[string]QuarantineState
}

func (r *Registry) quarantine() *quarantineRegistry {
	if r.quarantines == nil {
		r.quarantines = &quarantineRegistry{data: map[string]QuarantineState{}}
	}
	return r.quarantines
}

func (r *Registry) SetQuarantine(st QuarantineState) {
	if r == nil || st.TouchpointID == "" {
		return
	}
	q := r.quarantine()
	q.mu.Lock()
	q.data[st.TouchpointID] = st
	if r.backend != nil {
		if info, ok, err := r.backend.get(st.TouchpointID); err == nil && ok && info != nil {
			info.Connected = false
			info.Quarantined = true
			info.QuarantineReason = st.Reason
			info.QuarantinedAtMs = st.AtMs
			_ = r.backend.register(info)
		}
	}
	q.mu.Unlock()
}

func (r *Registry) ClearQuarantine(tpID string) {
	if r == nil || tpID == "" {
		return
	}
	q := r.quarantine()
	q.mu.Lock()
	delete(q.data, tpID)
	q.mu.Unlock()
	if r.backend != nil {
		if info, ok, err := r.backend.get(tpID); err == nil && ok && info != nil {
			info.Quarantined = false
			info.QuarantineReason = ""
			info.QuarantinedAtMs = 0
			_ = r.backend.register(info)
		}
	}
}

func (r *Registry) Quarantine(tpID string) (QuarantineState, bool) {
	if r == nil || tpID == "" || r.quarantines == nil {
		return QuarantineState{}, false
	}
	q := r.quarantine()
	q.mu.RLock()
	defer q.mu.RUnlock()
	st, ok := q.data[tpID]
	return st, ok
}

func (r *Registry) IsQuarantined(tpID string) bool {
	_, ok := r.Quarantine(tpID)
	return ok
}

func (r *Registry) overlayQuarantine(info *TouchpointInfo) *TouchpointInfo {
	if info == nil {
		return nil
	}
	if st, ok := r.Quarantine(info.TouchpointID); ok {
		info.Connected = false
		info.Quarantined = true
		info.QuarantineReason = st.Reason
		info.QuarantinedAtMs = st.AtMs
	}
	return info
}

func (r *Registry) quarantinedInfo(tpID string) *TouchpointInfo {
	st, ok := r.Quarantine(tpID)
	if !ok {
		return nil
	}
	kind := st.Kind
	if kind == "" {
		kind = kindOfBuiltin(st.Builtin)
	}
	return &TouchpointInfo{
		TouchpointID: tpID, Builtin: st.Builtin, Kind: kind,
		Connected: false, Quarantined: true, QuarantineReason: st.Reason,
		QuarantinedAtMs: st.AtMs, ManifestVersion: st.ManifestVersion,
		Tools: map[string]*pb.ToolContract{}, Warnings: []string{},
	}
}

func (r *Registry) quarantinedInfos(existing map[string]bool) []*TouchpointInfo {
	if r == nil || r.quarantines == nil {
		return nil
	}
	q := r.quarantine()
	q.mu.RLock()
	defer q.mu.RUnlock()
	out := make([]*TouchpointInfo, 0)
	for id, st := range q.data {
		if existing[id] {
			continue
		}
		_ = st
		if qi := r.quarantinedInfo(id); qi != nil {
			out = append(out, qi)
		}
	}
	return out
}

func kindOfBuiltin(builtin bool) string {
	if builtin {
		return "self"
	}
	return "external"
}
