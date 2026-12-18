package suite

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/registry"
)

// The process attempts of a trace: the first turn's, and the resumed one of a lost holder.
const (
	partitionKeptAttempt  = "process-11"
	partitionFreshAttempt = "process-12"
)

// partitionTrace is the event stream of a case of d in which the product did what is wanted. It carries the short
// title role's process and the fixture's own start and cleanup records, which the verdict must look past.
func partitionTrace(d disruption) []journeys.Event {
	w := d.worker
	events := []journeys.Event{
		partitionFixture(w, "start", ""),
		partitionModel("director", partitionKeptAttempt),
		{Source: "owner", Kind: journeys.Protocol, Name: "start", Phase: "end", Host: w, Outcome: "ok"},
		partitionModel("title", "title"),
		partitionPlacedEvent(w, "1", partitionKeptAttempt, partitionFresh),
		partitionFleetEvent(w, d.cut, "start"),
	}
	if d.node == "replaced" {
		events = append(events, partitionFixture(w, "exit", "stopped"))
	}
	events = append(events,
		partitionFleetEvent(w, d.cut, "end"),
		// partitionSend records its start before the call; a resumed turn can be placed before the answer returns.
		journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: partitionSend, Phase: "start"},
		journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: partitionSend, Phase: "end", Outcome: "ok"},
	)
	if d.mend != "" {
		events = append(events, partitionFleetEvent(w, d.mend, "start"))
		if d.node == "replaced" {
			events = append(events, partitionFixture(w, "start", ""))
		}
		events = append(events, partitionFleetEvent(w, d.mend, "end"))
	}
	second, launch := partitionKeptAttempt, partitionFresh
	if d.holder == "fresh" {
		second, launch = partitionFreshAttempt, partitionResume
		events = append(events, partitionModel("director", partitionFreshAttempt))
	}
	return append(events,
		partitionPlacedEvent(w, "2", second, launch),
		partitionReadStart(),
		partitionReplyEvent(partitionReplyText("1", w)),
		partitionReplyEvent(partitionReplyText("2", w)),
		journeys.Event{
			Source: "owner", Kind: journeys.Protocol, Name: partitionState, Phase: "end", Outcome: partitionSettled,
		},
		journeys.Event{
			Source: "observer", Kind: journeys.Command, Name: partitionEffects, Phase: "end", Data: []byte("1\n2\n"),
		},
		partitionFixture(w, "exit", "stopped"),
	)
}

// partitionReadStart marks where the owner's single read of the conversation begins, before any wait on a recovery
// reply: a wake recorded before it has its reply in that read.
func partitionReadStart() journeys.Event {
	return journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: partitionState, Phase: "start"}
}

// partitionReading matches the start of the owner's single read.
func partitionReading(e journeys.Event) bool {
	return e.Source == "owner" && e.Name == partitionState && e.Phase == "start"
}

// partitionStep inserts e just before the first event that matches, or just after it when after is set.
type partitionStep struct {
	match func(journeys.Event) bool
	after bool
	e     journeys.Event
}

// partitionApply applies steps to events in order.
func partitionApply(t *testing.T, events []journeys.Event, steps ...partitionStep) []journeys.Event {
	t.Helper()
	for _, s := range steps {
		at := partitionAt(t, events, s.match)
		if s.after {
			at++
		}
		events = slices.Insert(events, at, s.e)
	}
	return events
}

func partitionFixture(worker, phase, outcome string) journeys.Event {
	return journeys.Event{Source: "fixture", Kind: journeys.Process, Name: worker, Phase: phase, Outcome: outcome}
}

func partitionModel(role, attempt string) journeys.Event {
	return journeys.Event{
		Source: "peer", Kind: journeys.Process, Name: "model", Phase: "start",
		Role: role, Harness: "claude", Attempt: attempt, Host: "controller",
	}
}

func partitionPlacedEvent(host, ordinal, attempt, launch string) journeys.Event {
	return journeys.Event{
		Source: "peer", Kind: journeys.Barrier, Name: partitionPlaced, Phase: "end",
		Attempt: attempt, Host: host, Outcome: launch, Data: []byte(ordinal),
	}
}

func partitionFleetEvent(worker, name, phase string) journeys.Event {
	return journeys.Event{Source: partitionSource, Kind: journeys.Recovery, Name: name, Phase: phase, Host: worker}
}

func partitionReplyEvent(text string) journeys.Event {
	return journeys.Event{
		Source: "owner", Kind: journeys.Protocol, Name: partitionReply, Phase: "end", Data: []byte(text),
	}
}

func TestPartitionVerdictAcceptsTheWantedTrace(t *testing.T) {
	t.Parallel()
	for _, d := range []disruption{cutLink(), cutNode(), cutHolder()} {
		t.Run(d.name, func(t *testing.T) {
			t.Parallel()
			if err := journeys.Verify(d.required(), d.checks(partitionTrace(d))); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Each fault is one thing the product could get wrong. It must fail its own check and leave every other check passing,
// so a failure names what went wrong and the three disruptions stay distinct.
func TestPartitionVerdictRejectsEachFault(t *testing.T) {
	t.Parallel()
	all := []disruption{cutLink(), cutNode(), cutHolder()}
	mended := []disruption{cutLink(), cutNode()}
	type edit func(*testing.T, disruption, []journeys.Event) []journeys.Event
	faults := []struct {
		name  string
		kinds []disruption
		check string
		apply edit
	}{
		{"started on the controller", all, "remote-start",
			func(t *testing.T, _ disruption, ev []journeys.Event) []journeys.Event {
				t.Helper()
				ev[partitionAt(t, ev, partitionOwnerEnd("start"))].Host = ""
				return ev
			}},
		{"second turn on the controller", all, "no-local-fallback",
			func(t *testing.T, _ disruption, ev []journeys.Event) []journeys.Event {
				t.Helper()
				ev[partitionAt(t, ev, partitionPlacedOf("2"))].Host = "controller"
				return ev
			}},
		{"first turn on the other worker", all, "no-local-fallback",
			func(t *testing.T, d disruption, ev []journeys.Event) []journeys.Event {
				t.Helper()
				ev[partitionAt(t, ev, partitionPlacedOf("1"))].Host = partitionOther(d.worker)
				return ev
			}},
		{"second turn delivered twice", all, "once",
			func(t *testing.T, _ disruption, ev []journeys.Event) []journeys.Event {
				t.Helper()
				i := partitionAt(t, ev, partitionPlacedOf("2"))
				return slices.Insert(ev, i+1, ev[i])
			}},
		{"second reply shown twice", all, "once",
			func(t *testing.T, d disruption, ev []journeys.Event) []journeys.Event {
				t.Helper()
				i := partitionAt(t, ev, partitionReplyOf(partitionReplyText("2", d.worker)))
				return slices.Insert(ev, i+1, ev[i])
			}},
		{"second turn lost", all, "once",
			func(_ *testing.T, d disruption, ev []journeys.Event) []journeys.Event {
				placed, reply := partitionPlacedOf("2"), partitionReplyOf(partitionReplyText("2", d.worker))
				return slices.DeleteFunc(ev, func(e journeys.Event) bool { return placed(e) || reply(e) })
			}},
		{"sent before the disruption", all, "sent-while-away",
			func(t *testing.T, d disruption, ev []journeys.Event) []journeys.Event {
				t.Helper()
				send := partitionAt(t, ev, partitionOwnerEnd(partitionSend))
				return partitionMove(ev, send, partitionAt(t, ev, partitionFleetOf(d.cut, "start")))
			}},
		{"dispatched before the mend", mended, "held-until-mended",
			func(t *testing.T, d disruption, ev []journeys.Event) []journeys.Event {
				t.Helper()
				placed := partitionAt(t, ev, partitionPlacedOf("2"))
				return partitionMove(ev, placed, partitionAt(t, ev, partitionFleetOf(d.mend, "start")))
			}},
		{"stray disruption", all, "disrupted",
			func(t *testing.T, d disruption, ev []journeys.Event) []journeys.Event {
				t.Helper()
				at := partitionAt(t, ev, partitionOwnerEnd(partitionState))
				return slices.Insert(ev, at, partitionFleetEvent(d.worker, "stray", "start"))
			}},
		{"kept holder relaunched", mended, "holder-kept",
			func(t *testing.T, _ disruption, ev []journeys.Event) []journeys.Event {
				t.Helper()
				i := partitionAt(t, ev, partitionPlacedOf("2"))
				ev[i].Attempt = partitionFreshAttempt
				return slices.Insert(ev, i, partitionModel("director", partitionFreshAttempt))
			}},
		{"lost holder answered in place", []disruption{cutHolder()}, "holder-fresh",
			func(t *testing.T, _ disruption, ev []journeys.Event) []journeys.Event {
				t.Helper()
				i := partitionAt(t, ev, partitionPlacedOf("2"))
				ev[i].Attempt, ev[i].Outcome = partitionKeptAttempt, partitionFresh
				return slices.DeleteFunc(ev, func(e journeys.Event) bool {
					return e.Kind == journeys.Process && e.Attempt == partitionFreshAttempt
				})
			}},
		{"lost holder relaunched without resume", []disruption{cutHolder()}, "holder-fresh",
			func(t *testing.T, _ disruption, ev []journeys.Event) []journeys.Event {
				t.Helper()
				ev[partitionAt(t, ev, partitionPlacedOf("2"))].Outcome = partitionFresh
				return ev
			}},
		{"kept node exited", []disruption{cutLink(), cutHolder()}, "node-kept",
			func(t *testing.T, d disruption, ev []journeys.Event) []journeys.Event {
				t.Helper()
				at := partitionAt(t, ev, partitionFleetOf(d.cut, "end")) + 1
				return slices.Insert(ev, at, partitionFixture(d.worker, "exit", "failed"))
			}},
		{"stopped node never replaced", []disruption{cutNode()}, "node-replaced",
			func(t *testing.T, d disruption, ev []journeys.Event) []journeys.Event {
				t.Helper()
				lo := partitionAt(t, ev, partitionFleetOf(d.cut, "start"))
				hi := partitionAt(t, ev, partitionOwnerEnd(partitionState))
				kept := ev[:0:0]
				for i, e := range ev {
					if i < lo || i > hi || e.Source != "fixture" {
						kept = append(kept, e)
					}
				}
				return kept
			}},
		{"session lost", all, "settled",
			func(t *testing.T, _ disruption, ev []journeys.Event) []journeys.Event {
				t.Helper()
				ev[partitionAt(t, ev, partitionOwnerEnd(partitionState))].Outcome = "lost"
				return ev
			}},
		{"effect duplicated", all, "effects-once",
			func(t *testing.T, _ disruption, ev []journeys.Event) []journeys.Event {
				t.Helper()
				read := partitionAt(t, ev, func(e journeys.Event) bool { return e.Name == partitionEffects })
				ev[read].Data = []byte("1\n2\n2\n")
				return ev
			}},
	}
	for _, f := range faults {
		for _, d := range f.kinds {
			t.Run(d.name+"/"+f.name, func(t *testing.T) {
				t.Parallel()
				partitionOnlyFails(t, d.required(), d.checks(f.apply(t, d, partitionTrace(d))), f.check)
			})
		}
	}
}

func TestPartitionCasesFormTheFleetGroup(t *testing.T) {
	t.Parallel()
	want := []disruption{cutLink(), cutNode(), cutHolder()}
	got, err := registry.Pack(partitionCases(), "fleet")
	if err != nil || len(got) != len(want) {
		t.Fatalf("fleet pack = %d cases, %v; want %d", len(got), err, len(want))
	}
	for i, d := range want {
		sc := got[i]
		if sc.Name != d.name || sc.Smoke || !sc.Sad || !slices.Equal(sc.Groups, []string{"fleet"}) ||
			!slices.Equal(sc.Required, d.required()) {
			t.Errorf(
				"case %d = %s %v %v, want %s in fleet with %v",
				i, sc.Name, sc.Groups, sc.Required, d.name, d.required(),
			)
		}
	}
}

// partitionOnlyFails requires each required check exactly once, failing exactly when it is the failing one.
func partitionOnlyFails(t *testing.T, required []string, checks []journeys.Check, failing string) {
	t.Helper()
	seen := map[string]int{}
	for _, c := range checks {
		seen[c.Name]++
		switch {
		case !slices.Contains(required, c.Name):
			t.Errorf("unexpected check %q", c.Name)
		case c.Pass == (c.Name == failing):
			t.Errorf("check %q pass=%v, want %v", c.Name, c.Pass, c.Name != failing)
		}
	}
	for _, name := range required {
		if seen[name] != 1 {
			t.Errorf("check %q reported %d times, want once", name, seen[name])
		}
	}
}

// partitionAt returns the position of the first event that matches, and fails the test when none does.
func partitionAt(t *testing.T, events []journeys.Event, match func(journeys.Event) bool) int {
	t.Helper()
	i := slices.IndexFunc(events, match)
	if i < 0 {
		t.Fatal("trace has no such event")
	}
	return i
}

// partitionMove takes the event at from and puts it just before the event now at before.
func partitionMove(events []journeys.Event, from, before int) []journeys.Event {
	e := events[from]
	events = slices.Delete(events, from, from+1)
	if from < before {
		before--
	}
	return slices.Insert(events, before, e)
}

func partitionOwnerEnd(name string) func(journeys.Event) bool {
	return func(e journeys.Event) bool { return e.Source == "owner" && e.Name == name && e.Phase == "end" }
}

func partitionPlacedOf(ordinal string) func(journeys.Event) bool {
	return func(e journeys.Event) bool { return e.Name == partitionPlaced && string(e.Data) == ordinal }
}

func partitionReplyOf(text string) func(journeys.Event) bool {
	return func(e journeys.Event) bool { return e.Name == partitionReply && string(e.Data) == text }
}

func partitionFleetOf(name, phase string) func(journeys.Event) bool {
	return func(e journeys.Event) bool { return e.Source == partitionSource && e.Name == name && e.Phase == phase }
}

func partitionOther(worker string) string {
	if worker == "worker-a" {
		return "worker-b"
	}
	return "worker-a"
}

// The controller's "Resume working." turn runs off the actor's path, so its wake can land on either side of the owner's
// read. It is judged by recorder position: a wake before the read has its reply in it, a later one may or may not, and
// any wake follows the owner's queued turn, runs in the resumed process and happens at most once.
func TestPartitionRecoveryWakeOrder(t *testing.T) {
	t.Parallel()
	d := cutHolder()
	wake := func(attempt string) journeys.Event {
		return journeys.Event{
			Source: "peer", Kind: journeys.Recovery, Name: "resume-working", Phase: "end", Attempt: attempt,
			Host: d.worker,
		}
	}
	fresh, kept := wake(partitionFreshAttempt), wake(partitionKeptAttempt)
	second := partitionReplyOf(partitionReplyText("2", d.worker))
	reply := partitionStep{second, true, partitionReplyEvent(partitionResumed)}
	before, during := partitionStep{partitionReading, false, fresh}, partitionStep{partitionReading, true, fresh}
	read := partitionOwnerEnd(partitionState)
	cases := []struct {
		name, check string
		steps       []partitionStep
	}{
		{"wake before the read, reply in it", "", []partitionStep{before, reply}},
		{"wake during the read, reply in it", "", []partitionStep{during, reply}},
		{"wake during the read, reply missing", "", []partitionStep{during}},
		{"wake after the read", "", []partitionStep{{read, true, fresh}}},
		{"wake before the read, reply missing", "once", []partitionStep{before}},
		{"wake before the owner's queued turn", "once", []partitionStep{{partitionPlacedOf("2"), false, fresh}, reply}},
		{"two wakes", "once", []partitionStep{before, reply, {read, true, fresh}}},
		{"late wake in the first process", "once", []partitionStep{{read, true, kept}}},
		{"recovery reply without a wake", "once", []partitionStep{reply}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ev := partitionApply(t, partitionTrace(d), c.steps...)
			partitionOnlyFails(t, d.required(), d.checks(ev), c.check)
		})
	}
}
