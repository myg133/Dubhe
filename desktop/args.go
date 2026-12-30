package desktop

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

type WindowListArgs struct {
	Limit int `json:"limit,omitempty"`
}

type ProcessListArgs struct {
	Limit int `json:"limit,omitempty"`
}

type ScreenshotArgs struct {
	Format string `json:"format,omitempty"`
}

type MouseClickArgs struct {
	WindowID       string `json:"window_id"`
	X              int    `json:"x"`
	Y              int    `json:"y"`
	Button         string `json:"button,omitempty"`
	Count          int    `json:"count,omitempty"`
	SnapshotDigest string `json:"snapshot_digest,omitempty"`
}

type TypeTextArgs struct {
	WindowID       string `json:"window_id"`
	Text           string `json:"text"`
	SnapshotDigest string `json:"snapshot_digest,omitempty"`
}

func DecodeStrictArgs(raw map[string]any, out any) error {
	if raw == nil {
		raw = map[string]any{}
	}
	buf, err := json.Marshal(raw)
	if err != nil {
		return Err(ReasonInvalidParams, "arguments are not JSON encodable")
	}
	dec := json.NewDecoder(bytes.NewReader(buf))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return Err(ReasonInvalidParams, TruncateTitle(err.Error(), 160))
	}
	return nil
}

func ParseWindowListArgs(raw map[string]any) (WindowListArgs, error) {
	var a WindowListArgs
	if err := DecodeStrictArgs(raw, &a); err != nil {
		return a, err
	}
	if a.Limit < 0 {
		return a, Err(ReasonInvalidParams, "limit must be >= 0")
	}
	return a, nil
}

func ParseProcessListArgs(raw map[string]any) (ProcessListArgs, error) {
	var a ProcessListArgs
	if err := DecodeStrictArgs(raw, &a); err != nil {
		return a, err
	}
	if a.Limit < 0 {
		return a, Err(ReasonInvalidParams, "limit must be >= 0")
	}
	return a, nil
}

func ParseScreenshotArgs(raw map[string]any) (ScreenshotArgs, error) {
	var a ScreenshotArgs
	if err := DecodeStrictArgs(raw, &a); err != nil {
		return a, err
	}
	if a.Format == "" {
		a.Format = "png"
	}
	if !strings.EqualFold(a.Format, "png") {
		return a, Err(ReasonInvalidParams, "format must be png")
	}
	a.Format = "png"
	return a, nil
}

func ParseMouseClickArgs(raw map[string]any) (MouseClickArgs, error) {
	var a MouseClickArgs
	if err := DecodeStrictArgs(raw, &a); err != nil {
		return a, err
	}
	if _, err := ParseWindowID(a.WindowID); err != nil {
		return a, Err(ReasonInvalidParams, err.Error())
	}
	if a.X < 0 || a.Y < 0 {
		return a, Err(ReasonInvalidParams, "x and y must be >= 0")
	}
	if a.Button == "" {
		a.Button = "left"
	}
	switch a.Button {
	case "left", "right", "middle":
	default:
		return a, Err(ReasonInvalidParams, "button must be left, right or middle")
	}
	if a.Count == 0 {
		a.Count = 1
	}
	if a.Count < 1 || a.Count > 2 {
		return a, Err(ReasonInvalidParams, "count must be 1 or 2")
	}
	if err := validateSnapshotArg(a.SnapshotDigest); err != nil {
		return a, err
	}
	return a, nil
}

func ParseTypeTextArgs(raw map[string]any) (TypeTextArgs, error) {
	var a TypeTextArgs
	if err := DecodeStrictArgs(raw, &a); err != nil {
		return a, err
	}
	if _, err := ParseWindowID(a.WindowID); err != nil {
		return a, Err(ReasonInvalidParams, err.Error())
	}
	if err := ValidateText(a.Text); err != nil {
		return a, Err(ReasonTextRejected, err.Error())
	}
	if err := validateSnapshotArg(a.SnapshotDigest); err != nil {
		return a, err
	}
	return a, nil
}

func validateSnapshotArg(s string) error {
	if s == "" {
		return nil
	}
	norm := strings.ToLower(strings.TrimSpace(s))
	if !hashPattern.MatchString(norm) {
		return Err(ReasonInvalidParams, "snapshot_digest must be sha256:<64 hex>")
	}
	return nil
}

func truncateDetail(s string) string {
	if len(s) > 160 {
		return s[:160]
	}
	return s
}

var errNoWindow = errors.New("window not found")
