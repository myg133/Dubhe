package anchorloop

import (
	"encoding/json"
	"sort"
	"strings"
	"unicode"

	"agentos/shared/sign"
)

const HiddenNotice = "敏感输入已隐藏（不落原文）"

type RedactedField struct {
	Hidden       bool   `json:"hidden"`
	Length       int    `json:"length"`
	DigestPrefix string `json:"digest_prefix"`
	CharTypes    string `json:"char_types"`
	Note         string `json:"note,omitempty"`
}

func sensitiveKey(k string) bool {
	l := strings.ToLower(k)
	if l == "text" || l == "input_text" || l == "content" {
		return true
	}
	for _, token := range []string{"password", "passwd", "secret", "token", "api_key", "apikey", "credential", "private_key"} {
		if strings.Contains(l, token) {
			return true
		}
	}
	return false
}

func charTypes(v string) string {
	hasLetter := false
	hasDigit := false
	hasSymbol := false
	for _, r := range v {
		switch {
		case unicode.IsLetter(r):
			hasLetter = true
		case unicode.IsDigit(r):
			hasDigit = true
		default:
			hasSymbol = true
		}
	}
	out := make([]string, 0, 3)
	if hasLetter {
		out = append(out, "letters")
	}
	if hasDigit {
		out = append(out, "digits")
	}
	if hasSymbol {
		out = append(out, "symbols")
	}
	if len(out) == 0 {
		return "empty"
	}
	return strings.Join(out, ",")
}

func RedactString(v string) RedactedField {
	d := TextDigest(v)
	if len(d) > 15 {
		d = d[:15]
	}
	return RedactedField{
		Hidden: true, Length: len([]rune(v)), DigestPrefix: d,
		CharTypes: charTypes(v), Note: HiddenNotice,
	}
}

func redactValue(v any) any {
	switch t := v.(type) {
	case string:
		return RedactString(t)
	case map[string]any:
		out := map[string]any{}
		for k, vv := range t {
			if sensitiveKey(k) {
				if s, ok := vv.(string); ok {
					out[k] = RedactString(s)
					continue
				}
			}
			out[k] = redactValue(vv)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, vv := range t {
			out[i] = redactValue(vv)
		}
		return out
	default:
		return v
	}
}

func RedactParamsJSON(raw []byte) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return "{}"
	}
	var params map[string]any
	if err := json.Unmarshal([]byte(trimmed), &params); err != nil {
		rf := RedactString(trimmed)
		out, _ := json.Marshal(map[string]any{"params": rf})
		return string(out)
	}
	if params == nil {
		return "{}"
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	outMap := make(map[string]any, len(params)+2)
	redactedAny := false
	for _, k := range keys {
		v := params[k]
		if sensitiveKey(k) {
			if s, ok := v.(string); ok {
				outMap[k] = RedactString(s)
				redactedAny = true
				continue
			}
		}
		outMap[k] = redactValue(v)
	}
	if redactedAny {
		outMap["redacted"] = true
		outMap["redaction_note"] = HiddenNotice
	}
	out, err := json.Marshal(outMap)
	if err != nil {
		return "{}"
	}
	return string(out)
}

func ParamDigest(raw []byte) (string, error) {
	return sign.DigestJSON(raw)
}
