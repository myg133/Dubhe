package inference

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	GuardVersion       = "r08.v1"
	GuardWrapper       = "inline-tag"
	UntrustedPrefix    = "[AGENTOS-UNTRUSTED"
	UntrustedSuffix    = "[/AGENTOS-UNTRUSTED]"
	MaxUntrustedBytes  = 262144
	UntrustedSourceMax = 200
)

type SourceMark struct {
	Source     string `json:"source"`
	Ref        string `json:"ref"`
	Digest     string `json:"digest"`
	Sanitized  bool   `json:"sanitized"`
	Redactions int    `json:"redactions,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
}

type Provenance struct {
	Version string       `json:"version"`
	Wrapper string       `json:"wrapper"`
	Sources []SourceMark `json:"sources"`
}

var (
	guardANSIRe   = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	guardMarkerRe = regexp.MustCompile(`(?i)agentos-untrusted`)
)

func sanitizeRef(ref string) string {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return "-"
	}
	var b strings.Builder
	for _, r := range trimmed {
		if r < 0x80 && ((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || strings.ContainsRune("._:/@#-", r)) {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
		if b.Len() >= UntrustedSourceMax {
			break
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "-"
	}
	return out
}

func stripGuardRune(r rune) bool {
	if r == '\n' || r == '\t' {
		return false
	}
	if r < 0x20 || r == 0x7f {
		return true
	}
	if r >= 0x80 && r <= 0x9f {
		return true
	}
	switch r {
	case 0x200b, 0x200c, 0x200d, 0x200e, 0x200f, 0x202a, 0x202b, 0x202c, 0x202d, 0x202e, 0x2060, 0x2066, 0x2067, 0x2068, 0x2069, 0xfeff:
		return true
	}
	return false
}

func SanitizeUntrusted(raw string) (string, int, bool) {
	redactions := 0
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	if locs := guardANSIRe.FindAllStringIndex(s, -1); len(locs) > 0 {
		redactions += len(locs)
		s = guardANSIRe.ReplaceAllString(s, "")
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if stripGuardRune(r) {
			redactions++
			continue
		}
		b.WriteRune(r)
	}
	s = b.String()
	if locs := guardMarkerRe.FindAllStringIndex(s, -1); len(locs) > 0 {
		redactions += len(locs)
		var mb strings.Builder
		last := 0
		for _, loc := range locs {
			mb.WriteString(s[last:loc[0]])
			mb.WriteString("agentos_untrusted")
			last = loc[1]
		}
		mb.WriteString(s[last:])
		s = mb.String()
	}
	truncated := false
	if len(s) > MaxUntrustedBytes {
		s = s[:MaxUntrustedBytes]
		for len(s) > 0 && !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
		s += "\n[TRUNCATED]"
		truncated = true
	}
	return s, redactions, truncated
}

func WrapUntrusted(source, ref, content string) (string, SourceMark) {
	src := sanitizeRef(source)
	rf := sanitizeRef(ref)
	sum := sha256.Sum256([]byte(content))
	digest := "sha256:" + hex.EncodeToString(sum[:])
	sanitized, redactions, truncated := SanitizeUntrusted(content)
	mark := SourceMark{
		Source: src, Ref: rf, Digest: digest, Sanitized: true,
		Redactions: redactions, Truncated: truncated,
	}
	wrapped := fmt.Sprintf("%s source=%s ref=%s digest=%s]\n%s\n%s", UntrustedPrefix, src, rf, digest, sanitized, UntrustedSuffix)
	return wrapped, mark
}

func guardAny(source, ref string, v any, prov *Provenance) any {
	switch t := v.(type) {
	case string:
		if t == "" {
			return t
		}
		wrapped, mark := WrapUntrusted(source, ref, t)
		prov.Sources = append(prov.Sources, mark)
		return wrapped
	case map[string]any:
		out := make(map[string]any, len(t))
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			out[k] = guardAny(source+"."+k, ref, t[k], prov)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = guardAny(fmt.Sprintf("%s.%d", source, i), ref, item, prov)
		}
		return out
	default:
		return v
	}
}

func GuardedRequest(req *Request) (*Request, *Provenance) {
	prov := &Provenance{Version: GuardVersion, Wrapper: GuardWrapper, Sources: []SourceMark{}}
	if req == nil {
		return nil, prov
	}
	if req.guarded && req.provenance != nil {
		cp := *req
		return &cp, req.provenance
	}
	cp := *req
	add := func(source, ref, content string) string {
		if content == "" {
			return ""
		}
		wrapped, mark := WrapUntrusted(source, ref, content)
		prov.Sources = append(prov.Sources, mark)
		return wrapped
	}
	cp.IntentSummary = add("user.intent", req.TaskID, req.IntentSummary)
	if req.Skill != nil {
		sk := *req.Skill
		skillRef := req.Skill.SkillRef
		if skillRef == "" {
			skillRef = strings.Trim(req.Skill.TouchpointID+"/"+req.Skill.SkillID+"@"+req.Skill.Version, "/")
		}
		sk.Content = add("skill.content", skillRef, req.Skill.Content)
		sk.ProcedureJSON = add("skill.procedure_json", skillRef, req.Skill.ProcedureJSON)
		cp.Skill = &sk
	}
	if len(req.Tools) > 0 {
		tools := make([]ToolContext, len(req.Tools))
		for i, tc := range req.Tools {
			ntc := tc
			ref := tc.Name
			if req.Skill != nil && req.Skill.TouchpointID != "" {
				ref = req.Skill.TouchpointID + "/" + tc.Name
			}
			ntc.Description = add("tool.description", ref, tc.Description)
			tools[i] = ntc
		}
		cp.Tools = tools
	}
	if req.Event != nil {
		cp.Event = guardAny("event", req.TaskID, req.Event, prov).(map[string]any)
	}
	if len(req.History) > 0 {
		hist := make([]StepSummary, len(req.History))
		for i, h := range req.History {
			nh := h
			ref := h.StepID
			if h.ReceiptID != "" {
				if ref == "" {
					ref = h.ReceiptID
				} else {
					ref = ref + "/" + h.ReceiptID
				}
			}
			if ref == "" {
				ref = fmt.Sprintf("history-%d", i)
			}
			nh.Outcome = add("tool_result", ref, h.Outcome)
			hist[i] = nh
		}
		cp.History = hist
	}
	if len(req.UserInputs) > 0 {
		inputs := make([]string, len(req.UserInputs))
		for i, u := range req.UserInputs {
			inputs[i] = add("user.input", fmt.Sprintf("%s#%d", req.TaskID, i), u)
		}
		cp.UserInputs = inputs
	}
	cp.guarded = true
	cp.provenance = prov
	return &cp, prov
}
