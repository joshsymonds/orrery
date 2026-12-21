package stage

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
)

// steelmanReturnError returns what the embedded steelman schema says of the return ret: nil when it accepts it.
func steelmanReturnError(t *testing.T, offer, ret string) error {
	t.Helper()
	var schema jsonschema.Schema
	if err := json.Unmarshal([]byte(offer), &schema); err != nil {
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

func TestSteelmanReturnServedSchemaAcceptsNewFields(t *testing.T) {
	t.Parallel()
	start, err := SteelmanClosureStart(stageRoleHome(t, "steelman"), "/repo", "packet", "S1")
	if err != nil {
		t.Fatal(err)
	}
	const finding = `{"status":"done","verdict":"REVISE","evidence_and_coverage":"read source",` +
		`"strongest_case":"case","strongest_alternative":"alternative",` +
		`"findings":[{"contract":"R1","impact":"i","evidence":"e","change":"c",` +
		`"affects":[{"contract":"contract-a","row":"R1"}]}]}`
	const concern = `{"status":"done","verdict":"STILL_OPEN","evidence_and_coverage":"read revision",` +
		`"ledger":[{"id":"S1","word":"not_satisfied","note":"n"}],` +
		`"concerns":[{"contract":"R1","text":"t","evidence":"e","change":"c",` +
		`"affects":[{"contract":"contract-a","row":"P1"}]}],"not_inspected":"retry","asks_for":"check R1"}`
	for _, tc := range []struct{ schema, good, bad string }{
		{steelmanSchema, finding, concern}, {start.Schema, concern, finding},
		{start.Schema, concern, strings.Replace(concern, "S1", "S2", 1)},
		{start.Schema, concern, strings.Replace(concern, `"text":"t"`, `"text":"t","id":"C1"`, 1)},
		{start.Schema, concern, strings.Replace(concern, `"evidence":"e",`, "", 1)},
		{steelmanSchema, finding, strings.Replace(finding, `,"row":"R1"`, "", 1)},
		{start.Schema, concern, strings.Replace(concern, `"row":"P1"`, `"row":"P1","x":1`, 1)},
	} {
		if err := steelmanReturnError(t, tc.schema, tc.good); err != nil {
			t.Fatalf("valid return: %v", err)
		}
		if err := steelmanReturnError(t, tc.schema, tc.bad); err == nil {
			t.Errorf("schema accepted %s", tc.bad)
		}
	}
}

// TestSteelmanReturnServedRoleTextNamesEachField checks that the steelman role text asks for each field the return
// gained: not_inspected and blocked_on in every pass, affects on each finding and concern, and closure's asks_for and a
// concern's evidence and change.
func TestSteelmanReturnServedRoleTextNamesEachField(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"not_inspected", "blocked_on", "affects", "asks_for", "evidence", "change"} {
		if !strings.Contains(steelmanContract+discoveryContract+closureContract, "`"+field+"`") {
			t.Errorf("steelman role text does not name `%s`", field)
		}
	}
	discovery := discoveryContract
	if !strings.Contains(discovery, "`affects`") {
		t.Errorf("discovery section does not name the affected rows of a finding as `affects`")
	}
	closure := closureContract
	for _, field := range []string{"asks_for", "evidence", "change", "affects"} {
		if !strings.Contains(closure, "`"+field+"`") {
			t.Errorf("closure section does not name `%s`", field)
		}
	}
}
