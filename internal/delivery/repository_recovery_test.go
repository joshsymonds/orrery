package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/vada/internal/store"
	"github.com/joshsymonds/vada/internal/waittest"
)

func projectThreadYard(t *testing.T) *yard {
	t.Helper()
	y := newSerialYard(t)
	y.agree()
	ctx := t.Context()
	if err := y.db.ApplyEngine(
		ctx,
		[]store.EngineOp{store.EngineAdd{ID: "session", Host: y.host, Dir: y.repo}},
		y.now(),
	); err != nil {
		t.Fatal(err)
	}
	return y
}

// The project prompt is durable, but neither model's decision is. A restart
// must not make a later fleet instruction the predecessor of this older edit.
func TestRepositoryInterruptedLimit(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name         string
		mixed, lower bool
	}{
		{"schedule", false, true},
		{"mixed", true, true},
		{"unrelated", true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			y := projectThreadYard(t)
			ctx := t.Context()
			project, err := y.localRepositoryID(ctx, y.repo)
			if err != nil {
				t.Fatal(err)
			}
			words := "Limit scheduling for this project to $10 total"
			action, details := "schedule", ""
			if test.mixed {
				words += " and deliver to west by default"
				action, details = "defaults", `{"destinations":["west"],"mandate":true}`
			}
			wait := heldChoice{make(chan context.Context, 1)}
			y.ShipperChat = wait
			const lower = "Limit scheduling for repo to $0 total"
			y.Scheduler = scriptedScheduling(
				`{"action":"limit","project":"repo","intent":` + stringQuoted(lower) + `,"total":"$0"}`,
			)
			web, phone, sender := threadClients(t, y, true)
			id := oneProject(t, web, localProject(y.repo), 1)
			if err = web.say(ctx, id, "older", words, 1); err != nil {
				t.Fatal(err)
			}
			guard, stop := waittest.Guard(t)
			defer stop()
			select {
			case <-wait.calls:
			case <-guard:
				t.Fatal("Shipper never received the project prompt")
			}
			if test.lower {
				if err = phone.say(ctx, schedulerID(), "newer", lower, 1); err != nil {
					t.Fatal(err)
				}
				if reply := phone.firstReply(t, schedulerID()); !strings.Contains(reply, "limit 0 micros") {
					t.Fatal(reply)
				}
			} else if err = y.ledger.SetHost(ctx, schedulerBuilder()); err != nil {
				t.Fatal(err)
			}
			before := schedulerSnapshot(t, y.Controller).ProjectLimits[project]
			sender.Close()
			y.Controller = y.restarted()
			y.ShipperChat = chatScript(func(string) string { return mixedEdit(action, "", words, details) })
			y.Scheduler = scriptedScheduling(`{"action":"limit","intent":` + stringQuoted(words) + `,"total":"$10"}`)
			_, reader, _ := threadClients(t, y, true)
			reply := reader.firstReply(t, id)
			got := schedulerSnapshot(t, y.Controller).ProjectLimits[project]
			if test.lower {
				if before.Message == "" || before.Total != 0 || got != before ||
					!strings.Contains(reply, "limit 0 micros") {
					t.Fatal("newer ceiling lost", before, got, reply)
				}
			} else if got.Total != 10_000_000 {
				t.Fatal("unchanged ceiling not applied", got, reply)
			}
			if test.mixed {
				p, failure := y.repositoryDefaults(ctx, y.repo)
				if failure != nil || !p.Mandate || !slices.Equal(p.Destinations, []string{"west"}) ||
					!strings.Contains(reply, "west") {
					t.Fatal("lost shipping half", p, reply, failure)
				}
			}
		})
	}
}

func (c threadClient) firstReply(t *testing.T, id string) string {
	t.Helper()
	watch := c.open(t, id)
	for {
		for _, item := range nextThread(t, watch).Items {
			if item.Kind == "reply" {
				return item.Text
			}
		}
	}
}

// A prompt from before project preconditions were recorded is still
// recoverable, but cannot authorize a new edit against today's policies.
func TestRepositoryUnplannedPrompt(t *testing.T) {
	t.Parallel()
	y := projectThreadYard(t)
	ctx := t.Context()
	const words = "Limit scheduling for this project to $10 total"
	y.ShipperChat = chatScript(func(string) string { return mixedEdit("schedule", "", words, "") })
	y.Scheduler = scriptedScheduling(`{"action":"limit","intent":` + stringQuoted(words) + `,"total":"$10"}`)
	web, _, _ := threadClients(t, y, true)
	id := oneProject(t, web, localProject(y.repo), 1)
	d, err := y.directory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = y.beginService(ctx, d, id, "old", words, "web"); err != nil {
		t.Fatal(err)
	}
	if err = web.say(ctx, id, "old", words, 1); err != nil {
		t.Fatal(err)
	}
	reply := web.firstReply(t, id)
	if len(schedulerSnapshot(t, y.Controller).ProjectLimits) != 0 || !strings.Contains(reply, "repeat") {
		t.Fatal(reply)
	}
}

// Interrupt the second model instead. Neither a preference nor a private
// restriction can move to a new membership or override a newer decision.
func TestRepositoryInterruptedPreferences(t *testing.T) {
	y := newYard(t)
	y.agree()
	ctx := t.Context()
	project, err := y.localRepositoryID(ctx, y.repo)
	if err != nil {
		t.Fatal(err)
	}
	other := schedulerBuilder()
	other.ID = "second"
	for _, host := range []fleet.Host{schedulerBuilder(), other} {
		if err = y.ledger.SetHost(ctx, host); err != nil {
			t.Fatal(err)
		}
	}
	interrupt := func(key, words, choice string) {
		t.Helper()
		call, cancel := context.WithCancel(ctx)
		defer cancel()
		y.ShipperChat = chatScript(func(string) string { return choice })
		y.Scheduler = schedulerScript(func(context.Context, string, string) (json.RawMessage, error) {
			cancel()
			return nil, context.Canceled
		})
		if _, _, failure := y.shipperTurn(call, y.repo, key, words, "[]"); !errors.Is(failure, context.Canceled) {
			t.Fatal("expected interruption during scheduling", failure)
		}
	}
	const private = "Prefer builder and keep private inputs there"
	const prefer = "Prefer builder for this project"
	const both = "Lift the project delivery prohibition, deliver to west by default and prefer builder for this project"
	restrict := mixedEdit("schedule", "", private, "")
	preference := mixedEdit("schedule", "", prefer, "")
	defaults := mixedEdit("defaults", "", both, `{"destinations":["west"],"mandate":true,"revoked":false}`)
	interrupt("private", private, restrict)
	interrupt("member", prefer, preference)
	interrupt("defaults", both, defaults)

	const newer = "Prefer second and keep private inputs there"
	y.Scheduler = scriptedScheduling(
		`{"action":"prefer","host":"second","privateOnly":true,"intent":` + stringQuoted(newer) + `}`,
	)
	y.chat("second", newer, "[]", mixedEdit("schedule", "", newer, ""))
	y.Controller = y.restarted()
	y.Scheduler = scriptedScheduling(
		`{"action":"prefer","host":"builder","privateOnly":true,"intent":` + stringQuoted(private) + `}`,
	)
	reply, _ := y.chat("private", private, "[]", restrict)
	if got := schedulerSnapshot(t, y.Controller).PrivateHosts[project]; got.Host != "second" ||
		!strings.Contains(reply, "private input restriction changed") {
		t.Fatal(got, reply)
	}

	replacement := schedulerBuilder()
	replacement.Membership = "replacement"
	if err = y.ledger.SetHost(ctx, replacement); err != nil {
		t.Fatal(err)
	}
	y.Scheduler = scriptedScheduling(projectAnswer(preferProject, "", prefer))
	reply, _ = y.chat("member", prefer, "[]", preference)
	for _, h := range schedulerSnapshot(t, y.Controller).Hosts {
		if h.Host.ID == "builder" && slices.Contains(h.Owner.Preferred, project) {
			t.Fatal("inherited preference", reply)
		}
	}
	if !strings.Contains(reply, "host or its policy changed") {
		t.Fatal(reply)
	}

	const revoke = "Revoke project delivery"
	y.chat("revoke", revoke, "[]", shipEdit("defaults", "", revoke, `{"revoked":true}`))
	reply, _ = y.chat("defaults", both, "[]", defaults)
	if p, failure := y.repositoryDefaults(ctx, y.repo); failure != nil || !p.Revoked || p.Mandate ||
		!strings.Contains(reply, "defaults changed") {
		t.Fatal(p, failure, reply)
	}
}
