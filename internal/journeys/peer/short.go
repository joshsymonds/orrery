package peer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

const judgeRole = "step-judge"
const purposeRole = "purpose"
const titleRole = "title"
const headlineRole = "headline"
const summaryField = "summary"
const whyField = "why"
const successSubtype = "success"
const resultType = "result"

func option(args []string, name string) string {
	if i := slices.Index(args, name); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

// ShortRole recognizes the daemon's one-shot structured calls by the
// requested result shape. Never depend on prose or answer unknown schemas.
func ShortRole(args []string) string {
	if option(args, "--output-format") != "json" {
		return ""
	}
	var schema struct {
		Required []string `json:"required"`
	}
	if err := json.Unmarshal([]byte(option(args, "--json-schema")), &schema); err != nil {
		return ""
	}
	slices.Sort(schema.Required)
	switch strings.Join(schema.Required, ",") {
	case "reason,verdict":
		return judgeRole
	case purposeRole:
		return purposeRole
	case titleRole:
		return titleRole
	case "headline,summary":
		return headlineRole
	case "closed,why":
		return "closure"
	case whyField:
		return "epic-report"
	case summaryField:
		return "epic-summary"
	}
	return ""
}

// Short reads the actual input before reporting the turn and printing a
// structured reply to the daemon's one-shot Claude adapter.
func Short(ctx context.Context, args []string, in io.Reader, out io.Writer, record func(Request) error) error {
	role := ShortRole(args)
	var result map[string]any
	switch role {
	case judgeRole:
		result = map[string]any{"verdict": "met", "reason": "The requested action is recorded."}
	case purposeRole:
		result = map[string]any{purposeRole: "Check the greeting."}
	case titleRole:
		result = map[string]any{titleRole: "Private greeting"}
	case headlineRole:
		result = map[string]any{headlineRole: "Greeting", summaryField: "A local greeting."}
	case "closure":
		result = map[string]any{"closed": false, whyField: "The owner has not ended this conversation."}
	case "epic-report":
		result = map[string]any{whyField: "The greeting change shipped after review and verification."}
	case "epic-summary":
		result = map[string]any{summaryField: "Deliver the private greeting."}
	default:
		return errors.New("unrecognized structured role")
	}
	buf, readErr := io.ReadAll(in)
	if readErr != nil || len(buf) == 0 || ctx.Err() != nil {
		return errors.New("missing structured input")
	}
	if err := record(
		Request{Harness: "claude", Model: option(args, "--model"), Session: role, Args: args, Prompt: string(buf)},
	); err != nil {
		return err
	}
	if err := json.NewEncoder(out).
		Encode(map[string]any{"type": resultType, "subtype": successSubtype, keyIsError: false, "structured_output": result}); err != nil {
		return fmt.Errorf("structured output: %w", err)
	}
	return nil
}
