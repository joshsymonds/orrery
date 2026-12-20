package enginehost

import (
	"errors"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// A single reviewed invocation reports lint but leaves the other three
// witnesses outstanding. The source receiver need not survive the cut.
func TestReplacementFollowsOutstandingWitnesses(t *testing.T) {
	t.Parallel()
	for _, first := range []string{"lint", "go"} {
		t.Run(first, func(t *testing.T) {
			t.Parallel()
			p := newProofReplay()
			w := &p.work
			w.Completed = nil
			w.Owners = nil
			w.Remaining = []string{"android", "go", "missing"}
			ex := w.Source.Execution
			ex.Members = []string{"lint", "go", "android", "missing"}
			ex.Consumers = nil
			if first == "go" {
				ex.Members[0], ex.Members[1] = ex.Members[1], ex.Members[0]
			}
			for _, name := range ex.Members {
				c := proto.CloneOf(w.Source.Inputs.Receiver)
				c.ConsumerId, c.Obligation = name, name
				ex.Consumers = append(ex.Consumers, c)
				w.Owners = append(w.Owners, proof.Ownership{Receiver: proto.CloneOf(c), Members: []string{name}})
			}
			w.Source.Inputs.Receiver = ex.Consumers[0]
			w.Attempt.Consumers = ex.Consumers
			before := proto.CloneOf(ex)
			driver := runDriver{host: p.host, auth: p.auth, work: *w}
			if err := driver.recover(t.Context(), "missing"); !errors.Is(err, proof.ErrUnavailable) {
				t.Fatalf("recovery did not reach submission: %v", err)
			}
			next := p.recovered.Records[3].GetRequest()
			actual := next.GetExecution()
			names := make([]string, 0, len(actual.Consumers))
			for _, c := range actual.Consumers {
				names = append(names, c.Obligation)
			}
			if actual.Generation != 2 || !slices.Equal(actual.Members, w.Remaining) ||
				!slices.Equal(names, []string{"go", "android", "missing"}) {
				t.Errorf("replacement members %v consumers %v", actual.Members, names)
			}
			if next.Receiver.Obligation != "go" || !proto.Equal(before, ex) {
				t.Errorf("replacement receiver %v, original now %v", next.Receiver, ex)
			}
		})
	}
}

func TestReplacementCheckpoint(t *testing.T) {
	t.Parallel()
	p := newProofReplay()
	w := p.work
	old := w.Owners[0].Receiver
	keep := proto.CloneOf(old)
	keep.ConsumerId = "next"
	all := []*v1.ProofRecord_Consumer{old, keep}
	w.Owners = []proof.Ownership{{Receiver: keep, Members: []string{"missing"}}}
	w.Generation = 2
	w.Attempt = nil
	ex := w.Source.Execution
	ex.Generation, ex.Members, ex.Consumers = 2, []string{"missing"}, all
	attempt := &v1.ProofRecord_Attempt{
		AttemptId: "holder", Capture: "holder", Generation: 2, ManifestId: ex.ManifestId,
		Run: "run", Consumers: all,
	}
	saved := ProofPlacement{Initial: attempt, Current: proto.CloneOf(attempt)}
	key, keyErr := proof.RunConsumerKey(keep)
	if keyErr != nil {
		t.Fatal(keyErr)
	}
	if err := w.RestoreReplacement(map[string]bool{key: true}); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(w.Source.Inputs.Receiver, keep) || len(w.Source.Execution.Consumers) != 1 {
		t.Fatalf("live replacement still addresses settled witnesses: %v", w.Source.Execution)
	}
	narrowed, err := replacementPlacement(w, saved)
	if err != nil {
		t.Fatal(err)
	}
	want := proto.CloneOf(attempt)
	want.Consumers = []*v1.ProofRecord_Consumer{keep}
	if !proto.Equal(narrowed.Initial, want) || !proto.Equal(narrowed.Current, want) ||
		len(saved.Current.Consumers) != 2 || len(saved.Initial.Consumers) != 2 || len(ex.Consumers) != 2 {
		t.Fatal("checkpoint did not preserve physical identity or changed the original")
	}
	again, err := replacementPlacement(w, narrowed)
	if err != nil || !proto.Equal(again.Initial, want) {
		t.Fatalf("already narrowed checkpoint: %v", err)
	}
	saved.Current.Consumers = []*v1.ProofRecord_Consumer{old}
	if _, err = replacementPlacement(w, saved); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("unrelated current placement: %v", err)
	}
}
