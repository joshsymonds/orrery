package stage

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
)

// steelmanReturnError returns what the embedded steelman schema says of the return ret: nil when it accepts it.
func steelmanReturnError(t *testing.T, ret string) error {
	t.Helper()
	var schema jsonschema.Schema
	if err := json.Unmarshal([]byte(steelmanSchema), &schema); err != nil {
		t.Fatalf("steelman schema is not a schema: %v", err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve steelman schema: %v", err)
	}
	var instance any
	if err := json.Unmarshal([]byte(ret), &instance); err != nil {
		t.Fatalf("return %s is not JSON: %v", ret, err)
	}
	return resolved.Validate(instance)
}

// steelmanReturnWithNewFields is a closure return that holds every field the schema gained: the findings' and the
// concerns' affected rows, a concern's evidence and change, and the pass's not_inspected, asks_for and blocked_on.
const steelmanReturnWithNewFields = `{"status":"done","pass":"closure","verdict":"REVISE",` +
	`"findings":[{"id":"S1","contract":"contract-a","impact":"i","evidence":"e","change":"c",` +
	`"affects":[{"contract":"contract-a","row":"R1"}]}],` +
	`"ledger":[{"id":"S1","word":"not_satisfied","note":"n"}],` +
	`"concerns":[{"id":"C1","contract":"contract-a","text":"t","evidence":"e","change":"c",` +
	`"affects":[{"contract":"contract-a","row":"P1"}]}],` +
	`"not_inspected":"the retry path","asks_for":"revise R1","blocked_on":"",` +
	`"evidence_and_coverage":"read the revision"}`

// TestSteelmanReturnServedSchemaAcceptsNewFields checks that the embedded steelman schema accepts a return with every
// field it gained, and refuses an affected row that lacks its contract or its row.
func TestSteelmanReturnServedSchemaAcceptsNewFields(t *testing.T) {
	t.Parallel()
	if err := steelmanReturnError(t, steelmanReturnWithNewFields); err != nil {
		t.Fatalf("schema refused a return with the new fields: %v", err)
	}
	for _, ret := range []string{
		`{"status":"done","pass":"discovery","verdict":"REVISE","evidence_and_coverage":"e",` +
			`"findings":[{"id":"S1","contract":"R1","impact":"i","evidence":"e","change":"c",` +
			`"affects":[{"contract":"contract-a"}]}]}`,
		`{"status":"done","pass":"closure","verdict":"REVISE","evidence_and_coverage":"e",` +
			`"concerns":[{"id":"C1","contract":"R1","text":"t","affects":[{"contract":"contract-a","row":"R1","x":1}]}]}`,
	} {
		if err := steelmanReturnError(t, ret); err == nil {
			t.Errorf("schema accepted %s, want a refusal", ret)
		}
	}
}

// steelmanSection returns the text of the steelman role file from the heading first up to the heading next.
func steelmanSection(t *testing.T, first, next string) string {
	t.Helper()
	start := strings.Index(steelmanContract, first)
	end := strings.Index(steelmanContract, next)
	if start < 0 || end < start {
		t.Fatalf("steelman role text has no section from %q to %q", first, next)
	}
	return steelmanContract[start:end]
}

// TestSteelmanReturnServedRoleTextNamesEachField checks that the steelman role text asks for each field the return
// gained: not_inspected and blocked_on in every pass, affects on each finding and concern, and closure's asks_for and a
// concern's evidence and change.
func TestSteelmanReturnServedRoleTextNamesEachField(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"not_inspected", "blocked_on", "affects", "asks_for", "evidence", "change"} {
		if !strings.Contains(steelmanContract, "`"+field+"`") {
			t.Errorf("steelman role text does not name `%s`", field)
		}
	}
	discovery := steelmanSection(t, "## Discovery", "## The frozen ledger")
	if !strings.Contains(discovery, "`affects`") {
		t.Errorf("discovery section does not name the affected rows of a finding as `affects`")
	}
	closure := steelmanSection(t, "## Closure", "## Passes and decisions")
	for _, field := range []string{"asks_for", "evidence", "change", "affects"} {
		if !strings.Contains(closure, "`"+field+"`") {
			t.Errorf("closure section does not name `%s`", field)
		}
	}
}
