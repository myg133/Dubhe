package lint

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

func scanJSON(path string, src []byte) ([]Violation, error) {
	li := newLineIndex(src)
	var hits []hit
	i := 0
	for i < len(src) {
		c := src[i]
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
		if c == '/' && i+1 < len(src) && (src[i+1] == '/' || src[i+1] == '*') {
			start := i
			if src[i+1] == '/' {
				hits = append(hits, hit{off: start, kind: "line"})
				i += 2
				for i < len(src) && src[i] != '\n' {
					i++
				}
			} else {
				hits = append(hits, hit{off: start, kind: "block"})
				i += 2
				for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
					i++
				}
				if i+1 < len(src) {
					i += 2
				} else {
					i = len(src)
				}
			}
			continue
		}
		i++
	}
	if json.Valid(src) {
		return toViolations(path, li, hits), nil
	}
	if len(hits) > 0 {
		return toViolations(path, li, hits), nil
	}
	return nil, fmt.Errorf("%s: invalid JSON", path)
}

func scanYAML(path string, src []byte) ([]Violation, error) {
	dec := yaml.NewDecoder(bytes.NewReader(src))
	var out []Violation
	for {
		var node yaml.Node
		err := dec.Decode(&node)
		if err == io.EOF {
			break
		}
		if err != nil {
			return out, fmt.Errorf("%s: %w", path, err)
		}
		collectYAMLComments(path, &node, &out)
	}
	return out, nil
}

func collectYAMLComments(path string, n *yaml.Node, out *[]Violation) {
	if n == nil {
		return
	}
	add := func(comment, kind string) {
		if strings.TrimSpace(comment) == "" {
			return
		}
		line, col := n.Line, n.Column
		if line <= 0 {
			line, col = 1, 1
		}
		if col <= 0 {
			col = 1
		}
		*out = append(*out, Violation{Path: path, Line: line, Col: col, Kind: kind, Rule: "NC-01"})
	}
	add(n.HeadComment, "head")
	add(n.LineComment, "line")
	add(n.FootComment, "foot")
	for _, c := range n.Content {
		collectYAMLComments(path, c, out)
	}
}

func scanIniLike(path string, src []byte, toml bool) ([]Violation, error) {
	li := newLineIndex(src)
	var hits []hit
	i := 0
	lineStart := 0
	for i < len(src) {
		c := src[i]
		if c == '\n' {
			i++
			lineStart = i
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' {
			i++
			continue
		}
		if c == '"' || c == '\'' {
			quote := c
			triple := toml && i+2 < len(src) && src[i+1] == quote && src[i+2] == quote
			if triple {
				i += 3
				for i < len(src) {
					if quote == '"' && src[i] == '\\' {
						i += 2
						continue
					}
					if i+2 < len(src) && src[i] == quote && src[i+1] == quote && src[i+2] == quote {
						i += 3
						break
					}
					i++
				}
			} else {
				i++
				for i < len(src) {
					if quote == '"' && src[i] == '\\' {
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
			}
			continue
		}
		precededBySpace := i == lineStart || src[i-1] == ' ' || src[i-1] == '\t'
		if toml && c == '#' {
			hits = append(hits, hit{off: i, kind: "line"})
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if !toml && precededBySpace && (c == '#' || c == ';' || (c == '/' && i+1 < len(src) && src[i+1] == '/')) {
			hits = append(hits, hit{off: i, kind: "line"})
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		i++
	}
	return toViolations(path, li, hits), nil
}
