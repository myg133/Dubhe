package lint

import "strings"

func scanJSHits(src []byte) []hit {
	var hits []hit
	i := 0
	regexAllowed := true
	if len(src) >= 2 && src[0] == '#' && src[1] == '!' {
		for i < len(src) && src[i] != '\n' {
			i++
		}
	}
	for i < len(src) {
		c := src[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			i++
			continue
		}
		if c == '/' && i+1 < len(src) && src[i+1] == '/' {
			hits = append(hits, hit{off: i, kind: "line"})
			i += 2
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if c == '/' && i+1 < len(src) && src[i+1] == '*' {
			hits = append(hits, hit{off: i, kind: "block"})
			i += 2
			for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			if i+1 < len(src) {
				i += 2
			} else {
				i = len(src)
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote := c
			i++
			for i < len(src) {
				if src[i] == '\\' {
					i += 2
					continue
				}
				if src[i] == quote {
					i++
					break
				}
				if src[i] == '\n' {
					break
				}
				i++
			}
			regexAllowed = false
			continue
		}
		if c == '`' {
			i++
			for i < len(src) {
				if src[i] == '\\' {
					i += 2
					continue
				}
				if src[i] == '`' {
					i++
					break
				}
				i++
			}
			regexAllowed = false
			continue
		}
		if c == '/' && regexAllowed {
			j := i + 1
			inClass := false
			for j < len(src) {
				if src[j] == '\\' {
					j += 2
					continue
				}
				if src[j] == '[' {
					inClass = true
					j++
					continue
				}
				if src[j] == ']' {
					inClass = false
					j++
					continue
				}
				if src[j] == '/' && !inClass {
					j++
					break
				}
				if src[j] == '\n' {
					break
				}
				j++
			}
			i = j
			for i < len(src) && ((src[i] >= 'a' && src[i] <= 'z') || (src[i] >= 'A' && src[i] <= 'Z')) {
				i++
			}
			regexAllowed = false
			continue
		}
		if isJSIdentStart(c) {
			j := i
			for j < len(src) && isJSIdentChar(src[j]) {
				j++
			}
			word := string(src[i:j])
			switch word {
			case "return", "typeof", "void", "delete", "in", "of", "new", "case", "throw", "else", "do", "yield", "await":
				regexAllowed = true
			default:
				regexAllowed = false
			}
			i = j
			continue
		}
		if c >= '0' && c <= '9' {
			for i < len(src) && (isJSIdentChar(src[i]) || src[i] == '.') {
				i++
			}
			regexAllowed = false
			continue
		}
		switch c {
		case '(', ',', '=', ':', '[', '!', '&', '|', '?', '{', '}', ';', '+', '-', '*', '%', '^', '~', '<', '>':
			regexAllowed = true
		default:
			regexAllowed = false
		}
		i++
	}
	return hits
}

func isJSIdentStart(c byte) bool {
	return c == '_' || c == '$' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80
}

func isJSIdentChar(c byte) bool {
	return isJSIdentStart(c) || (c >= '0' && c <= '9')
}

func scanJSLang(path string, src []byte) ([]Violation, error) {
	li := newLineIndex(src)
	return toViolations(path, li, scanJSHits(src)), nil
}

func scanCSSHits(src []byte, lineComments bool) []hit {
	var hits []hit
	i := 0
	for i < len(src) {
		c := src[i]
		if c == '"' || c == '\'' {
			quote := c
			i++
			for i < len(src) {
				if src[i] == '\\' {
					i += 2
					continue
				}
				if src[i] == quote {
					i++
					break
				}
				if src[i] == '\n' {
					break
				}
				i++
			}
			continue
		}
		if (c == 'u' || c == 'U') && i+3 < len(src) && strings.EqualFold(string(src[i:i+4]), "url(") {
			j := i + 4
			for j < len(src) && src[j] != ')' {
				if src[j] == '"' || src[j] == '\'' {
					quote := src[j]
					j++
					for j < len(src) && src[j] != quote {
						if src[j] == '\\' {
							j += 2
							continue
						}
						j++
					}
				}
				j++
			}
			i = j
			continue
		}
		if c == '/' && i+1 < len(src) && src[i+1] == '*' {
			hits = append(hits, hit{off: i, kind: "block"})
			i += 2
			for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			if i+1 < len(src) {
				i += 2
			} else {
				i = len(src)
			}
			continue
		}
		if lineComments && c == '/' && i+1 < len(src) && src[i+1] == '/' {
			hits = append(hits, hit{off: i, kind: "line"})
			i += 2
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		i++
	}
	return hits
}

func scanCSSOrSCSS(path string, src []byte, lineComments bool) ([]Violation, error) {
	li := newLineIndex(src)
	return toViolations(path, li, scanCSSHits(src, lineComments)), nil
}

func indexFold(src []byte, i int, needle string) int {
	if i+len(needle) > len(src) {
		return -1
	}
	if strings.EqualFold(string(src[i:i+len(needle)]), needle) {
		return i + len(needle)
	}
	return -1
}

func scanHTML(path string, src []byte) ([]Violation, error) {
	li := newLineIndex(src)
	var hits []hit
	i := 0
	for i < len(src) {
		c := src[i]
		if c == '<' {
			if i+3 < len(src) && string(src[i:i+4]) == "<!--" {
				hits = append(hits, hit{off: i, kind: "block"})
				i += 4
				for i+2 < len(src) && string(src[i:i+3]) != "-->" {
					i++
				}
				if i+2 < len(src) {
					i += 3
				} else {
					i = len(src)
				}
				continue
			}
			if end := indexFold(src, i, "<pre"); end >= 0 {
				i = end
				for i < len(src) && src[i] != '>' {
					i++
				}
				if i < len(src) {
					i++
				}
				for i < len(src) {
					if next := indexFold(src, i, "</pre>"); next >= 0 {
						i = next
						break
					}
					i++
				}
				continue
			}
			if end := indexFold(src, i, "<script"); end >= 0 {
				j := end
				for j < len(src) && src[j] != '>' {
					j++
				}
				if j < len(src) {
					j++
				}
				closePos := strings.Index(strings.ToLower(string(src[j:])), "</script")
				var contentEnd int
				if closePos < 0 {
					contentEnd = len(src)
				} else {
					contentEnd = j + closePos
				}
				for _, h := range scanJSHits(src[j:contentEnd]) {
					hits = append(hits, hit{off: h.off + j, kind: h.kind})
				}
				if closePos < 0 {
					i = len(src)
				} else {
					i = contentEnd
				}
				continue
			}
			if end := indexFold(src, i, "<style"); end >= 0 {
				j := end
				for j < len(src) && src[j] != '>' {
					j++
				}
				if j < len(src) {
					j++
				}
				closePos := strings.Index(strings.ToLower(string(src[j:])), "</style")
				var contentEnd int
				if closePos < 0 {
					contentEnd = len(src)
				} else {
					contentEnd = j + closePos
				}
				for _, h := range scanCSSHits(src[j:contentEnd], false) {
					hits = append(hits, hit{off: h.off + j, kind: h.kind})
				}
				if closePos < 0 {
					i = len(src)
				} else {
					i = contentEnd
				}
				continue
			}
			i++
			for i < len(src) && src[i] != '>' {
				if src[i] == '"' || src[i] == '\'' {
					quote := src[i]
					i++
					for i < len(src) && src[i] != quote {
						i++
					}
					if i < len(src) {
						i++
					}
					continue
				}
				i++
			}
			if i < len(src) {
				i++
			}
			continue
		}
		i++
	}
	return toViolations(path, li, hits), nil
}
