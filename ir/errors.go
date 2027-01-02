package ir

import "fmt"

type Error struct {
	Category string
	Message  string
}

func (e *Error) Error() string {
	return "ir: " + e.Category + ": " + e.Message
}

func newError(category, format string, args ...any) error {
	return &Error{Category: category, Message: fmt.Sprintf(format, args...)}
}

func ErrorCategory(err error) string {
	if e, ok := err.(*Error); ok {
		return e.Category
	}
	return ""
}
