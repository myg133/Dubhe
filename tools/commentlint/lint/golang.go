package lint

import (
	"fmt"
	"go/scanner"
	"go/token"
	"strings"
)

func scanGo(path string, src []byte) ([]Violation, error) {
	fset := token.NewFileSet()
	file := fset.AddFile(path, fset.Base(), len(src))
	var scanErr error
	var s scanner.Scanner
	s.Init(file, src, func(pos token.Position, msg string) {
		if scanErr == nil {
			scanErr = fmt.Errorf("%s: %s", pos, msg)
		}
	}, scanner.ScanComments)
	li := newLineIndex(src)
	var hits []hit
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			break
		}
		if tok != token.COMMENT {
			continue
		}
		kind := "line"
		if strings.HasPrefix(lit, "/*") {
			kind = "block"
		} else if strings.HasPrefix(lit, "//go:") || strings.HasPrefix(lit, "// +build") || strings.HasPrefix(lit, "//line ") {
			kind = "directive"
		}
		off := fset.Position(pos).Offset
		if off >= 0 && off < len(src) {
			hits = append(hits, hit{off: off, kind: kind})
		}
	}
	return toViolations(path, li, hits), scanErr
}
