package delivery

import (
	"os"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/rollout"
)

const definedDestination = `{"stages":[{"name":"local","destinations":[{"path":"/srv/app","publisher":"local-executable"}]}]`

// A policy that says something Orrery would not do is refused as a whole.
func TestPolicyRefusals(t *testing.T) {
	for name, c := range map[string]struct{ policy, want string }{
		"unknown setting":  {`{"holdSeconds":600}`, "holdSeconds"},
		"pinned target":    {`{"stages":[{"destinations":[{"path":"/srv/app","expect":"absent"}]}]}`, "leave expect out"},
		"one path twice":   {`{"stages":[{"destinations":[{"path":"/srv/app"},{"id":"b","path":"/srv/app"}]}]}`, "one path of its own"},
		"no path":          {`{"stages":[{"destinations":[{"id":"b"}]}]}`, "one path of its own"},
		"hosted unnamed":   {`{"hosted":[{"command":"true"}]}`, "its own ID"},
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
// works, so its batches hold one entry whatever limit it states.
func TestPolicyLimitNeedsInterfaceChecks(t *testing.T) {
	for policy, want := range map[string]int{
		definedDestination + `,"limit":3}`: 1,
		definedDestination + `,"limit":3,"interface":[{"id":"both","command":"./both","assertion":"Both work"}]}`: 3,
	} {
		p, err := parsePolicy([]byte(policy))
		if err != nil {
			t.Fatal(err)
		}
		if got := p.timing("/srv/app"); got.Limit != want || got.Publisher != rollout.LocalExecutable {
			t.Errorf("%s gives limit %d and publisher %q, want %d", policy, got.Limit, got.Publisher, want)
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
