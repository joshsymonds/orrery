package delivery

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/delivery/scheduling/fleet"
)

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
