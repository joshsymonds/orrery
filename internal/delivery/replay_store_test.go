package delivery

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/reuse"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestReplayClaimWithoutStore(t *testing.T) {
	c := New(nil, nil, t.TempDir(), "local", nil, nil)
	s := &state{id: "design"}
	a := &v1.CommandAttempt{
		Id:        "second",
		Execution: "consumer",
		Schedule:  &v1.Schedule{Reuse: true},
		Placement: &v1.ProcessPlacement{},
	}
	dir := c.spool(a)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		t.Fatal(err)
	}
	if err := persist(
		filepath.Join(dir, sharedFile),
		reuse.Request{Principal: "project/design", Attempt: a.Execution, Consumer: consumerOf(s.id, a)},
	); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, claimFile)
	if err := os.WriteFile(path, []byte("{"), privateMode); err != nil {
		t.Fatal(err)
	}
	if err := c.chooseService(t.Context(), s, a, &order{}); err == nil || a.Placement.Outcome != "" {
		t.Fatal("accepted unreadable claim", a.Placement, err)
	}
	if err := persist(path, reuse.Decision{Kind: reuse.Join, Attempt: "producer"}); err != nil {
		t.Fatal(err)
	}
	if err := c.chooseService(
		t.Context(),
		s,
		a,
		&order{},
	); err != nil || a.Placement.Outcome != joinedRun ||
		a.Placement.Original != "producer" {
		t.Fatal("lost saved join", a.Placement, err)
	}
}
