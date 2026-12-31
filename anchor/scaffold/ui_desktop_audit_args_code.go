package scaffold

const uiDesktopAuditArgsGo = `package anchor

import (
	"crypto/sha256"
	"encoding/hex"
	"unicode/utf8"
)

func desktopAuditIntValue(v any) (int, bool) {
	switch t := v.(type) {
	case int:
		return t, true
	case int64:
		return int(t), true
	case float64:
		if t != float64(int(t)) {
			return 0, false
		}
		return int(t), true
	}
	return 0, false
}

func desktopAuditSafeString(s string, max int) string {
	if len(s) == 0 || len(s) > max {
		return ""
	}
	for _, r := range s {
		if r < 0x21 || r > 0x7e {
			return ""
		}
		if r == '"' || r == '\\' || r == '\'' {
			return ""
		}
	}
	return s
}

func desktopAuditArgs(raw map[string]any) map[string]any {
	out := map[string]any{}
	if raw == nil {
		return out
	}
	for _, key := range []string{"window_id", "format", "button", "snapshot_digest"} {
		if s, ok := raw[key].(string); ok {
			if safe := desktopAuditSafeString(s, 80); safe != "" {
				out[key] = safe
			}
		}
	}
	for _, key := range []string{"display", "scale", "limit", "x", "y", "x1", "y1", "x2", "y2", "count", "duration_ms", "delta_x", "delta_y"} {
		if v, ok := raw[key]; ok {
			if n, ok := desktopAuditIntValue(v); ok && n >= -100000 && n <= 100000 {
				out[key] = n
			}
		}
	}
	if keysRaw, ok := raw["keys"].([]any); ok {
		keys := make([]string, 0, len(keysRaw))
		valid := true
		for i, item := range keysRaw {
			if i >= 8 {
				valid = false
				break
			}
			s, ok := item.(string)
			if !ok {
				valid = false
				break
			}
			safe := desktopAuditSafeString(s, 16)
			if safe == "" {
				valid = false
				break
			}
			keys = append(keys, safe)
		}
		if valid && len(keys) > 0 {
			out["keys"] = keys
		}
	}
	if keys, ok := raw["keys"].([]string); ok && len(keys) > 0 && len(keys) <= 8 {
		itemList := make([]string, 0, len(keys))
		valid := true
		for _, s := range keys {
			safe := desktopAuditSafeString(s, 16)
			if safe == "" {
				valid = false
				break
			}
			itemList = append(itemList, safe)
		}
		if valid {
			out["keys"] = itemList
		}
	}
	if text, ok := raw["text"].(string); ok {
		out["text_len"] = utf8.RuneCountInString(text)
		sum := sha256.Sum256([]byte(text))
		out["text_sha256"] = "sha256:" + hex.EncodeToString(sum[:])
	}
	return out
}
`
