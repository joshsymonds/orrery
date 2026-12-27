package delivery

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/rollout"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

const definedDestination = `{"stages":[{"name":"local","destinations":[{"path":"/srv/app","publisher":"local-executable"}]}]`

// A policy that says something Orrery would not do is refused as a whole.
func TestPolicyRefusals(t *testing.T) {
	for name, c := range map[string]struct{ policy, want string }{
		"empty command":    {`{"local":[" "]}`, "give each local check a command"},
		"unknown setting":  {`{"holdSeconds":600}`, "holdSeconds"},
		"pinned target":    {`{"stages":[{"destinations":[{"path":"/srv/app","expect":"absent"}]}]}`, "leave expect out"},
		"one path twice":   {`{"stages":[{"destinations":[{"path":"/srv/app"},{"id":"b","path":"/srv/app"}]}]}`, "one path of its own"},
		"no path":          {`{"stages":[{"destinations":[{"id":"b"}]}]}`, "one path of its own"},
		"hosted unnamed":   {`{"hosted":[{"command":"true"}]}`, "its own ID"},
		"silent signer":    {`{"integrator":{"timeoutSeconds":60}}`, "give the integrator a command"},
		"endless signer":   {`{"integrator":{"command":["sign"]}}`, "positive timeoutSeconds"},
		"build of nothing": {`{"artifact":{"build":"make"}}`, "name the configuration"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parsePolicy([]byte(c.policy)); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
		})
	}
}

// A project without interface checks cannot establish that a combination
// works, so its batches hold one entry whatever limit it or its owner states.
func TestPolicyLimitNeedsInterfaceChecks(t *testing.T) {
	for policy, ceiling := range map[string]int{
		definedDestination + `,"limit":3}`: 1,
		definedDestination + `,"limit":3,"interface":[{"id":"both","command":"./both","assertion":"Both work"}]}`: 0,
	} {
		p, err := parsePolicy([]byte(policy))
		if err != nil {
			t.Fatal(err)
		}
		if got := p.timing("/srv/app"); got.Limit != 3 || got.Ceiling != ceiling ||
			got.Publisher != rollout.LocalExecutable {
			t.Errorf("%s gives %+v, want the ceiling %d", policy, got, ceiling)
		}
		if got := p.timing("/srv/other"); got.Publisher != "" {
			t.Errorf("an undefined destination got publisher %q", got.Publisher)
		}
	}
}

// This repository's own policy leaves hosted CI beside a rollout.
func TestProjectPolicy(t *testing.T) {
	data, err := os.ReadFile("../../" + policyFile)
	if err != nil {
		t.Fatal(err)
	}
	p, err := parsePolicy(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Hosted) != 1 || p.Hosted[0].ID != "ci" {
		t.Fatalf("want hosted CI outside the release prerequisites: %+v", p.Hosted)
	}
	if _, err = os.Stat("../../" + p.Hosted[0].Command); err != nil {
		t.Fatal(err)
	}
}

// The example in the guide is a policy that Orrery accepts and can plan.
func TestDocumentedPolicy(t *testing.T) {
	guide, err := os.ReadFile("../../docs/delivery/shipping.md")
	if err != nil {
		t.Fatal(err)
	}
	_, example, _ := strings.Cut(string(guide), "```json\n")
	example, _, _ = strings.Cut(example, "```")
	p, err := parsePolicy([]byte(example))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := p.plan("fixed", []string{"/srv/canary/app"})
	if err != nil || len(plan.Stages) != 1 || p.timing("/srv/canary/app").Limit != 3 {
		t.Fatalf("the example should define one stage and batches of three: %v %v", plan, err)
	}
}

// The owner's list leaves out the lane's own records and nothing else.
func TestListOwnersDesigns(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "private")
	storetest.Seed(t, file)
	db, err := store.Open(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	c := New(db, nil, dir, "local", slog.Default(), nil)
	combination := (&lane{ShippingLane: &v1.ShippingLane{Repository: "/repo"}}).batchID("/bin/app", "batch-1")
	for _, id := range []string{"ship-notes", combination, laneID("/repo"), artifactPrefix + "key"} {
		if failure := db.SaveDeliveryVersion(
			t.Context(), store.DeliveryRecord{ID: id, Version: 1}, nil, nil,
		); failure != nil {
			t.Fatal(failure)
		}
	}
	out, err := c.list(t.Context())
	if err != nil || !slices.Equal(out.Msg.Designs, []string{"ship-notes"}) {
		t.Fatalf("want only the owner's Design: %v %v", out.Msg.GetDesigns(), err)
	}
}
