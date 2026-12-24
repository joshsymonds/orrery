package selection_test

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/selection"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// at points a line and its Designs at the disposable site.
func (s *site) at(l *line) {
	l.in.Target = selection.Target{Repository: s.repo, Destination: s.target}
	for _, d := range l.in.Designs {
		d.Agreements[0].Repository, d.Agreements[0].Destinations = s.repo, []string{s.target}
	}
}

// Journey 1. A lone accepted Candidate with nothing named to join it goes at once, on the evidence it already has.
func TestJourneySingleton(t *testing.T) {
	s := newSite(t)
	revision := s.commit(t, map[string]string{program: "#!/bin/sh\necho '[]'\n"})
	d := agreed("list", "empty")
	accept(d, "fixed", revision, noon(), "empty")
	l := newLine(selection.Policy{WaitSeconds: 3600, Windows: office()}, d)
	s.at(l)

	got := l.expect(t, selection.Proceed, "list/fixed")
	if !got.Wake.IsZero() || !got.Batch.FrozenAt.Equal(noon()) || len(got.Companions) != 0 {
		t.Fatalf("a singleton waited: %+v", got)
	}
	e := selection.Effect{Batch: got.Batch.ID}
	if err := s.publish(t, l, e, revision); err != nil {
		t.Fatal(err)
	}
	if out := s.run(t); out != "[]" {
		t.Fatalf("installed program printed %s", out)
	}
	l.finish(t, got.Batch.ID, selection.Released)

	// A replay after the batch ended has no effect to start, and nothing is selected again.
	if err := s.publish(t, l, e, revision); err == nil || s.installs != 1 {
		t.Fatalf("replay: %v after %d installations", err, s.installs)
	}
	after := l.expect(t, selection.Idle)
	if len(after.Ready) != 0 || len(d.Reviews) != 1 || len(d.Observations) != 1 {
		t.Fatalf("released work is still queued: %+v", after)
	}
}

// Journey 2. A companion of another Design arrives just before the deadline. Both freeze, and a third cannot join.
func TestJourneyCompanion(t *testing.T) {
	s := newSite(t)
	base := s.commit(t, map[string]string{program: "#!/bin/sh\necho base\n"})
	first := s.commit(t, map[string]string{"bin/empty": "#!/bin/sh\necho '[]'\n"})
	s.git(t, "checkout", "-q", "--detach", base)
	second := s.commit(t, map[string]string{program: "#!/bin/sh\nexec \"$(dirname \"$0\")/list\" \"$1\"\n"})
	assembled := s.commit(t, map[string]string{program: "#!/bin/sh\necho \"assembled $1\"\n"})

	list, search, third := agreed("list", "empty"), agreed("search", "flag"), agreed("third", "late")
	accept(list, "fixed", first, noon(), "empty")
	l := newLine(selection.Policy{WaitSeconds: 3600, Windows: office()}, list, search, third)
	s.at(l)
	l.in.Relations = []selection.Relation{{
		Kind: selection.Companion, Of: ref("list", "empty"), With: ref("search", "flag"), Source: "note-1",
	}}

	got := l.expect(t, selection.Waiting)
	if !got.Wake.Equal(noon().Add(time.Hour)) || !got.Companions[0].Waiting {
		t.Fatalf("wait not explained: %+v", got)
	}
	if e := entry(t, got.Coming, "search", "flag"); e.Uncertain == "" {
		t.Fatalf("arrival without a time is not uncertain: %+v", e)
	}

	l.in.Now = noon().Add(time.Hour - time.Second)
	accept(search, "flagged", second, l.in.Now, "flag")
	got = l.expect(t, selection.Proceed, "list/fixed", "search/flagged")
	frozen := got.Batch.ID

	accept(third, "more", assembled, l.in.Now, "late")
	l.in.Now = l.in.Now.Add(time.Minute)
	got = l.expect(t, selection.Proceed, "list/fixed", "search/flagged")
	if got.Batch.ID != frozen || entry(t, got.Ready, "third", "late").ReadyAt.IsZero() {
		t.Fatalf("a third arrival changed the batch or was lost: %+v", got)
	}

	// The caller publishes the assembly it had accepted, once, for both Designs.
	if err := s.publish(t, l, selection.Effect{Batch: frozen}, assembled); err != nil {
		t.Fatal(err)
	}
	if out := s.run(t, "--new"); out != "assembled --new" || s.installs != 1 {
		t.Fatalf("%q after %d installations", out, s.installs)
	}
	l.finish(t, frozen, selection.Released)
	got = l.expect(t, selection.Proceed, "third/more")
	for _, o := range got.Obligations {
		if o.Owed == selection.OwedRelease && o.Design != "third" {
			t.Fatalf("a shipped Change is still owed: %+v", o)
		}
	}
}

// Journey 3. The companion never arrives. A restart keeps the first deadline, which fires after the window has closed.
func TestJourneyStalledCompanion(t *testing.T) {
	list, search := agreed("list", "empty"), agreed("search", "flag")
	ready := time.Date(2026, 12, 24, 16, 30, 0, 0, time.UTC)
	accept(list, "fixed", "r1", ready, "empty")
	l := newLine(selection.Policy{WaitSeconds: 3600, Windows: office()}, list, search)
	l.in.Relations = []selection.Relation{{
		Kind: selection.Companion, Of: ref("list", "empty"), With: ref("search", "flag"), Source: "note-1",
	}}
	deadline := ready.Add(time.Hour)

	l.in.Now = ready
	if got := l.expect(t, selection.Waiting); !got.Wake.Equal(deadline) {
		t.Fatalf("wake %s, want %s", got.Wake, deadline)
	}
	// A longer policy, a repeated check and another ready Design arrive while the controller is down.
	l.in.Now = ready.Add(40 * time.Minute)
	l.in.Policies[0].Version, l.in.Policies[0].WaitSeconds = "policy-2", 7200
	check(list, "fixed", 0, l.in.Now)
	other := agreed("other", "more")
	accept(other, "extra", "r3", l.in.Now, "more")
	l.in.Designs = append(l.in.Designs, other)
	got := l.expect(t, selection.Waiting)
	if !got.Wake.Equal(deadline) || !entry(t, got.Ready, "list", "empty").ReadyAt.Equal(ready) {
		t.Fatalf("restart moved the deadline to %s", got.Wake)
	}

	// The next opening after a Thursday evening is Friday morning.
	l.in.Now = deadline
	opening := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	got = l.expect(t, selection.Scheduled, "list/fixed", "other/extra")
	if !got.Wake.Equal(opening) {
		t.Fatalf("opening %s, want %s", got.Wake, opening)
	}
	batch := got.Batch.ID
	if r := l.refusal(t, batch, selection.BlockedWindow); !r.Wake.Equal(opening) {
		t.Fatalf("refusal wakes at %s", r.Wake)
	}
	l.in.Now = opening
	l.expect(t, selection.Proceed, "list/fixed", "other/extra")
	if r := l.refused(t, selection.Effect{Batch: batch}); r != nil {
		t.Fatal(r)
	}

	// A hold, an expired grant and an undefined publisher each stop the effect, and none changes the batch.
	lifted := opening.Add(time.Hour)
	l.in.Instructions = []selection.Instruction{{ID: "hold", Hold: true, At: opening, Until: lifted}}
	if r := l.refusal(t, batch, selection.BlockedHold); !r.Wake.Equal(lifted) {
		t.Fatalf("hold ends at %s", r.Wake)
	}
	if got = l.expect(t, selection.Blocked, "list/fixed", "other/extra"); !got.Wake.Equal(lifted) {
		t.Fatalf("hold wakes at %s", got.Wake)
	}
	l.in.Instructions = nil
	l.in.Grants = []selection.Grant{{
		ID: "g", Design: "list", Destination: destination, At: ready, Expires: opening,
	}}
	l.refusal(t, batch, selection.BlockedAuthority)
	l.in.Grants = nil
	l.in.Policies[0].Publisher = ""
	l.refusal(t, batch, selection.BlockedPublisher)
	l.in.Policies[0].Publisher = "local"
	l.expect(t, selection.Proceed, "list/fixed", "other/extra")
}

// Journey 4. The target moves after approval, and then two members prove to conflict. Unrelated work still ships.
func TestJourneyMovedBase(t *testing.T) {
	s := newSite(t)
	revision := s.commit(t, map[string]string{program: "#!/bin/sh\necho one\n"})
	list, search, other := agreed("list", "empty"), agreed("search", "flag"), agreed("other", "more")
	accept(list, "fixed", revision, noon(), "empty")
	accept(search, "flagged", "r2", noon().Add(time.Second), "flag")
	l := newLine(selection.Policy{Limit: 2}, list, search)
	s.at(l)
	l.in.Now = noon().Add(time.Minute)

	batch := l.expect(t, selection.Proceed, "list/fixed", "search/flagged").Batch.ID
	moved := selection.Effect{Batch: batch, AcceptedBase: "b1", ObservedBase: "b2"}
	if err := s.publish(t, l, moved, revision); err == nil || s.installs != 0 {
		t.Fatalf("stale update: %v after %d installations", err, s.installs)
	}
	if r := l.refused(t, moved); r.Blockers[0].Kind != selection.BlockedBase || !r.Wake.IsZero() {
		t.Fatalf("a moved base is not a matter of time: %v", r)
	}

	l.in.Relations = []selection.Relation{{
		Kind: selection.Conflicts, Of: ref("search", "flag"), With: ref("list", "empty"), Source: "assembly-1",
		Reason: "both edit list.go",
	}}
	l.refusal(t, batch, selection.BlockedConflict)
	l.expect(t, selection.Blocked, "list/fixed", "search/flagged")
	l.finish(t, batch, selection.Dissolved)
	accept(other, "extra", "r3", l.in.Now, "more")
	l.in.Designs = append(l.in.Designs, other)
	s.at(l)
	got := l.expect(t, selection.Proceed, "list/fixed", "other/extra")
	if waiting := entry(t, got.Ready, "search", "flag"); !waiting.ReadyAt.Equal(noon().Add(time.Second)) {
		t.Fatalf("dissolving lost the first readiness: %+v", waiting)
	}
	if got.Batch.ID == batch {
		t.Fatal("a new batch reused an identity")
	}
	if err := s.publish(t, l, selection.Effect{Batch: batch}, revision); err == nil {
		t.Fatal("the dissolved batch still published")
	}
	l.finish(t, got.Batch.ID, selection.Released)

	// The Engineer's correction ships only once it is accepted itself.
	submit(search, "corrected", "r4", "flag")
	review(search, "corrected", v1.Conclusion_CONCLUSION_ACCEPTED, l.in.Now)
	l.expect(t, selection.Idle)
	check(search, "corrected", 0, l.in.Now)
	l.expect(t, selection.Proceed, "search/corrected")
}
