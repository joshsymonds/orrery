package stepmcp

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// TestAudienceIsOfferedWhereItCanBeDecided checks which roles see the audience action, and that its closed schema holds
// only what each of them can supply. The controller checks the request itself.
func TestAudienceIsOfferedWhereItCanBeDecided(t *testing.T) {
	t.Parallel()
	member := []string{"destinations", "offline", "reason", "state", "target"}
	for role, want := range map[string][]string{
		"":            nil,
		"Director":    {"members", "observed", "ownerInstruction", "source"},
		"Shipper":     {"members", "observed", "source"},
		"Engineer":    nil,
		"Implementer": nil,
		"Reviewer":    nil,
		"Specialist":  nil,
		"discovery":   nil,
		"decision":    nil,
	} {
		raw, err := requestSchema(&v1.ActRequest{}, role)
		if err != nil {
			t.Fatal(err)
		}
		var act struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err = json.Unmarshal(raw, &act); err != nil {
			t.Fatal(err)
		}
		offer, ok := act.Properties["audience"]
		if ok != (want != nil) {
			t.Errorf("%q is offered the audience: %t", role, ok)
		}
		if !ok {
			continue
		}
		type object struct {
			Closed     *bool                      `json:"additionalProperties"`
			Required   []string                   `json:"required"`
			Properties map[string]json.RawMessage `json:"properties"`
		}
		var decision object
		if err = json.Unmarshal(offer, &decision); err != nil {
			t.Fatal(err)
		}
		var list struct{ Items object }
		if err = json.Unmarshal(decision.Properties["members"], &list); err != nil {
			t.Fatal(err)
		}
		check := func(name string, o object, fields, required []string) {
			if o.Closed == nil || *o.Closed || !slices.Equal(slices.Sorted(maps.Keys(o.Properties)), fields) ||
				!slices.Equal(o.Required, required) {
				t.Errorf(
					"%s offers %s %v and requires %v",
					role,
					name,
					slices.Sorted(maps.Keys(o.Properties)),
					o.Required,
				)
			}
		}
		check("a decision with", decision, want, []string{"source", "members"})
		check("a member with", list.Items, member, []string{"target", "state"})
		without := len(raw) - len(offer) - len(`,"audience":`)
		t.Logf("%s: delivery_act takes %d bytes, of which the audience takes %d", role, len(raw), len(raw)-without)
	}
}
