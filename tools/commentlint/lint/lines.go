package lint

import "sort"

type lineIndex struct {
	starts []int
}

func newLineIndex(src []byte) lineIndex {
	starts := []int{0}
	for i, b := range src {
		if b == '\n' {
			starts = append(starts, i+1)
		}
	}
	return lineIndex{starts: starts}
}

func (li lineIndex) pos(off int) (int, int) {
	if off < 0 {
		off = 0
	}
	idx := sort.Search(len(li.starts), func(i int) bool { return li.starts[i] > off }) - 1
	if idx < 0 {
		idx = 0
	}
	return idx + 1, off - li.starts[idx] + 1
}

type hit struct {
	off  int
	kind string
}

func toViolations(path string, li lineIndex, hits []hit) []Violation {
	out := make([]Violation, 0, len(hits))
	for _, h := range hits {
		line, col := li.pos(h.off)
		out = append(out, Violation{Path: path, Line: line, Col: col, Kind: h.kind, Rule: "NC-01"})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		return out[i].Col < out[j].Col
	})
	return out
}
