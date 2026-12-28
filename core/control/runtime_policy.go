package control

import (
	"encoding/json"
	"strings"

	"agentos/core/config"
	"agentos/core/orchestration"
)

func (s *Server) loadTriggerPoliciesLocked() map[string]config.TriggerConfig {
	out := map[string]config.TriggerConfig{}
	if s.d.State == nil {
		return out
	}
	raw, ok, err := s.d.State.GetKVValue(orchestration.KVTriggerPolicies)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return out
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return map[string]config.TriggerConfig{}
	}
	if out == nil {
		out = map[string]config.TriggerConfig{}
	}
	return out
}

func (s *Server) persistTriggerPolicy(tr config.TriggerConfig) error {
	if s.d.State == nil {
		return nil
	}
	s.runtimePolicyMu.Lock()
	defer s.runtimePolicyMu.Unlock()
	items := s.loadTriggerPoliciesLocked()
	items[tr.TriggerID] = tr
	raw, err := json.Marshal(items)
	if err != nil {
		return err
	}
	return s.d.State.PutKVValue(orchestration.KVTriggerPolicies, string(raw))
}

func (s *Server) loadBudgetPoliciesLocked() map[string]config.RuntimeBudgetPolicy {
	out := map[string]config.RuntimeBudgetPolicy{}
	if s.d.State == nil {
		return out
	}
	raw, ok, err := s.d.State.GetKVValue(orchestration.KVBudgetPolicies)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return out
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return map[string]config.RuntimeBudgetPolicy{}
	}
	if out == nil {
		out = map[string]config.RuntimeBudgetPolicy{}
	}
	return out
}

func (s *Server) persistBudgetPolicy(rec config.RuntimeBudgetPolicy) error {
	if s.d.State == nil {
		return nil
	}
	s.runtimePolicyMu.Lock()
	defer s.runtimePolicyMu.Unlock()
	items := s.loadBudgetPoliciesLocked()
	items[strings.TrimSpace(rec.TouchpointID)] = rec
	raw, err := json.Marshal(items)
	if err != nil {
		return err
	}
	return s.d.State.PutKVValue(orchestration.KVBudgetPolicies, string(raw))
}
