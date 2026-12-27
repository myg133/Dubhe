package positive

import "strings"

const (
	exampleURL = "https://example.com//path?x=1#frag"
	rawBlock   = `/* not a comment */ // not a comment either`
	hashText   = "# not a comment"
	sqlText    = "-- not a comment"
	slashChar  = '/'
)

func Join(parts []string) string {
	return strings.Join(parts, "//")
}
