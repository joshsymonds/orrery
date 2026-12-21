package stage

import (
	"encoding/json"
	"strings"
	"testing"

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
		{closure, []string{"pass", "strongest_case", "strongest_alternative", "findings"}, "NEEDS_DECISION"},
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
