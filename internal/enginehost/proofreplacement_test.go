package enginehost

import (
	"errors"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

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
			var names []string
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
