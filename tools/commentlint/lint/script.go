package lint

import "strings"

func shellWordStart(prev byte, hasPrev bool) bool {
	if !hasPrev {
		return true
	}
	switch prev {
	case ' ', '\t', '\r', '\n', ';', '|', '&', '(', ')', '<', '>', '{', '}':
		return true
	}
	return false
}

func scanShell(path string, src []byte) ([]Violation, error) {
	li := newLineIndex(src)
	var hits []hit
	type heredoc struct {
		delim string
		strip bool
	}
	var pending []heredoc
	i := 0
	lineNo := 1
	for i < len(src) {
		c := src[i]
		if c == '\n' {
			i++
			lineNo++
			if len(pending) > 0 {
				for _, h := range pending {
					for i < len(src) {
						end := i
						for end < len(src) && src[end] != '\n' {
							end++
						}
						line := strings.TrimSuffix(string(src[i:end]), "\r")
						if h.strip {
							line = strings.TrimLeft(line, "\t")
						}
						if line == h.delim {
							if end < len(src) {
								i = end + 1
								lineNo++
							} else {
								i = end
							}
							break
						}
						if end < len(src) {
							i = end + 1
							lineNo++
						} else {
							i = end
							break
						}
					}
				}
				pending = nil
			}
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' {
			i++
			continue
		}
		if c == '#' && shellWordStart(byteAt(src, i-1), i > 0) {
			if lineNo == 1 && i+1 < len(src) && src[i+1] == '!' {
				for i < len(src) && src[i] != '\n' {
					i++
				}
				continue
			}
			hits = append(hits, hit{off: i, kind: "line"})
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if c == '\\' {
			if i+1 < len(src) {
				i += 2
			} else {
				i++
			}
			continue
		}
		if c == '\'' {
			i++
			for i < len(src) && src[i] != '\'' {
				if src[i] == '\n' {
					lineNo++
				}
				i++
			}
			if i < len(src) {
				i++
			}
			continue
		}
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
				if src[i] == '\n' {
					lineNo++
				}
				i++
			}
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
				if src[i] == '\n' {
					lineNo++
				}
				i++
			}
			continue
		}
		if c == '<' && i+1 < len(src) && src[i+1] == '<' && !(i+2 < len(src) && src[i+2] == '<') {
			j := i + 2
			strip := false
			if j < len(src) && src[j] == '-' {
				strip = true
				j++
			}
			for j < len(src) && (src[j] == ' ' || src[j] == '\t') {
				j++
			}
			var quote byte
			if j < len(src) && (src[j] == '\'' || src[j] == '"') {
				quote = src[j]
				j++
			}
			start := j
			if quote != 0 {
				for j < len(src) && src[j] != quote && src[j] != '\n' {
					j++
				}
			} else {
				for j < len(src) && isShellWordChar(src[j]) {
					j++
				}
			}
			delim := string(src[start:j])
			if quote != 0 && j < len(src) && src[j] == quote {
				j++
			}
			if delim != "" {
				pending = append(pending, heredoc{delim: delim, strip: strip})
			}
			i = j
			continue
		}
		i++
	}
	return toViolations(path, li, hits), nil
}

func byteAt(src []byte, i int) byte {
	if i < 0 || i >= len(src) {
		return 0
	}
	return src[i]
}

func isShellWordChar(c byte) bool {
	if c >= 'a' && c <= 'z' {
		return true
	}
	if c >= 'A' && c <= 'Z' {
		return true
	}
	if c >= '0' && c <= '9' {
		return true
	}
	return c == '_' || c == '-' || c == '.'
}

func skipQuotedLine(src []byte, i int, quote byte) int {
	i++
	for i < len(src) {
		if src[i] == '`' {
			i += 2
			continue
		}
		if src[i] == quote {
			if i+1 < len(src) && src[i+1] == quote {
				i += 2
				continue
			}
			i++
			break
		}
		i++
	}
	return i
}

func skipHereString(src []byte, i int, quote byte) int {
	j := i + 2
	for j < len(src) && (src[j] == ' ' || src[j] == '\t' || src[j] == '\r') {
		j++
	}
	if j >= len(src) || src[j] != '\n' {
		return i + 1
	}
	j++
	for j < len(src) {
		if src[j] == quote {
			k := j + 1
			if k < len(src) && src[k] == '@' {
				return k + 1
			}
		}
		j++
	}
	return j
}

func scanPowerShell(path string, src []byte) ([]Violation, error) {
	li := newLineIndex(src)
	var hits []hit
	i := 0
	for i < len(src) {
		c := src[i]
		if i == 0 && src[i] == '#' && i+1 < len(src) && src[i+1] == '!' {
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if c == '<' && i+1 < len(src) && src[i+1] == '#' {
			hits = append(hits, hit{off: i, kind: "block"})
			i += 2
			for i+1 < len(src) && !(src[i] == '#' && src[i+1] == '>') {
				i++
			}
			if i+1 < len(src) {
				i += 2
			} else {
				i = len(src)
			}
			continue
		}
		if c == '#' {
			hits = append(hits, hit{off: i, kind: "line"})
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if c == '\'' || c == '"' {
			i = skipQuotedLine(src, i, c)
			continue
		}
		if c == '@' && i+1 < len(src) && (src[i+1] == '\'' || src[i+1] == '"') {
			i = skipHereString(src, i, src[i+1])
			continue
		}
		if c == '`' {
			i += 2
			continue
		}
		i++
	}
	return toViolations(path, li, hits), nil
}

func scanBatch(path string, src []byte) ([]Violation, error) {
	li := newLineIndex(src)
	var hits []hit
	i := 0
	lineNo := 1
	for i < len(src) {
		end := i
		for end < len(src) && src[end] != '\n' {
			end++
		}
		line := src[i:end]
		j := 0
		for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
			j++
		}
		if j < len(line) && line[j] == '@' {
			j++
		}
		rest := line[j:]
		lower := strings.ToLower(string(rest))
		isComment := false
		if strings.HasPrefix(lower, "rem") {
			if len(lower) == 3 || lower[3] == ' ' || lower[3] == '\t' || lower[3] == '\r' {
				isComment = true
			}
		}
		if strings.HasPrefix(lower, "::") {
			isComment = true
		}
		if isComment {
			hits = append(hits, hit{off: i + j, kind: "line"})
		}
		if end < len(src) {
			i = end + 1
			lineNo++
		} else {
			i = end
		}
	}
	return toViolations(path, li, hits), nil
}

func isPyIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80
}

func isPyIdentChar(c byte) bool {
	return isPyIdentStart(c) || (c >= '0' && c <= '9')
}

func pyStringPrefixLen(src []byte, i int) int {
	j := i
	for j < len(src) && j-i < 2 {
		c := src[j]
		if c == 'r' || c == 'R' || c == 'u' || c == 'U' || c == 'b' || c == 'B' || c == 'f' || c == 'F' {
			j++
			continue
		}
		break
	}
	if j < len(src) && (src[j] == '"' || src[j] == '\'') {
		return j - i
	}
	return -1
}

type pyTokenKind int

const (
	pyName pyTokenKind = iota
	pyString
	pyOp
	pyNewline
)

type pyToken struct {
	kind pyTokenKind
	off  int
	text string
}

func pySkipString(src []byte, i int) (int, int) {
	prefixLen := pyStringPrefixLen(src, i)
	quotePos := i + prefixLen
	quote := src[quotePos]
	triple := quotePos+2 < len(src) && src[quotePos+1] == quote && src[quotePos+2] == quote
	if triple {
		j := quotePos + 3
		for j < len(src) {
			if src[j] == '\\' {
				j += 2
				continue
			}
			if j+2 < len(src) && src[j] == quote && src[j+1] == quote && src[j+2] == quote {
				return j + 3, i
			}
			j++
		}
		return len(src), i
	}
	j := quotePos + 1
	for j < len(src) {
		if src[j] == '\\' {
			j += 2
			continue
		}
		if src[j] == quote {
			return j + 1, i
		}
		if src[j] == '\n' {
			return j, i
		}
		j++
	}
	return len(src), i
}

func scanPython(path string, src []byte) ([]Violation, error) {
	li := newLineIndex(src)
	var hits []hit
	var tokens []pyToken
	i := 0
	for i < len(src) {
		c := src[i]
		if c == '\n' {
			tokens = append(tokens, pyToken{kind: pyNewline, off: i})
			i++
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' || c == '\f' {
			i++
			continue
		}
		if c == '\\' && i+1 < len(src) && (src[i+1] == '\n' || (src[i+1] == '\r' && i+2 < len(src) && src[i+2] == '\n')) {
			i += 2
			if i-1 < len(src) && src[i-1] == '\r' {
				i++
			}
			continue
		}
		if c == '#' {
			hits = append(hits, hit{off: i, kind: "line"})
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if c == '"' || c == '\'' {
			end, start := pySkipString(src, i)
			tokens = append(tokens, pyToken{kind: pyString, off: start, text: string(src[start:end])})
			i = end
			continue
		}
		if isPyIdentStart(c) {
			plen := pyStringPrefixLen(src, i)
			if plen >= 0 {
				end, start := pySkipString(src, i)
				tokens = append(tokens, pyToken{kind: pyString, off: start, text: string(src[start:end])})
				i = end
				continue
			}
			j := i
			for j < len(src) && isPyIdentChar(src[j]) {
				j++
			}
			tokens = append(tokens, pyToken{kind: pyName, off: i, text: string(src[i:j])})
			i = j
			continue
		}
		tokens = append(tokens, pyToken{kind: pyOp, off: i, text: string(src[i])})
		i++
	}
	expectDoc := false
	inDefHeader := false
	headerDepth := 0
	firstSignificant := true
	for _, tok := range tokens {
		if tok.kind == pyNewline {
			continue
		}
		if expectDoc {
			if tok.kind == pyString {
				hits = append(hits, hit{off: tok.off, kind: "docstring"})
			}
			expectDoc = false
		}
		if firstSignificant {
			firstSignificant = false
			if tok.kind == pyString {
				hits = append(hits, hit{off: tok.off, kind: "docstring"})
				continue
			}
		}
		if tok.kind == pyName && (tok.text == "def" || tok.text == "class") {
			inDefHeader = true
			headerDepth = 0
			continue
		}
		if inDefHeader && tok.kind == pyOp {
			switch tok.text {
			case "(", "[", "{":
				headerDepth++
			case ")", "]", "}":
				if headerDepth > 0 {
					headerDepth--
				}
			case ":":
				if headerDepth == 0 {
					inDefHeader = false
					expectDoc = true
				}
			}
			continue
		}
	}
	return toViolations(path, li, hits), nil
}
