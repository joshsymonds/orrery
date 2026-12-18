package suite

import (
	"encoding/json"
	"slices"
	"strconv"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/peer"
	"github.com/joshsymonds/orrery/internal/journeys/registry"
)

// The identities of a trace: the first and the resumed director process, the thread both run in, the model they run
// and the page size the production driver asks for.
const (
	resumeFirstAttempt  = "process-21"
	resumeSecondAttempt = "process-22"
	resumeThread        = "3f2a6c1e-8d4b-4c7a-9e15-0b6d2f4a8c31"
	resumeModelName     = "fixture-codex"
	resumeTracePage     = 32
)

// resumeTrace is the event stream of the case in which the product did what is wanted. It carries the short title
// role's process and the fixture's own cleanup record, which the verdict must look past.
func resumeTrace(t *testing.T) []journeys.Event {
	t.Helper()
	events := []journeys.Event{
		resumeModel(resumeFirstAttempt),
		{Source: "owner", Kind: journeys.Protocol, Name: "start", Phase: "end", Host: resumeWorker, Outcome: "ok"},
		partitionModel("title", "title"),
		resumeTurnOf(t, resumeFirstAttempt, "1", false),
		resumeOwner(resumeSendEvent, "2", "ok"),
		resumeTurnOf(t, resumeFirstAttempt, "2", false),
		// The filler is attached while the first process holds turn 2, so no resumed launch can read history early.
		{
			Source: "observer", Kind: journeys.Command, Name: resumeHistoryEvent, Phase: "end",
			Data: routeJSON(t, resumeHistory{Thread: resumeThread, Items: resumeFiller}),
		},
		resumeFleet(resumeKill, "start"),
		resumeFleet(resumeKill, "end"),
		resumeOwner(resumeSendEvent, "3", "ok"),
		resumeModel(resumeSecondAttempt),
	}
	// Newest first, as the peer pages: a cursor counts the items older than its page.
	var cursor *string
	for end := resumeFiller + resumeTaken; end > 0; {
		start := max(0, end-resumeTracePage)
		page := resumePage{Thread: resumeThread, Cursor: cursor, Items: end - start}
		if start > 0 {
			next := strconv.Itoa(start)
			page.Next = &next
		}
		events = append(events, resumePageOf(t, page))
		cursor, end = page.Next, start
	}
	return append(events,
		resumeTurnOf(t, resumeSecondAttempt, "3", true),
		journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: resumeStateEvent, Phase: "start"},
		resumeOwner(resumePromptEvent, resumeFirst, ""),
		resumeOwner(resumeReplyEvent, resumeReplyText("1"), ""),
		resumeOwner(resumePromptEvent, resumeSecond, ""),
		resumeOwner(resumePromptEvent, resumeThird, ""),
		resumeOwner(resumeReplyEvent, resumeReplyText("3"), ""),
		resumeOwner(resumeStateEvent, "", resumeSettled),
		partitionFixture(resumeWorker, "exit", "stopped"),
	)
}

func resumeModel(attempt string) journeys.Event {
	return journeys.Event{
		Source: "peer", Kind: journeys.Process, Name: "model", Phase: "start",
		Role: "director", Harness: "codex", Attempt: attempt, Host: resumeWorker,
	}
}

// resumeLaunchPolicy is the effective policy both director processes report, resumed or not.
func resumeLaunchPolicy(resumed bool) peer.Policy {
	return peer.Policy{
		Effort: "medium", Sandbox: "workspaceWrite", Approval: "never", MCP: []string{"orrery"}, ShellTool: true,
		Resumed: resumed,
	}
}

func resumeTurnOf(t *testing.T, attempt, ordinal string, resumed bool) journeys.Event {
	t.Helper()
	return journeys.Event{
		Source: "peer", Kind: journeys.Barrier, Name: resumeTurnEvent, Phase: "end", Attempt: attempt,
		Host: resumeWorker,
		Data: routeJSON(t, resumeTurn{
			Ordinal: ordinal, Thread: resumeThread, Model: resumeModelName, Policy: resumeLaunchPolicy(resumed),
		}),
	}
}

// resumePageOf is a history page the resumed process read.
func resumePageOf(t *testing.T, page resumePage) journeys.Event {
	t.Helper()
	return journeys.Event{
		Source: "peer", Kind: journeys.Protocol, Name: resumePageEvent, Phase: "end", Attempt: resumeSecondAttempt,
		Host: resumeWorker, Data: routeJSON(t, page),
	}
}

func resumeFleet(name, phase string) journeys.Event {
	return journeys.Event{
		Source: partitionSource, Kind: journeys.Recovery, Name: name, Phase: phase, Host: resumeWorker,
	}
}

func resumeOwner(name, data, outcome string) journeys.Event {
	return journeys.Event{
		Source: "owner", Kind: journeys.Protocol, Name: name, Phase: "end", Outcome: outcome, Data: []byte(data),
	}
}

func TestResumeVerdictAcceptsTheWantedTrace(t *testing.T) {
	t.Parallel()
	if err := journeys.Verify(resumeRequired(), resumeChecks(resumeTrace(t))); err != nil {
		t.Fatal(err)
	}
}

// Each fault is one thing the product could get wrong. It must fail its own check and leave every other check passing,
// so a failure names what went wrong. Together they are the case's negative controls: a resume that resends the prompt
// the thread already took, reads only the newest page, starts a fresh thread or drifts from the first launch's policy
// is rejected.
func TestResumeVerdictRejectsEachFault(t *testing.T) {
	t.Parallel()
	type edit func(*testing.T, []journeys.Event) []journeys.Event
	onTurn := func(ordinal string, f func(*resumeTurn)) edit {
		return func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			return resumeEditTurn(t, ev, ordinal, f)
		}
	}
	onPages := func(f func(*journeys.Event, *resumePage)) edit {
		return func(t *testing.T, ev []journeys.Event) []journeys.Event { t.Helper(); return resumeEditPages(t, ev, f) }
	}
	faults := []struct {
		name, check string
		apply       edit
	}{
		{"start refused", "started", func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			ev[partitionAt(t, ev, partitionOwnerEnd("start"))].Outcome = "failed"
			return ev
		}},
		{"started on the controller", "started", func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			ev[partitionAt(t, ev, partitionOwnerEnd("start"))].Host = ""
			return ev
		}},
		{"lost before the prompt was taken", "accepted-before-loss",
			func(t *testing.T, ev []journeys.Event) []journeys.Event {
				t.Helper()
				taken := partitionAt(t, ev, resumeTurnIs("2"))
				return partitionMove(ev, taken, partitionAt(t, ev, resumeKillOf("end")))
			}},
		{"second prompt sent after the loss", "holder-lost", func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			send := partitionAt(t, ev, resumeSendOf("2"))
			return partitionMove(ev, send, partitionAt(t, ev, resumeSendOf("3")))
		}},
		{"second prompt refused", "holder-lost", func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			ev[partitionAt(t, ev, resumeSendOf("2"))].Outcome = "failed"
			return ev
		}},
		{"third prompt sent before the loss", "holder-lost", func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			send := partitionAt(t, ev, resumeSendOf("3"))
			return partitionMove(ev, send, partitionAt(t, ev, resumeKillOf("start")))
		}},
		{"history attached after the loss", "holder-lost", func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			history := partitionAt(t, ev, resumeNamed(resumeHistoryEvent))
			return partitionMove(ev, history, partitionAt(t, ev, resumeSendOf("3")))
		}},
		{"history attached before the prompt was taken", "accepted-before-loss",
			func(t *testing.T, ev []journeys.Event) []journeys.Event {
				t.Helper()
				history := partitionAt(t, ev, resumeNamed(resumeHistoryEvent))
				return partitionMove(ev, history, partitionAt(t, ev, resumeTurnIs("2")))
			}},
		{"stray disruption", "holder-lost", func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			at := partitionAt(t, ev, partitionOwnerEnd(resumeStateEvent))
			return slices.Insert(ev, at, resumeFleet("stray", "start"))
		}},
		{"only the newest page read", "paged", func(_ *testing.T, ev []journeys.Event) []journeys.Event {
			found := resumePositions(ev, resumeNamed(resumePageEvent))
			return slices.Delete(ev, found[1], found[len(found)-1]+1)
		}},
		{"a page skipped", "paged", func(_ *testing.T, ev []journeys.Event) []journeys.Event {
			second := resumePositions(ev, resumeNamed(resumePageEvent))[1]
			return slices.Delete(ev, second, second+1)
		}},
		{"history read after the turn", "paged", func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			found := resumePositions(ev, resumeNamed(resumePageEvent))
			last := found[len(found)-1]
			return partitionMove(ev, last, partitionAt(t, ev, resumeTurnIs("3"))+1)
		}},
		{"history read by the first process", "paged", onPages(func(e *journeys.Event, _ *resumePage) {
			e.Attempt = resumeFirstAttempt
		})},
		{"history of another thread", "paged", onPages(func(_ *journeys.Event, p *resumePage) {
			p.Thread = "another-thread"
		})},
		{"history in one page", "paged", func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			at := partitionAt(t, ev, resumeNamed(resumePageEvent))
			ev = slices.DeleteFunc(ev, resumeNamed(resumePageEvent))
			whole := resumePage{Thread: resumeThread, Items: resumeFiller + resumeTaken}
			return slices.Insert(ev, at, resumePageOf(t, whole))
		}},
		{"taken prompt sent again", "no-duplicate", func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			at := partitionAt(t, ev, resumeTurnIs("3"))
			return slices.Insert(ev, at, resumeTurnOf(t, resumeSecondAttempt, "2", true))
		}},
		{"third prompt delivered twice", "no-duplicate", func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			at := partitionAt(t, ev, resumeTurnIs("3"))
			return slices.Insert(ev, at+1, ev[at])
		}},
		{"fresh thread", "resumed", onTurn("3", func(x *resumeTurn) { x.Thread = "another-thread" })},
		{"resume unreported", "resumed", onTurn("3", func(x *resumeTurn) { x.Policy.Resumed = false })},
		{"first launch resumed", "resumed", onTurn("1", func(x *resumeTurn) { x.Policy.Resumed = true })},
		{"relaunched before the loss", "resumed", func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			second := partitionAt(t, ev, resumeLaunchOf(resumeSecondAttempt))
			return partitionMove(ev, second, partitionAt(t, ev, resumeKillOf("start")))
		}},
		{"a third launch", "resumed", func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			second := partitionAt(t, ev, resumeLaunchOf(resumeSecondAttempt))
			return slices.Insert(ev, second+1, resumeModel("process-23"))
		}},
		{"sandbox widened", "resumed-policy", onTurn("3", func(x *resumeTurn) {
			x.Policy.Sandbox = "dangerFullAccess"
		})},
		{"effort dropped", "resumed-policy", onTurn("3", func(x *resumeTurn) { x.Policy.Effort = "" })},
		{"approval asked", "resumed-policy", onTurn("3", func(x *resumeTurn) { x.Policy.Approval = "on-request" })},
		{"orrery tools lost", "resumed-policy", onTurn("3", func(x *resumeTurn) { x.Policy.MCP = nil })},
		{"shell turned off", "resumed-policy", onTurn("3", func(x *resumeTurn) { x.Policy.ShellTool = false })},
		{"other model", "resumed-policy", onTurn("3", func(x *resumeTurn) { x.Model = "gpt-other" })},
		{"held prompt answered", "conversation", func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			at := partitionAt(t, ev, partitionReplyOf(resumeReplyText("3")))
			return slices.Insert(ev, at, resumeOwner(resumeReplyEvent, resumeReplyText("2"), ""))
		}},
		{"reply shown twice", "conversation", func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			at := partitionAt(t, ev, partitionReplyOf(resumeReplyText("3")))
			return slices.Insert(ev, at+1, ev[at])
		}},
		{"prompt shown twice", "conversation", func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			at := partitionAt(t, ev, resumePromptOf(resumeSecond))
			return slices.Insert(ev, at+1, ev[at])
		}},
		{"session failed", "settled", func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			ev[partitionAt(t, ev, partitionOwnerEnd(resumeStateEvent))].Outcome = "failed"
			return ev
		}},
	}
	for _, f := range faults {
		t.Run(f.name, func(t *testing.T) {
			t.Parallel()
			partitionOnlyFails(t, resumeRequired(), resumeChecks(f.apply(t, resumeTrace(t))), f.check)
		})
	}
}

func TestResumeCaseRoutesInTheRoutingGroup(t *testing.T) {
	t.Parallel()
	got, err := registry.Pack([]journeys.Scenario{resumeCase()}, "routing")
	if err != nil || len(got) != 1 {
		t.Fatalf("routing pack = %d cases, %v; want 1", len(got), err)
	}
	sc := got[0]
	if sc.Name != resumeName || sc.Smoke || !sc.Sad || !slices.Equal(sc.Groups, []string{"routing"}) ||
		!slices.Equal(sc.Required, resumeRequired()) || sc.Setup == nil || sc.Actor == nil || sc.Verdict == nil ||
		sc.Cleanup == nil {
		t.Errorf("case = %s %v %v, want %s in routing with %v", sc.Name, sc.Groups, sc.Required, resumeName,
			resumeRequired())
	}
}

func resumeNamed(name string) func(journeys.Event) bool {
	return func(e journeys.Event) bool { return e.Name == name }
}

// resumeTurnIs matches the director turn of the prompt with ordinal.
func resumeTurnIs(ordinal string) func(journeys.Event) bool {
	return func(e journeys.Event) bool {
		var x resumeTurn
		return e.Name == resumeTurnEvent && json.Unmarshal(e.Data, &x) == nil && x.Ordinal == ordinal
	}
}

func resumeLaunchOf(attempt string) func(journeys.Event) bool {
	return func(e journeys.Event) bool {
		return e.Kind == journeys.Process && e.Name == "model" && e.Attempt == attempt
	}
}

// resumeKillOf matches the holder loss's event of phase.
func resumeKillOf(phase string) func(journeys.Event) bool {
	return func(e journeys.Event) bool {
		return e.Source == partitionSource && e.Name == resumeKill && e.Phase == phase
	}
}

func resumeSendOf(ordinal string) func(journeys.Event) bool {
	return func(e journeys.Event) bool { return e.Name == resumeSendEvent && string(e.Data) == ordinal }
}

func resumePromptOf(text string) func(journeys.Event) bool {
	return func(e journeys.Event) bool { return e.Name == resumePromptEvent && string(e.Data) == text }
}

// resumePositions returns the positions of every event that matches.
func resumePositions(events []journeys.Event, match func(journeys.Event) bool) []int {
	var out []int
	for i, e := range events {
		if match(e) {
			out = append(out, i)
		}
	}
	return out
}

// resumeEditTurn rewrites the Data of the director turn of the prompt with ordinal.
func resumeEditTurn(t *testing.T, events []journeys.Event, ordinal string, f func(*resumeTurn)) []journeys.Event {
	t.Helper()
	i := partitionAt(t, events, resumeTurnIs(ordinal))
	var x resumeTurn
	if err := json.Unmarshal(events[i].Data, &x); err != nil {
		t.Fatal(err)
	}
	f(&x)
	events[i].Data = routeJSON(t, x)
	return events
}

// resumeEditPages rewrites every history page event and its Data.
func resumeEditPages(t *testing.T, events []journeys.Event, f func(*journeys.Event, *resumePage)) []journeys.Event {
	t.Helper()
	for _, i := range resumePositions(events, resumeNamed(resumePageEvent)) {
		var p resumePage
		if err := json.Unmarshal(events[i].Data, &p); err != nil {
			t.Fatal(err)
		}
		f(&events[i], &p)
		events[i].Data = routeJSON(t, p)
	}
	return events
}

// The controller's "Resume working." turn runs off the actor's path, so the recovery can come before or after the owner's
// third turn and on either side of the owner's read. It is judged by recorder position: a recovery before the read is in
// it where it ran, a later one may or may not be, and any recovery follows the held turn and happens at most once.
func TestResumeRecoveryWakeOrder(t *testing.T) {
	t.Parallel()
	const working = "Resume working."
	recovery := resumeTurnOf(t, resumeSecondAttempt, "recovery", true)
	prompt := resumeOwner(resumePromptEvent, working, "")
	reply := resumeOwner(resumeReplyEvent, resumeReplyText("recovery"), "")
	answered := partitionStep{resumePromptOf(working), true, reply}
	reading := func(e journeys.Event) bool { return e.Name == resumeStateEvent && e.Phase == "start" }
	read := partitionOwnerEnd(resumeStateEvent)
	cases := []struct {
		name, check string
		steps       []partitionStep
	}{
		{"recovery before the third turn, in the read", "", []partitionStep{
			{resumeTurnIs("3"), false, recovery}, {resumePromptOf(resumeSecond), true, prompt}, answered,
		}},
		{"recovery after the third turn, in the read", "", []partitionStep{
			{resumeTurnIs("3"), true, recovery}, {partitionReplyOf(resumeReplyText("3")), true, prompt}, answered,
		}},
		{"recovery during the read, missing from it", "", []partitionStep{{reading, true, recovery}}},
		{"recovery after the read", "", []partitionStep{{read, true, recovery}}},
		{"recovery before the read, missing from it", "conversation", []partitionStep{
			{resumeTurnIs("3"), true, recovery},
		}},
		{"recovery prompt without a recovery", "conversation", []partitionStep{
			{partitionReplyOf(resumeReplyText("3")), true, prompt}, answered,
		}},
		{"two recoveries", "no-duplicate", []partitionStep{{read, true, recovery}, {read, true, recovery}}},
		{"recovery before the held turn", "no-duplicate", []partitionStep{{resumeTurnIs("2"), false, recovery}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			checks := resumeChecks(partitionApply(t, resumeTrace(t), c.steps...))
			if c.check == "" {
				partitionOnlyFails(t, resumeRequired(), checks, "")
				return
			}
			// A recovery out of place may fail more than its own check: one before the held turn also precedes the
			// history pages.
			if !slices.ContainsFunc(checks, func(x journeys.Check) bool { return x.Name == c.check && !x.Pass }) {
				t.Errorf("check %q passed, want it failed", c.check)
			}
		})
	}
}
