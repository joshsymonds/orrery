package delivery

import (
	"context"
	"encoding/json"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/vada/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/vada/internal/fleettest"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	wire "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
)

// A preference alone leaves both grants in force. One mixed answer must
// narrow private work on both command paths without excluding public work.
func TestRepositoryPrivateOnboarding(t *testing.T) {
	f := newCaptureFixture(t)
	ctx := t.Context()
	var transfers atomic.Int32
	var replaced atomic.Bool
	run := func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		if q.GetRequest().GetProfile().GetValues()["EXAMPLE_VALUE"] != "" {
			transfers.Add(1)
		}
		answer, err := idleNode(ctx, root, scope, q)
		if answer.GetSample() != nil && replaced.Load() {
			answer.Sample.Root = "replacement"
		}
		return answer, err
	}
	f.scheduledHost(t, fleettest.Options{RunCommand: run},
		&v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192},
		&v1.FleetHost{Name: "workstation", Cpus: 4, MemoryMib: 8192})
	// The predecessor retained the enrolled root in the roster but had
	// no membership digest in the scheduling ledger.
	for _, status := range schedulerSnapshot(t, f.Controller).Hosts {
		if status.Host.ID == "workstation" {
			status.Host.Membership = ""
			if err := f.ledger.SetHost(ctx, status.Host); err != nil {
				t.Fatal(err)
			}
		}
	}
	s := f.state(t)
	recipe := s.Environment.Recipe
	recipe.CommandHosts = []string{"builder", "workstation"}
	recipe.BindingHosts = slices.Clone(recipe.CommandHosts)
	for _, h := range recipe.Scheduling.Hosts {
		h.Bindings = true
	}
	recipe.Export = []string{"EXAMPLE_VALUE"}
	recipe.Bindings = map[string]string{"EXAMPLE_VALUE": "fixture"}
	if err := f.configure(ctx, s, recipe, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	direct := func(id, host, refusal string) {
		t.Helper()
		before := transfers.Load()
		o, err := f.capture(ctx, f.Controller, engineer, id, &v1.Capture{
			Host: host, Argv: []string{"sh", "-ec", `test -n "$EXAMPLE_VALUE"`},
		})
		if refusal == "" {
			if err != nil || o == nil || o.ExitCode == nil || o.GetExitCode() != 0 || transfers.Load() == before {
				t.Fatalf("expected private command on %s: %v %v", host, o, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), refusal) || transfers.Load() != before {
			t.Errorf("expected private inputs withheld from %s: %v %v", host, o, err)
		}
	}
	direct("prior", "builder", "")
	const words = "Prefer workstation for this project. Keep private inputs there. Deliver to west by default."
	const preference = `{"action":"prefer","host":"workstation","privateOnly":true,"intent":`
	f.Scheduler = scriptedScheduling(preference + stringQuoted(words) + `}`)
	f.ShipperChat = chatScript(func(string) string {
		edit := shipEdit("defaults", "", words, `{"destinations":["west"],"mandate":true}`)
		return strings.TrimSuffix(edit, "}") + `,"scheduling":true}`
	})
	reply, _, err := f.shipperTurn(ctx, f.repo, "both", words, "[]")
	if err != nil {
		t.Fatal(err)
	}
	steps := f.steps
	f.Controller = f.restarted()
	f.steps = steps
	// Recover the same decision without either interpreter.
	replayed, _, err := f.shipperTurn(ctx, f.repo, "both", words, "[]")
	if err != nil || !strings.Contains(replayed, "west") {
		t.Fatal("lost mixed reply", replayed, err)
	}
	status, err := f.schedulerReadback(ctx, f.schedulerProjects(ctx), schedulerDecision{})
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range []string{reply, replayed, status} {
		lower := strings.ToLower(view)
		if !strings.Contains(lower, "private") || !strings.Contains(lower, "workstation") ||
			!strings.Contains(lower, "direct and scheduled commands") || !strings.Contains(lower, "existing grants") ||
			strings.Contains(lower, "direct commands and sessions are unaffected") {
			t.Errorf("missing or contradictory private input scope: %s", view)
		}
	}
	direct("restricted", "builder", "restricted private inputs")
	replaced.Store(true)
	direct("replaced", "workstation", "not the enrolled target")
	replaced.Store(false)
	direct("permitted", "workstation", "")
	project := projectOf(s.Environment)
	checkPrivatePlacement(t, f.Controller, project, sourceKey(s.Environment))
	defaults, err := f.readRepository(ctx, project)
	if err != nil || defaults.Version != 1 || !defaults.Policy.Mandate ||
		!slices.Equal(defaults.Policy.Destinations, []string{"west"}) ||
		!strings.Contains(reply, "west") {
		t.Fatal(reply, defaults, err)
	}
}

func checkPrivatePlacement(t *testing.T, c *Controller, project, source string) {
	t.Helper()
	ctx := t.Context()
	if err := c.syncGrants(ctx, schedulerSnapshot(t, c)); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"builder", "workstation"} {
		if err := c.observeHost(ctx, host); err != nil {
			t.Fatal(err)
		}
	}
	for _, h := range schedulerSnapshot(t, c).Hosts {
		if h.Host.ID == "workstation" && !slices.Contains(h.Owner.Preferred, project) {
			t.Error("missing workstation preference")
		}
	}
	for _, id := range []string{"workstation", "builder", "public"} {
		q := fleet.Request{ID: id, Project: project, Platform: runtime.GOOS + "/" + runtime.GOARCH,
			Need: fleet.Resources{MilliCPU: 1000, Memory: 512 << 20}, Limit: time.Minute,
			Hosts: []string{id}, Trust: []string{bindingTrust(source)}}
		if id == "public" {
			q.Hosts, q.Trust = []string{"builder"}, nil
		}
		if err := c.ledger.Enqueue(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	round, err := c.ledger.Schedule(ctx)
	if err != nil || len(round.Decisions) != 3 {
		t.Fatal(round, err)
	}
	for _, d := range round.Decisions {
		want := fleet.ActionStart
		if d.Request == "builder" {
			want = fleet.ActionBlocked
		}
		if d.Action != want {
			t.Errorf("placement %s, want %s: %+v", d.Request, want, d)
		}
	}
}

func TestRepositoryPrivateRestriction(t *testing.T) {
	y := newYard(t)
	y.agree()
	ctx := t.Context()
	other := schedulerBuilder()
	other.ID = "second"
	for _, host := range []fleet.Host{schedulerBuilder(), other} {
		if err := y.ledger.SetHost(ctx, host); err != nil {
			t.Fatal(err)
		}
	}
	id, err := y.localRepositoryID(ctx, y.repo)
	if err != nil {
		t.Fatal(err)
	}
	const words = "Prefer builder. Keep private inputs there. Deliver to west by default"
	answer, err := json.Marshal(
		schedulerIntent{Action: preferProject, Host: "builder", Intent: words, PrivateOnly: true},
	)
	if err != nil {
		t.Fatal(err)
	}
	y.Scheduler = scriptedScheduling(string(answer))
	reply, _ := y.chat(
		"private",
		words,
		"[]",
		mixedEdit("defaults", "", words, `{"destinations":["west"],"mandate":true}`),
	)
	rule := schedulerSnapshot(t, y.Controller).PrivateHosts[id]
	if rule.Host != "builder" || !strings.Contains(reply, "Private inputs only on builder") ||
		!strings.Contains(reply, "west") {
		t.Fatal(rule, reply)
	}
	y.Controller = y.restarted()
	if y.checkPrivateHost(ctx, id, "second") == nil || y.checkPrivateHost(ctx, id, "builder") != nil {
		t.Fatal("private input restriction lost after restart")
	}
	const newer = "Prefer second and keep private inputs there"
	y.Scheduler = scriptedScheduling(
		`{"action":"prefer","host":"second","privateOnly":true,"intent":` + stringQuoted(newer) + `}`,
	)
	reply, _ = y.chat("newer", newer, "[]", mixedEdit("schedule", "", newer, ""))
	y.chat("private", words, "[]", "")
	if got := schedulerSnapshot(t, y.Controller).PrivateHosts[id]; got.Host != "second" || got.Message == rule.Message {
		t.Fatal("older replay or missing predecessor", got, reply)
	}
}
