package brief

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// maxQuoted bounds how much of a refused status its correction repeats, in bytes.
const maxQuoted = 80

// Schema returns the closed JSON schema of role's return: a status from the role's own words and a summary. It is
// empty when role is not a delivery role.
func Schema(role string) string {
	words := statuses(role)
	if words == nil {
		return ""
	}
	return `{"type":"object","properties":{"status":{"type":"string","enum":["` + strings.Join(words, `","`) +
		`"]},"summary":{"type":"string"}},"required":["status","summary"],"additionalProperties":false}`
}

// Parse reads role's return and keeps the summary as written, however unhelpful it is. An error is a correction the
// author can act on: it names the fault and the valid form. It comes with no status, so a malformed return never
// passes for an outcome.
func Parse(role, raw string) (status, summary string, err error) {
	words := statuses(role)
	if words == nil {
		return "", "", fmt.Errorf("%q is not a delivery role", clip(role, maxQuoted))
	}
	// Pointers tell a missing or null field from an empty one. This decoder also refuses a repeated or unknown name,
	// a name in another case, invalid UTF-8 and a second value.
	var fields struct {
		Status  *string `json:"status"`
		Summary *string `json:"summary"`
	}
	if err = json.Unmarshal([]byte(raw), &fields, json.RejectUnknownMembers(true)); err == nil {
		switch {
		case fields.Status == nil:
			err = errors.New("status is missing")
		case fields.Summary == nil:
			err = errors.New("summary is missing")
		case !slices.Contains(words, *fields.Status):
			err = fmt.Errorf("status %q is not one of them", clip(*fields.Status, maxQuoted))
		}
	}
	if err != nil {
		return "", "", fmt.Errorf(`return one JSON object with only "status" (%s) and a string "summary": %w`,
			strings.Join(words, ", "), err)
	}
	return *fields.Status, *fields.Summary, nil
}
