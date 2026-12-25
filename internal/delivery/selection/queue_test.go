package selection_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/selection"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// Every accepted Change whose checks passed is ready, and the reason that each other one is not comes from its record.
func TestComingStates(t *testing.T) {
	for _, tc := range []struct {
		name   string
		record func(d *v1.Design)
		want   selection.BlockerKind
	}{
		{"unsubmitted", func(*v1.Design) {}, selection.BlockedWork},
		{"unreviewed", func(d *v1.Design) {
			submit(d, "k", "r", "c")
			check(d, "k", 0, noon())
		}, selection.BlockedReview},
		{"changes requested", func(d *v1.Design) {
			submit(d, "k", "r", "c")
			review(d, "k", v1.Conclusion_CONCLUSION_CHANGES_REQUESTED, noon())
			check(d, "k", 0, noon())
		}, selection.BlockedReview},
		{"check pending", func(d *v1.Design) {
			submit(d, "k", "r", "c")
			review(d, "k", v1.Conclusion_CONCLUSION_ACCEPTED, noon())
		}, selection.BlockedCheck},
		{"check failed", func(d *v1.Design) {
			submit(d, "k", "r", "c")
			review(d, "k", v1.Conclusion_CONCLUSION_ACCEPTED, noon())
			check(d, "k", 1, noon())
		}, selection.BlockedCheck},
		{"check on another revision", func(d *v1.Design) {
			accept(d, "k", "r", noon(), "c")
			d.Observations[0].Revision = "other"
		}, selection.BlockedCheck},
		{"new required check", func(d *v1.Design) {
			accept(d, "k", "r", noon(), "c")
			d.Agreements[0].Checks = append(d.Agreements[0].Checks, "just check")
		}, selection.BlockedCheck},
		{"amended agreement", func(d *v1.Design) {
			accept(d, "k", "r", noon(), "c")
			d.Agreements = append(d.Agreements, proto.CloneOf(d.Agreements[0]))
			d.Generation = 2
		}, selection.BlockedAgreement},
		{"includes acceptance only work", func(d *v1.Design) {
			d.Changes = append(d.Changes, &v1.Change{Commission: &v1.Commission{Id: "a", Target: "Accepted"}, Generation: 1})
			accept(d, "k", "r", noon(), "c", "a")
		}, selection.BlockedScope},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := agreed("list", "c")
			tc.record(d)
			got := newLine(selection.Policy{}, d).expect(t, selection.Idle)
			if len(got.Ready) != 0 {
				t.Fatalf("ready: %+v", got.Ready)
			}
			if e := entry(t, got.Coming, "list", "c"); !slices.Contains(kinds(e), tc.want) || e.Uncertain == "" {
				t.Fatalf("entry %+v, want %s", e, tc.want)
			}
		})
	}
}

// A retained Candidate keeps the evidence and the readiness of the generation that assessed it.
func TestRetainedCandidate(t *testing.T) {
	d := agreed("list", "c")
	accept(d, "k", "r", noon(), "c")
	d.Agreements = append(d.Agreements, proto.CloneOf(d.Agreements[0]))
	d.Generation, d.Candidates[0].RetainedGeneration, d.Changes[0].Generation = 2, 2, 2
	l := newLine(selection.Policy{}, d)
	l.in.Now = noon().Add(time.Hour)
	if got := l.expect(t, selection.Proceed, "list/k"); !got.Batch.Members[0].ReadyAt.Equal(noon()) {
		t.Fatalf("ready at %s", got.Batch.Members[0].ReadyAt)
	}
}

// Accepted work that cannot be published yet is ready and says why, and it does not hold back other work.
func TestReadyBlockers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		record func(l *line, d *v1.Design)
		want   selection.BlockerKind
	}{
		{"no destination granted", func(_ *line, d *v1.Design) {
			d.Agreements[0].Destinations = nil
		}, selection.BlockedAuthority},
		{"destination withdrawn after submission", func(_ *line, d *v1.Design) {
			d.Candidates[0].Submission.Destinations = []string{destination}
			d.Agreements[0].Destinations = nil
		}, selection.BlockedAuthority},
		{"grant revoked", func(l *line, _ *v1.Design) {
			l.in.Grants = []selection.Grant{
				{ID: "new", Design: "list", Destination: destination, At: noon(), Revoked: true},
				{ID: "old", Design: "list", Destination: destination, At: noon().Add(-time.Hour)},
			}
		}, selection.BlockedAuthority},
		{"paused", func(_ *line, d *v1.Design) {
			d.Execution = v1.ExecutionIntent_EXECUTION_INTENT_PAUSED
		}, selection.BlockedExecution},
		{"held", func(l *line, _ *v1.Design) {
			l.in.Instructions = []selection.Instruction{{
				ID: "hold", At: noon(), Hold: true, Scope: selection.Scope{Design: "list", Change: "c"},
			}}
		}, selection.BlockedHold},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, other := agreed("list", "c"), agreed("other", "more")
			accept(d, "k", "r1", noon().Add(-time.Hour), "c")
			accept(other, "extra", "r2", noon(), "more")
			l := newLine(selection.Policy{}, d, other)
			tc.record(l, d)
			got := l.expect(t, selection.Proceed, "other/extra")
			if e := entry(t, got.Ready, "list", "c"); !slices.Equal(kinds(e), []selection.BlockerKind{tc.want}) {
				t.Fatalf("blockers %+v, want %s", e.Blockers, tc.want)
			}
			l.in.Designs = []*v1.Design{d}
			l.saved = nil
			l.expect(t, selection.Blocked)
		})
	}
}

// Two Designs that accepted one commit share its publication, and each keeps the rest of what it owes.
func TestSharedWorkAndObligations(t *testing.T) {
	first, second := agreed("list", "empty", "sorted"), agreed("search", "same")
	first.Agreements[0].Destinations = append(first.Agreements[0].Destinations, "/private/bin/other")
	first.Changes = append(first.Changes, &v1.Change{
		Commission: &v1.Commission{Id: "study", Target: "Accepted"}, Generation: 1,
	})
	accept(first, "fixed", "shared", noon(), "empty")
	accept(second, "same", "shared", noon().Add(time.Minute), "same")
	l := newLine(selection.Policy{Limit: 1}, first, second)
	l.in.Now = noon().Add(time.Hour)

	got := l.expect(t, selection.Proceed, "list/fixed", "search/same")
	if len(got.Ready) != 1 || len(got.Batch.Members) != 1 || !got.Ready[0].ReadyAt.Equal(noon()) {
		t.Fatalf("shared work counted twice: %+v", got.Ready)
	}
	if entry(t, got.Coming, "list", "sorted").Phase != "engineering" || len(got.Coming) != 1 {
		t.Fatalf("coming %+v", got.Coming)
	}
	want := []selection.Obligation{
		{Design: "list", Change: "empty", Owed: selection.OwedRelease, Destination: destination, Batch: got.Batch.ID},
		{Design: "list", Change: "empty", Owed: selection.OwedRelease, Destination: "/private/bin/other"},
		{Design: "list", Change: "sorted", Owed: selection.OwedRelease, Destination: destination},
		{Design: "list", Change: "sorted", Owed: selection.OwedRelease, Destination: "/private/bin/other"},
		{Design: "list", Change: "study", Owed: selection.OwedAcceptance},
		{Design: "list", Owed: selection.OwedFulfillment},
		{Design: "search", Change: "same", Owed: selection.OwedRelease, Destination: destination, Batch: got.Batch.ID},
		{Design: "search", Owed: selection.OwedFulfillment},
	}
	if !slices.Equal(got.Obligations, want) {
		t.Fatalf("obligations %+v", got.Obligations)
	}

	// A released receipt in the record settles only its own destination.
	release(first, "fixed", l.in.Now, true, destination)
	release(second, "same", l.in.Now, true, destination)
	got = l.expect(t, selection.Idle)
	if len(got.Ready) != 0 || got.Obligations[0].Destination != "/private/bin/other" {
		t.Fatalf("after release: %+v", got)
	}
}

// Shared work whose second Design lacks authority still ships for the first, and stays owed to the second.
func TestSharedWorkWithoutAuthority(t *testing.T) {
	first, second := agreed("list", "empty"), agreed("search", "same")
	accept(first, "fixed", "shared", noon(), "empty")
	accept(second, "same", "shared", noon(), "same")
	second.Agreements[0].Destinations = nil
	got := newLine(selection.Policy{}, first, second).expect(t, selection.Proceed, "list/fixed")
	if e := entry(
		t,
		got.Ready,
		"search",
		"same",
	); !slices.Equal(
		kinds(e),
		[]selection.BlockerKind{selection.BlockedAuthority},
	) {
		t.Fatalf("second Design %+v", e)
	}
}

// An uncertain publication stays visible, a confirmed one satisfies later work, and a closed Design owes nothing.
func TestPublishedWork(t *testing.T) {
	done, next := agreed("done", "base"), agreed("next", "top")
	accept(done, "k", "r1", noon(), "base")
	accept(next, "n", "r2", noon(), "top")
	release(done, "k", noon(), false, destination)
	l := newLine(selection.Policy{}, done, next)
	l.in.Relations = []selection.Relation{{
		Kind: selection.Requires, Of: ref("next", "top"), With: ref("done", "base"), Source: "note",
	}}
	done.Execution = v1.ExecutionIntent_EXECUTION_INTENT_PAUSED
	got := l.expect(t, selection.Blocked)
	if entry(t, got.Ready, "done", "base").Uncertain == "" {
		t.Fatalf("lost reply is hidden: %+v", got.Ready)
	}
	release(done, "k", noon(), true, destination)
	done.Releases = done.Releases[1:]
	done.Delivered = &v1.Fulfillment{}
	got = l.expect(t, selection.Proceed, "next/n")
	if e := entry(t, got.Ready, "next", "top"); !e.Dependencies[0].Met {
		t.Fatalf("published dependency unmet: %+v", e)
	}
	if slices.ContainsFunc(got.Obligations, func(o selection.Obligation) bool { return o.Design == "done" }) {
		t.Fatal("a Delivered Design owes something")
	}
}

// Drafts, other repositories and other destinations have no place in this queue.
func TestUnrelatedRecords(t *testing.T) {
	elsewhere, remote := agreed("elsewhere", "c"), agreed("remote", "c")
	accept(elsewhere, "k", "r", noon(), "c")
	accept(remote, "k", "r", noon(), "c")
	elsewhere.Agreements[0].Repository = "/projects/other"
	remote.Candidates[0].Submission.Destinations = []string{"/private/bin/other"}
	remote.Agreements[0].Destinations = append(remote.Agreements[0].Destinations, "/private/bin/other")
	draft := &v1.Design{Draft: &v1.AgreeRequest{DesignId: "draft"}}
	got := newLine(selection.Policy{}, elsewhere, remote, draft).expect(t, selection.Idle)
	if len(got.Ready)+len(got.Coming) != 0 {
		t.Fatalf("queue %+v", got.Queue)
	}
}

func TestInvalidInput(t *testing.T) {
	for name, spoil := range map[string]func(in *selection.Input){
		"no time":        func(in *selection.Input) { in.Now = time.Time{} },
		"no target":      func(in *selection.Input) { in.Target.Destination = "" },
		"unversioned":    func(in *selection.Input) { in.Policies[0].Version = "" },
		"negative wait":  func(in *selection.Input) { in.Policies[0].WaitSeconds = -1 },
		"negative limit": func(in *selection.Input) { in.Policies[0].Limit = -1 },
		"ambiguous":      func(in *selection.Input) { in.Policies = append(in.Policies, in.Policies[0]) },
		"policy scope":   func(in *selection.Input) { in.Policies[0].Scope.Design = "list" },
		"unknown day": func(in *selection.Input) {
			in.Policies[0].Windows = []selection.Window{{Days: []string{"noday"}, Start: "09:00", End: "10:00"}}
		},
		"unknown time": func(in *selection.Input) { in.Policies[0].Windows = []selection.Window{{Start: "9am", End: "10:00"}} },
		"unknown zone": func(in *selection.Input) {
			in.Policies[0].Windows = []selection.Window{{Start: "09:00", End: "10:00", Zone: "Mars/Base"}}
		},
		"instruction id": func(in *selection.Input) { in.Instructions = []selection.Instruction{{Hold: true}} },
		"bare change": func(in *selection.Input) {
			in.Instructions = []selection.Instruction{{ID: "i", Scope: selection.Scope{Change: "c"}}}
		},
		"negative owner": func(in *selection.Input) { in.Instructions = []selection.Instruction{{ID: "i", Limit: new(-1)}} },
		"unnamed grant":  func(in *selection.Input) { in.Grants = []selection.Grant{{Design: "list"}} },
		"no source": func(in *selection.Input) {
			in.Relations = []selection.Relation{{Kind: selection.Requires, Of: ref("a", "b"), With: ref("c", "d")}}
		},
		"unknown kind": func(in *selection.Input) {
			in.Relations = []selection.Relation{{Kind: "near", Of: ref("a", "b"), With: ref("c", "d"), Source: "s"}}
		},
		"itself": func(in *selection.Input) {
			in.Relations = []selection.Relation{{Kind: selection.Requires, Of: ref("a", "b"), With: ref("a", "b"), Source: "s"}}
		},
		"repeated design": func(in *selection.Input) { in.Designs = append(in.Designs, in.Designs[0]) },
		"another state":   func(in *selection.Input) { in.State.Target = selection.Target{Repository: "/a", Destination: "/b"} },
	} {
		t.Run(name, func(t *testing.T) {
			in := newLine(selection.Policy{}, agreed("list", "c")).in
			spoil(&in)
			if _, _, err := selection.Decide(in); !errors.Is(err, selection.ErrInvalid) {
				t.Fatalf("Decide: %v", err)
			}
			if err := selection.Validate(in, selection.Effect{}); !errors.Is(err, selection.ErrInvalid) {
				t.Fatalf("Validate: %v", err)
			}
		})
	}
}

// One commit that two Designs accepted ships in turn when a relation keeps them out of one batch.
func TestSharedCommitInConflict(t *testing.T) {
	first, second := agreed("list", "empty"), agreed("search", "same")
	accept(first, "fixed", "shared", noon(), "empty")
	accept(second, "same", "shared", noon(), "same")
	l := newLine(selection.Policy{}, first, second)
	l.in.Relations = []selection.Relation{{
		Kind: selection.Conflicts, Of: selection.ChangeRef{Design: "list", Change: "empty"},
		With: selection.ChangeRef{Design: "search", Change: "same"}, Source: "controller",
	}}
	batch := l.expect(t, selection.Proceed, "list/fixed").Batch.ID
	l.finish(t, batch, selection.Released)
	release(first, "fixed", l.in.Now, true, destination)
	l.expect(t, selection.Proceed, "search/same")
}

// A caller can say that a required Change was published where this target's records do not show it.
func TestRequirementMetElsewhere(t *testing.T) {
	d := agreed("client", "call")
	accept(d, "ready", "new", noon(), "call")
	l := newLine(selection.Policy{}, d)
	server := selection.ChangeRef{Design: "server", Change: "answer"}
	l.in.Relations = []selection.Relation{
		{
			Kind:   selection.Requires,
			Of:     selection.ChangeRef{Design: "client", Change: "call"},
			With:   server,
			Source: "engineer",
		},
	}
	l.expect(t, selection.Blocked)
	l.in.Met = []selection.ChangeRef{server}
	if got := l.expect(t, selection.Proceed, "client/ready"); !got.Ready[0].Dependencies[0].Met {
		t.Fatalf("the dependency is shown as open: %+v", got.Ready[0].Dependencies)
	}
}

// A check before a later write asks for grants, windows and holds again, and a restoration obeys only the holds.
func TestCheckLaterWrites(t *testing.T) {
	covers := []selection.Covered{{Design: "list", Candidate: "fixed", Changes: []string{"empty"}}}
	l := newLine(selection.Policy{Windows: office()})
	check := func(restoring, granted bool, want ...selection.BlockerKind) {
		t.Helper()
		got, err := selection.Check(l.load(t), covers, restoring)
		var kinds []selection.BlockerKind
		if refusal, ok := errors.AsType[*selection.RefusedError](err); ok {
			for _, b := range refusal.Blockers {
				kinds = append(kinds, b.Kind)
			}
		} else if err != nil {
			t.Fatal(err)
		}
		if got != granted || !slices.Equal(kinds, want) {
			t.Fatalf("granted %v and refused %v, want %v and %v", got, kinds, granted, want)
		}
	}
	check(false, true)
	l.in.Now = noon().Add(8 * time.Hour)
	check(false, true, selection.BlockedWindow)
	check(true, true)
	l.in.Now = noon()
	l.in.Grants = []selection.Grant{{ID: "no", Design: "list", Destination: destination, At: noon(), Revoked: true}}
	check(false, false, selection.BlockedAuthority)
	check(true, false)
	l.in.Instructions = []selection.Instruction{{ID: "stop", Hold: true}}
	check(true, false, selection.BlockedHold)
}

// No instruction raises a limit above what the project can establish.
func TestCeilingOutranksInstructions(t *testing.T) {
	first, second := agreed("list", "empty"), agreed("search", "same")
	accept(first, "fixed", "one", noon(), "empty")
	accept(second, "same", "two", noon(), "same")
	l := newLine(selection.Policy{Ceiling: 1}, first, second)
	none := 0
	l.in.Instructions = []selection.Instruction{{ID: "all", Authority: "owner", Limit: &none}}
	l.expect(t, selection.Proceed, "list/fixed")
}
