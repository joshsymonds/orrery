package enginehost

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRulingMemoryGrantLookup(t *testing.T) {
	t.Parallel()

	const grant = "synthetic-\"grant\\path\n\x01"
	var ex ExceptionalRun
	ex.Run.Grant = grant
	ex.RulingsMore = 1
	text := strings.Join(RulingLines(ex), "\n")
	_, rest, ok := strings.Cut(text, "command_metrics with ")
	if !ok {
		t.Fatalf("missing command_metrics call in %q", text)
	}
	args := strings.TrimSuffix(rest, " reads them.")
	t.Logf("command_metrics %s", args)
	var got map[string]string
	if err := json.Unmarshal([]byte(args), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["grant"] != grant {
		t.Fatalf("got %q, want only grant %q", got, grant)
	}
}
