package lint

import "strings"

func scanSQL(path string, src []byte) ([]Violation, error) {
	li := newLineIndex(src)
	var hits []hit
	i := 0
	for i < len(src) {
		c := src[i]
		if c == '\'' || c == '"' || c == '`' {
			quote := c
			i++
			for i < len(src) {
				if src[i] == quote {
					if i+1 < len(src) && src[i+1] == quote {
						i += 2
						continue
					}
					i++
					break
				}
				if src[i] == '\\' && quote == '\'' {
					i += 2
					continue
				}
				i++
			}
			continue
		}
		if c == '$' {
			j := i + 1
			for j < len(src) && (isJSIdentChar(src[j])) {
				j++
			}
			if j < len(src) && src[j] == '$' {
				tag := string(src[i : j+1])
				closePos := strings.Index(string(src[j+1:]), tag)
				if closePos < 0 {
					i = len(src)
				} else {
					i = j + 1 + closePos + len(tag)
				}
				continue
			}
		}
		if c == '-' && i+1 < len(src) && src[i+1] == '-' {
			hits = append(hits, hit{off: i, kind: "line"})
			i += 2
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if c == '/' && i+1 < len(src) && src[i+1] == '*' {
			hits = append(hits, hit{off: i, kind: "block"})
			depth := 1
			i += 2
			for i < len(src) && depth > 0 {
				if i+1 < len(src) && src[i] == '/' && src[i+1] == '*' {
					depth++
					i += 2
					continue
				}
				if i+1 < len(src) && src[i] == '*' && src[i+1] == '/' {
					depth--
					i += 2
					continue
				}
				i++
			}
			continue
		}
		i++
	}
	return toViolations(path, li, hits), nil
}

func scanRust(path string, src []byte) ([]Violation, error) {
	li := newLineIndex(src)
	var hits []hit
	i := 0
	for i < len(src) {
		c := src[i]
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
			depth := 1
			i += 2
			for i < len(src) && depth > 0 {
				if i+1 < len(src) && src[i] == '/' && src[i+1] == '*' {
					depth++
					i += 2
					continue
				}
				if i+1 < len(src) && src[i] == '*' && src[i+1] == '/' {
					depth--
					i += 2
					continue
				}
				i++
			}
			continue
		}
		rawPrefix := 0
		if c == 'r' || (c == 'b' && i+1 < len(src) && src[i+1] == 'r') {
			j := i
			if c == 'b' {
				j++
			}
			hashes := 0
			j++
			for j < len(src) && src[j] == '#' {
				hashes++
				j++
			}
			if j < len(src) && src[j] == '"' {
				rawPrefix = j + 1 - i
				k := j + 1
				for k < len(src) {
					if src[k] == '"' {
						ok := true
						for h := 0; h < hashes; h++ {
							if k+1+h >= len(src) || src[k+1+h] != '#' {
								ok = false
								break
							}
						}
						if ok {
							k = k + 1 + hashes
							break
						}
					}
					k++
				}
				i = k
				continue
			}
		}
		_ = rawPrefix
		if c == '"' {
			i++
			for i < len(src) {
				if src[i] == '\\' {
					i += 2
					continue
				}
				if src[i] == '"' {
					i++
					break
				}
				i++
			}
			continue
		}
		if c == '\'' {
			if i+2 < len(src) && src[i+1] != '\\' && src[i+2] == '\'' {
				i += 3
				continue
			}
			if i+3 < len(src) && src[i+1] == '\\' && src[i+3] == '\'' {
				i += 4
				continue
			}
			i++
			continue
		}
		i++
	}
	return toViolations(path, li, hits), nil
}

func scanMakefile(path string, src []byte) ([]Violation, error) {
	li := newLineIndex(src)
	var hits []hit
	lineStart := true
	for i := 0; i < len(src); i++ {
		c := src[i]
		if c == '\n' {
			lineStart = true
			continue
		}
		if c == '\\' && i+1 < len(src) {
			i++
			lineStart = false
			continue
		}
		if c == '#' {
			hits = append(hits, hit{off: i, kind: "line"})
			for i < len(src) && src[i] != '\n' {
				i++
			}
			if i < len(src) {
				lineStart = true
			}
			continue
		}
		if c != ' ' && c != '\t' && c != '\r' {
			lineStart = false
		}
	}
	_ = lineStart
	return toViolations(path, li, hits), nil
}

func scanDockerfile(path string, src []byte) ([]Violation, error) {
	li := newLineIndex(src)
	var hits []hit
	i := 0
	for i < len(src) {
		end := i
		for end < len(src) && src[end] != '\n' {
			end++
		}
		j := i
		for j < end && (src[j] == ' ' || src[j] == '\t') {
			j++
		}
		if j < end && src[j] == '#' {
			hits = append(hits, hit{off: j, kind: "line"})
		}
		if end < len(src) {
			i = end + 1
		} else {
			i = end
		}
	}
	return toViolations(path, li, hits), nil
}
