package bridge

import (
	"encoding/json"
	"sort"
	"strings"

	"agentos/shared/sign"
)

func (b *Bridge) Catalog() Catalog {
	allowed := map[string]bool{}
	list := make([]string, 0, len(b.bc.DelegateAllowedSkills))
	for _, s := range b.bc.DelegateAllowedSkills {
		s = strings.TrimSpace(s)
		if s != "" && !allowed[s] {
			allowed[s] = true
			list = append(list, s)
		}
	}
	sort.Strings(list)
	skills := []CatalogSkill{}
	seen := map[string]bool{}
	if b.reg != nil {
		infos := b.reg.All()
		sort.SliceStable(infos, func(i, j int) bool {
			if infos[i] == nil || infos[j] == nil {
				return infos[j] == nil
			}
			return infos[i].TouchpointID < infos[j].TouchpointID
		})
		for _, info := range infos {
			if info == nil || info.Quarantined || !info.Connected {
				continue
			}
			for _, sk := range info.Skills {
				if sk == nil || !allowed[sk.SkillId] {
					continue
				}
				key := sk.SkillId + "@" + sk.Version
				if seen[key] {
					continue
				}
				seen[key] = true
				skills = append(skills, CatalogSkill{
					SkillID: sk.SkillId, Version: sk.Version, Purpose: sk.Purpose,
					System: sk.System, Sensitivity: sk.Sensitivity,
				})
			}
		}
	}
	sort.SliceStable(skills, func(i, j int) bool {
		if skills[i].SkillID != skills[j].SkillID {
			return skills[i].SkillID < skills[j].SkillID
		}
		return skills[i].Version < skills[j].Version
	})
	c := Catalog{
		CoreID: b.cfg.CoreID, BridgeID: b.bc.BridgeID, GeneratedAtMs: b.nowMs(),
		DelegateAllowedSkills: list, Skills: skills,
	}
	cp := c
	cp.GeneratedAtMs = 0
	raw, _ := json.Marshal(cp)
	if d, err := sign.DigestJSON(raw); err == nil {
		c.CatalogVersion = d
	} else {
		c.CatalogVersion = sign.DigestBytes(raw)
	}
	return c
}

func (b *Bridge) persistCatalog(peerID string, c *Catalog) {
	raw, ok := b.kvGet("bridge:catalog")
	m := map[string]Catalog{}
	if ok {
		_ = json.Unmarshal([]byte(raw), &m)
	}
	if m == nil {
		m = map[string]Catalog{}
	}
	m[peerID] = *c
	_ = b.kvPutJSON("bridge:catalog", m)
}

type CatalogSkill struct {
	SkillID     string `json:"skill_id"`
	Version     string `json:"version"`
	Purpose     string `json:"purpose,omitempty"`
	System      string `json:"system,omitempty"`
	Sensitivity string `json:"sensitivity,omitempty"`
}

type Catalog struct {
	CoreID                string         `json:"core_id"`
	BridgeID              string         `json:"bridge_id"`
	GeneratedAtMs         int64          `json:"generated_at_ms"`
	CatalogVersion        string         `json:"catalog_version"`
	DelegateAllowedSkills []string       `json:"delegate_allowed_skills"`
	Skills                []CatalogSkill `json:"skills"`
}
