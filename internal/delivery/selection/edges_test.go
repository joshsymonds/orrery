package selection_test

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/prototext"

	"github.com/joshsymonds/orrery/internal/delivery/selection"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// A record in the controller's own shape: a refused Candidate, its replacement under Review with a lost publication
// reply, and unrelated work that waits for a device.
func TestControllerRecord(t *testing.T) {
	text, err := os.ReadFile("../knowledge/testdata/design.txtpb")
	if err != nil {
		t.Fatal(err)
	}
	d := new(v1.Design)
	if err = prototext.Unmarshal(text, d); err != nil {
		t.Fatal(err)
	}
	d.Delivered = nil
	l := newLine(selection.Policy{}, d)
	l.in.Target = selection.Target{
		Repository: d.Agreements[0].Repository, Destination: d.Agreements[0].Destinations[0],
	}
	got := l.expect(t, selection.Idle)
	if len(got.Ready) != 0 || len(got.Coming) != 2 {
		t.Fatalf("queue %+v", got.Queue)
	}
	k2 := entry(t, got.Coming, "list", "transport")
	if k2.Covers[0].Candidate != "k2" || !slices.Equal(k2.Covers[0].Changes, []string{"render", "transport"}) ||
		!strings.Contains(k2.Uncertain, "Reply lost") {
		t.Fatalf("assembly %+v", k2)
	}
	if audit := entry(
		t,
		got.Coming,
		"list",
		"audit",
	); !slices.ContainsFunc(
		audit.Blockers,
		func(b selection.Blocker) bool {
			return b.Detail == "audit waits for disk"
		},
	) {
		t.Fatalf("wait hidden: %+v", audit)
	}
}

// Repeated commands are separate obligations, matched by occurrence even when an amendment reorders them.
func TestCheckOccurrences(t *testing.T) {
	d := agreed("list", "a")
	d.Agreements[0].Checks = []string{"test", "lint", "test"}
	accept(d, "k", "r", noon(), "a")
	l := newLine(selection.Policy{}, d)
	waiting := entry(t, l.expect(t, selection.Idle).Coming, "list", "a")
	if len(waiting.Blockers) != 2 {
		t.Fatalf("one result satisfied several checks: %+v", waiting)
	}
	for _, id := range []string{"check/k/1", "check/k/2", "check/k/x", "odd", "check/k/9"} {
		check(d, "k", 0, noon())
		d.Observations[len(d.Observations)-1].Id = id
		d.Candidates[0].Checks[len(d.Candidates[0].Checks)-1] = id
	}
	l.expect(t, selection.Proceed, "list/k")

	// Retention under an amendment keeps the matched results and asks only for the new command.
	d.Agreements = append(d.Agreements, &v1.AgreeRequest{
		DesignId: "list", Repository: repository, Destinations: []string{destination}, Artifact: program,
		Checks: []string{"lint", "test", "audit", "test"},
	})
	d.Generation, d.Candidates[0].RetainedGeneration, d.Changes[0].Generation = 2, 2, 2
	l.saved = nil
	waiting = entry(t, l.expect(t, selection.Idle).Coming, "list", "a")
	if len(waiting.Blockers) != 1 || waiting.Blockers[0].Detail != "pending: audit" {
		t.Fatalf("blockers %+v", waiting.Blockers)
	}
}

func TestUnfinishedWork(t *testing.T) {
	d := agreed("list", "stuck", "judged")
	d.Changes[0].Phase, d.Changes[0].Generation = "blocked", 0
	submit(d, "k", "r", "judged")
	review(d, "k", v1.Conclusion_CONCLUSION_INCONCLUSIVE, noon())
	check(d, "k", 0, noon())
	d.Execution = v1.ExecutionIntent_EXECUTION_INTENT_PAUSED
	l := newLine(selection.Policy{}, d)
	l.in.Relations = []selection.Relation{{
		Kind: selection.Companion, Of: ref("other", "x"), With: ref("list", "stuck"), Source: "n", Expected: noon(),
	}}
	got := l.expect(t, selection.Idle)
	stuck := entry(t, got.Coming, "list", "stuck")
	want := []selection.BlockerKind{selection.BlockedExecution, selection.BlockedAgreement, selection.BlockedWork}
	if !slices.Equal(kinds(stuck), want) || !strings.Contains(stuck.Uncertain, "not here") {
		t.Fatalf("stuck %+v", stuck)
	}
	if judged := entry(t, got.Coming, "list", "judged"); !slices.Contains(kinds(judged), selection.BlockedReview) {
		t.Fatalf("judged %+v", judged)
	}
	l.in.Now = noon().Add(-time.Hour)
	if stuck = entry(t, l.expect(t, selection.Idle).Coming, "list", "stuck"); stuck.Uncertain != "" {
		t.Fatalf("an expected arrival is uncertain: %+v", stuck)
	}
}

// The policy for a destination replaces the one for its repository, and other scopes do not apply.
func TestPolicyScope(t *testing.T) {
	d := agreed("list", "a")
	accept(d, "k", "r", noon(), "a")
	l := newLine(selection.Policy{Limit: 5}, d)
	l.in.Policies[0].Scope.Repository = repository
	l.in.Policies = append([]selection.Policy{
		{Version: "here", Publisher: "exact", Scope: selection.Scope{Repository: repository, Destination: destination}},
		{Version: "there", Scope: selection.Scope{Destination: "/private/bin/other"}},
	}, l.in.Policies...)
	got := l.expect(t, selection.Proceed, "list/k")
	if got.Rules[0] != (selection.Rule{Name: "publisher", Value: "exact", Source: "here"}) {
		t.Fatalf("rules %+v", got.Rules)
	}
	l.in.Policies, l.saved = nil, nil
	if got = l.expect(t, selection.Blocked); !slices.Contains(kinds(got.Ready[0]), selection.BlockedPublisher) {
		t.Fatalf("ready %+v", got.Ready)
	}
}

// A later instruction can bring a deadline closer. Nothing moves it away.
func TestDeadlineOnlyMovesEarlier(t *testing.T) {
	l, _, _ := companions(selection.Policy{})
	l.expect(t, selection.Waiting)
	longer := selection.Instruction{ID: "longer", Authority: "m1", At: noon(), WaitSeconds: new(int64(7200))}
	l.in.Instructions = []selection.Instruction{longer}
	if got := l.expect(t, selection.Waiting); !got.Wake.Equal(noon().Add(time.Hour)) {
		t.Fatalf("wake %s", got.Wake)
	}
	shorter := selection.Instruction{
		ID: "shorter", Authority: "m2", At: noon().Add(time.Second), WaitSeconds: new(int64(600)),
	}
	l.in.Instructions = append(l.in.Instructions, shorter)
	if got := l.expect(t, selection.Waiting); !got.Wake.Equal(noon().Add(10 * time.Minute)) {
		t.Fatalf("wake %s", got.Wake)
	}
	l.in.Instructions = nil
	if got := l.expect(t, selection.Waiting); !got.Wake.Equal(noon().Add(10 * time.Minute)) {
		t.Fatalf("withdrawing an instruction moved the deadline to %s", got.Wake)
	}
}

// A wake covers every rule that time alone changes.
func TestWakes(t *testing.T) {
	l, _, search := companions(selection.Policy{})
	accept(search, "flagged", "r2", noon(), "flag")
	lifted := noon().Add(20 * time.Minute)
	l.in.Instructions = []selection.Instruction{{
		ID: "hold", At: noon(), Hold: true, Until: lifted, Scope: selection.Scope{Design: "search"},
	}}
	if got := l.expect(t, selection.Waiting); !got.Wake.Equal(lifted) {
		t.Fatalf("wake %s", got.Wake)
	}
	l.in.Now = lifted
	l.expect(t, selection.Proceed, "list/fixed", "search/flagged")

	// Two entries that must ship together exceed the limit until an instruction begins to raise it.
	l.saved = nil
	begins := lifted.Add(time.Hour)
	l.in.Policies[0].Limit = 1
	l.in.Relations = []selection.Relation{
		{Kind: selection.Requires, Of: ref("list", "empty"), With: ref("search", "flag"), Source: "n"},
		{Kind: selection.Requires, Of: ref("search", "flag"), With: ref("list", "empty"), Source: "n"},
	}
	l.in.Instructions = []selection.Instruction{{ID: "two", Authority: "m", At: noon(), From: begins, Limit: new(2)}}
	if got := l.expect(t, selection.Blocked); !got.Wake.Equal(begins) {
		t.Fatalf("wake %s", got.Wake)
	}
	l.in.Now = begins
	l.expect(t, selection.Proceed, "list/fixed", "search/flagged")
}

// A grant can add a destination that the agreement leaves open, for one Candidate and from a later time.
func TestGrants(t *testing.T) {
	d := agreed("list", "a", "b")
	d.Agreements[0].Destinations = nil
	accept(d, "ka", "ra", noon(), "a")
	accept(d, "kb", "rb", noon(), "b")
	l := newLine(selection.Policy{}, d)
	begins := noon().Add(time.Hour)
	l.in.Grants = []selection.Grant{{ID: "g", Design: "list", Candidate: "ka", Destination: destination, At: begins}}
	if got := l.expect(t, selection.Blocked); !got.Wake.Equal(begins) {
		t.Fatalf("wake %s", got.Wake)
	}
	l.in.Now = begins
	got := l.expect(t, selection.Proceed, "list/ka")
	if o := got.Obligations[1]; o.Change != "b" || o.Destination != "" {
		t.Fatalf("obligations %+v", got.Obligations)
	}
	r := l.refused(t, selection.Effect{Batch: got.Batch.ID, ObservedBase: "moved"})
	if r == nil || !strings.Contains(r.Error(), "base") {
		t.Fatalf("refusal %v", r)
	}
	l.in.Instructions = []selection.Instruction{{ID: "hold", At: noon(), Hold: true, Until: begins.Add(time.Hour)}}
	r = l.refusal(t, got.Batch.ID, selection.BlockedHold)
	if !strings.Contains(r.Error(), "next opening 2026-12-23T14:00:00Z") {
		t.Fatalf("refusal %v", r)
	}
}

// Only a missing definition or grant asks somebody for a decision. An owner chose a hold and a revocation.
func TestNeeds(t *testing.T) {
	for detail, tc := range map[string]struct {
		kind selection.BlockerKind
		want string
	}{
		"no publisher is defined":         {selection.BlockedPublisher, "publisher"},
		"destination is not authorized":   {selection.BlockedAuthority, "grant"},
		"grant g expired at noon":         {selection.BlockedAuthority, "grant"},
		"grant g is revoked":              {selection.BlockedAuthority, ""},
		"an instruction holds everything": {selection.BlockedHold, ""},
	} {
		if got := (selection.Blocker{Kind: tc.kind, Detail: detail}).Needs(); got != tc.want {
			t.Errorf("%s needs %q, want %q", detail, got, tc.want)
		}
	}
}

// An assembly stops being ready as soon as one of its Changes moves on, and its other Change is not lost.
func TestPartlySupersededAssembly(t *testing.T) {
	d := agreed("list", "a", "b")
	accept(d, "both", "r1", noon(), "a", "b")
	submit(d, "again", "r2", "a")
	got := newLine(selection.Policy{}, d).expect(t, selection.Idle)
	if e := entry(t, got.Coming, "list", "b"); e.Covers[0].Candidate != "both" ||
		!slices.Equal(kinds(e), []selection.BlockerKind{selection.BlockedAgreement}) {
		t.Fatalf("entry %+v", e)
	}
	if e := entry(t, got.Coming, "list", "a"); len(got.Coming) != 2 || len(e.Blockers) == 0 {
		t.Fatalf("coming %+v", got.Coming)
	}
}

// Work agreed only through acceptance is owed until it is accepted, and is never offered for publication.
func TestAcceptanceOnly(t *testing.T) {
	d := agreed("list", "study")
	d.Changes[0].Commission.Target = "Accepted"
	submit(d, "k", "r", "study")
	review(d, "k", v1.Conclusion_CONCLUSION_ACCEPTED, noon())
	l := newLine(selection.Policy{}, d)
	owed := selection.Obligation{Design: "list", Change: "study", Owed: selection.OwedAcceptance}
	got := l.expect(t, selection.Idle)
	if !slices.Contains(got.Obligations, owed) || len(got.Coming) != 0 {
		t.Fatalf("before the check: %+v", got.Queue)
	}
	check(d, "k", 0, noon())
	got = l.expect(t, selection.Idle)
	if slices.Contains(got.Obligations, owed) || len(got.Ready)+len(got.Coming) != 0 {
		t.Fatalf("after the check: %+v", got.Queue)
	}
}
