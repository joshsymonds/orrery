package knowledge

import (
	"os"
	"slices"
	"testing"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// example loads a Design at its second revision. Changes render and transport were first combined in candidate k1, which
// a Reviewer refused, and then in k2, which is under Review and has reached one destination. Change audit is unrelated
// and has its own candidate k9.
func example(t *testing.T) *v1.Design {
	t.Helper()
	text, err := os.ReadFile("testdata/design.txtpb")
	if err != nil {
		t.Fatal(err)
	}
	d := new(v1.Design)
	if err = prototext.Unmarshal(text, d); err != nil {
		t.Fatal(err)
	}
	return d
}

// invocation returns the actor with the given id as the Design records it.
func invocation(t *testing.T, d *v1.Design, id string) *v1.Invocation {
	t.Helper()
	i := slices.IndexFunc(d.Invocations, func(i *v1.Invocation) bool { return i.Id == id })
	if i < 0 {
		t.Fatalf("fixture has no invocation %s", id)
	}
	return d.Invocations[i]
}

func same(t *testing.T, want, got proto.Message) {
	t.Helper()
	if !proto.Equal(want, got) {
		t.Fatalf("want %s\ngot %s", prototext.Format(want), prototext.Format(got))
	}
}
