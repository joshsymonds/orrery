package brief_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/brief"
)

func vocabulary() map[string][]string {
	return map[string][]string{
		"Director":    {"done", "blocked"},
		"Engineer":    {"ready", "blocked"},
		"Implementer": {"done", "blocked"},
		"Reviewer":    {"accepted", "changes_requested", "inconclusive"},
		"Shipper":     {"released", "blocked"},
	}
}

func TestSchemaIsClosed(t *testing.T) {
	for role, statuses := range vocabulary() {
		enum := make([]any, 0, len(statuses))
		for _, status := range statuses {
			enum = append(enum, status)
		}
		want := map[string]any{
			"type": "object",
			"properties": map[string]any{
				"status":  map[string]any{"type": "string", "enum": enum},
				"summary": map[string]any{"type": "string"},
			},
			"required": []any{"status", "summary"}, "additionalProperties": false,
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(brief.Schema(role)), &got); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s schema %q: %v", role, brief.Schema(role), err)
		}
	}
	for _, role := range []string{"", "engineer", "Planner"} {
		if got := brief.Schema(role); got != "" {
			t.Errorf("%q has schema %s", role, got)
		}
	}
}

func TestParseKeepsTheAuthorsWords(t *testing.T) {
	for role, statuses := range vocabulary() {
		for _, want := range statuses {
			for _, words := range []string{"Done.", "Done. Is it sufficient?", "I don't know.", "", "  two\nlines\u00e9 "} {
				raw, err := json.Marshal(map[string]string{"status": want, "summary": words})
				if err != nil {
					t.Fatal(err)
				}
				status, summary, err := brief.Parse(role, " "+string(raw)+"\n")
				if err != nil || status != want || summary != words {
					t.Errorf("%s %s: got %q %q %v", role, raw, status, summary, err)
				}
			}
		}
	}
}

func TestParseRefusesMalformedReturns(t *testing.T) {
	for name, test := range map[string]struct{ role, raw, names string }{
		"empty":             {"Implementer", ``, "JSON"},
		"prose":             {"Implementer", `Done.`, "JSON"},
		"fenced":            {"Implementer", "```json\n{\"status\":\"done\",\"summary\":\"x\"}\n```", "JSON"},
		"truncated":         {"Implementer", `{"status":"done","summary":"x"`, "JSON"},
		"null":              {"Implementer", `null`, "status"},
		"array":             {"Implementer", `["done","x"]`, "object"},
		"trailing value":    {"Implementer", `{"status":"done","summary":"x"} {}`, "after"},
		"duplicate status":  {"Reviewer", `{"status":"changes_requested","summary":"x","status":"accepted"}`, "duplicate"},
		"duplicate summary": {"Reviewer", `{"status":"accepted","summary":"x","summary":"y"}`, "duplicate"},
		"escaped duplicate": {"Reviewer", `{"status":"inconclusive","summary":"x","\u0073tatus":"accepted"}`, "duplicate"},
		"extra":             {"Engineer", `{"status":"ready","summary":"x","commit":"abc"}`, "commit"},
		"other case":        {"Engineer", `{"Status":"ready","summary":"x"}`, "Status"},
		"missing status":    {"Implementer", `{"summary":"x"}`, "status is missing"},
		"missing summary":   {"Implementer", `{"status":"done"}`, "summary is missing"},
		"null summary":      {"Implementer", `{"status":"done","summary":null}`, "summary is missing"},
		"numeric summary":   {"Implementer", `{"status":"done","summary":3}`, "summary"},
		"object status":     {"Implementer", `{"status":{"value":"done"},"summary":"x"}`, "status"},
		"other":             {"Implementer", `{"status":"other","summary":"x"}`, `"other"`},
		"upper status":      {"Implementer", `{"status":"DONE","summary":"x"}`, `"DONE"`},
		"another role's":    {"Implementer", `{"status":"accepted","summary":"x"}`, `"accepted"`},
		"self review":       {"Engineer", `{"status":"accepted","summary":"x"}`, `"accepted"`},
		"ship without tool": {"Director", `{"status":"released","summary":"x"}`, `"released"`},
		"invalid text":      {"Implementer", "{\"status\":\"done\",\"summary\":\"\xff\"}", "UTF-8"},
		"unknown role":      {"Planner", `{"status":"done","summary":"x"}`, "Planner"},
		"role case":         {"implementer", `{"status":"done","summary":"x"}`, "implementer"},
	} {
		t.Run(name, func(t *testing.T) {
			status, summary, err := brief.Parse(test.role, test.raw)
			if err == nil || status != "" || summary != "" {
				t.Fatalf("accepted %s as %q %q", test.raw, status, summary)
			}
			if !strings.Contains(err.Error(), test.names) {
				t.Errorf("error does not name %q: %v", test.names, err)
			}
			// The error is the correction the author reads, so it says what a valid return is.
			for _, valid := range vocabulary()[test.role] {
				if !strings.Contains(err.Error(), valid) || !strings.Contains(err.Error(), "summary") {
					t.Errorf("error does not give the valid form: %v", err)
				}
			}
		})
	}
	_, _, err := brief.Parse("Engineer", `{"status":"`+strings.Repeat("x", 100000)+`","summary":""}`)
	if err == nil || len(err.Error()) > 1000 {
		t.Error("the correction repeats an oversized status")
	}
}

func TestDefaultProfile(t *testing.T) {
	for role, want := range map[string]string{
		"Director": "astra-high", "Engineer": "astra-high", "Implementer": "astra-medium", "Reviewer": "astra-high",
		"Shipper": "", "reviewer": "", "Planner": "",
	} {
		if got := brief.DefaultProfile(role); got != want {
			t.Errorf("%q defaults to %q, want %q", role, got, want)
		}
	}
}
