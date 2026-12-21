package stage

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestDesignOffersOnlyAssignedWork(t *testing.T) {
	t.Parallel()
	env := stageRoleHome(t, "scout", "steelman")
	discovery, err := SteelmanStart(env, "/repo", "test packet")
	if err != nil {
		t.Fatal(err)
	}
	closure, err := SteelmanClosureStart(env, "/repo", "test packet")
	if err != nil {
		t.Fatal(err)
	}
	scout, err := ScoutStart(env, "/repo", "sha", "source", "question")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		start     enginehost.StepStart
		absent    []string
		unrelated string
	}{
		{scout, []string{"checkout"}, "**Checkout:**"},
		{discovery, []string{"pass", "ledger", "concerns", "asks_for"}, "STILL_OPEN"},
		{closure, []string{"ledger", "pass", "strongest_case", "strongest_alternative", "findings"}, "NEEDS_DECISION"},
	} {
		var offer struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal([]byte(tc.start.Schema), &offer); err != nil {
			t.Fatal(err)
		}
		for _, key := range tc.absent {
			if offer.Properties[key] != nil {
				t.Errorf("%s offers %s", tc.start.Role, key)
			}
		}
		if strings.Contains(tc.start.Prompt, tc.unrelated) {
			t.Errorf("prompt still requests %s", tc.unrelated)
		}
		if tc.start.Purpose == "" || tc.start.ReturnCheck != nil || tc.start.Unjudged {
			t.Errorf("%s needs a known purpose and independent judge", tc.start.Role)
		}
	}
}

func TestDesignRejectedRoundIsNotAPass(t *testing.T) {
	t.Parallel()
	row := store.StepRow{
		Schema: steelmanSchema, Role: "steelman", End: "checks_failed",
		Result: `{"status":"done","verdict":"READY","asks_for":"no"}`,
		Checks: []store.StepCheck{{Round: 1, Name: "schema", OK: false}},
	}
	if _, counted, err := passOf(row); err != nil || counted {
		t.Errorf("invalid round counts: %v %v", counted, err)
	}
	row.Schema = `{"title":"Steelman return"}`
	if _, counted, err := passOf(row); err != nil || !counted {
		t.Errorf("history reinterpreted: %v %v", counted, err)
	}
}

func checkPacketRefs(t *testing.T, raw, list string, ids ...any) {
	t.Helper()
	var offer jsonschema.Schema
	if err := json.Unmarshal([]byte(raw), &offer); err != nil {
		t.Fatal(err)
	}
	ref := offer.Properties[list].Items.Properties["affects"].Items.Properties["contract"]
	if !reflect.DeepEqual(ref.Enum, ids) {
		t.Errorf("%s offers %v, want packet members %v", list, ref.Enum, ids)
	}
}
