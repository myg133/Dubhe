package strip

import (
	"bytes"
	"fmt"
	"go/format"
	"go/scanner"
	"go/token"
)

type commentSpan struct {
	start int
	end   int
}

func StripGo(path string, src []byte) ([]byte, error) {
	fset := token.NewFileSet()
	file := fset.AddFile(path, fset.Base(), len(src))
	var scanErr error
	var s scanner.Scanner
	s.Init(file, src, func(pos token.Position, msg string) {
		if scanErr == nil {
			scanErr = fmt.Errorf("%s: %s", pos, msg)
		}
	}, scanner.ScanComments)
	var spans []commentSpan
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			break
		}
		if tok != token.COMMENT {
			continue
		}
		off := fset.Position(pos).Offset
		if off < 0 || off+len(lit) > len(src) {
			continue
		}
		spans = append(spans, commentSpan{start: off, end: off + len(lit)})
	}
	if scanErr != nil {
		return nil, scanErr
	}
	var buf bytes.Buffer
	last := 0
	for _, sp := range spans {
		if sp.start < last {
			continue
		}
		buf.Write(src[last:sp.start])
		for _, b := range src[sp.start:sp.end] {
			if b == '\n' {
				buf.WriteByte('\n')
			} else if b == '\r' {
				buf.WriteByte('\r')
			} else {
				buf.WriteByte(' ')
			}
		}
		last = sp.end
	}
	buf.Write(src[last:])
	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return nil, fmt.Errorf("%s: gofmt after strip: %w", path, err)
	}
	return formatted, nil
}
