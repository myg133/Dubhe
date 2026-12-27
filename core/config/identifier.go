package config

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

func IsSituationKey(s string) bool {
	if s == "" || utf8.RuneCountInString(s) > 128 {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("-_.:/@|+", r) {
			continue
		}
		return false
	}
	return true
}

func asciiToken(s string, max int) bool {
	if s == "" || len(s) > max {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if i == 0 {
			if !alnum {
				return false
			}
			continue
		}
		if alnum || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}

func asciiProgramToken(s string, max int) bool {
	if s == "" || len(s) > max {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if i == 0 {
			if !alnum {
				return false
			}
			continue
		}
		if alnum || c == '-' || c == '_' || c == '.' {
			continue
		}
		return false
	}
	return true
}

func IsRefToken(s string) bool {
	return asciiToken(s, 128)
}

func IsRefValue(s string) bool {
	return IsSituationKey(s)
}

func IsMemoryRef(s string) bool {
	if s == "" || len(s) > 256 {
		return false
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 4 {
		return false
	}
	for _, p := range parts {
		if !asciiToken(p, 128) {
			return false
		}
	}
	return true
}

func IsProgramRef(s string) bool {
	if s == "" || len(s) > 256 || strings.Count(s, "@") != 1 || strings.Count(s, "#") != 1 {
		return false
	}
	at := strings.Index(s, "@")
	left := s[:at]
	right := s[at+1:]
	hash := strings.Index(right, "#")
	if hash <= 0 {
		return false
	}
	version := right[:hash]
	digest := right[hash+1:]
	if !asciiProgramToken(version, 32) {
		return false
	}
	switch strings.Count(left, "/") {
	case 0:
		if !asciiProgramToken(left, 64) {
			return false
		}
	case 1:
		parts := strings.SplitN(left, "/", 2)
		if !asciiProgramToken(parts[0], 64) || !asciiProgramToken(parts[1], 64) {
			return false
		}
	default:
		return false
	}
	const prefix = "sha256:"
	if !strings.HasPrefix(digest, prefix) {
		return false
	}
	hexPart := digest[len(prefix):]
	if len(hexPart) != 64 {
		return false
	}
	for i := 0; i < len(hexPart); i++ {
		c := hexPart[i]
		if c >= '0' && c <= '9' || c >= 'a' && c <= 'f' {
			continue
		}
		return false
	}
	return true
}
