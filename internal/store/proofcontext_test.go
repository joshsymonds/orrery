package store

import (
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

func TestProofContextPages(t *testing.T) {
	f, foreign := traceStore(t)
	records := f.definitions(t)
	m := records[1].GetManifest()
	m.Dependencies = []*v1.ProofRecord_Input{
		{Name: "first", State: traceOK},
		{Name: "late", Identity: "v2", State: traceOK},
	}
	run := f.physical(t, "0", f.primary)
	run[1].GetObservation().Cost = nil
	records = append(records, run...)
	f.append(t, f.submission("context", 0, records...))
	req := f.root()
	req.PageSize = 1
	section := &v1.ProofsGetRequest_ContextSelector{Section: "dependencies"}
	req.Selector = &v1.ProofsGetRequest_Context{Context: section}
	first := f.read(t, req)
	req.Snapshot, req.Continuation = first.Snapshot, first.Continuation
	if req.Continuation == "" || !proto.Equal(f.read(t, req).Context.Entries[0].GetDependency(), m.Dependencies[1]) {
		t.Fatal(first)
	}
	f.deny(t, (&traceAccess{deny: f.scope.Change}).access(), req, proof.ErrForbidden)
	req.Root = foreign.root().Root
	f.deny(t, new(traceAccess).access(), req, proof.ErrStale)
	req.Root = f.root().Root
	section.Section = "history"
	f.deny(t, new(traceAccess).access(), req, proof.ErrStale)
	req.Continuation = ""
	history := f.read(t, req).Context.Entries[0].GetHistory()
	if history.ObservationId != run[1].Id || history.Cost != nil || history.Failure == "" ||
		history.GateVersion != f.pin.SHA256 {
		t.Fatal(history)
	}
	section.Section = "gates"
	gate := f.read(t, req).Context.Entries[0]
	if gate.Consumer.Scope.Base != f.scope.Base || gate.GetGate().Declaration.GitObject != f.pin.GitObject ||
		gate.GetGate().Version != f.pin.SHA256 {
		t.Fatal(gate)
	}
	section.Focus = gate.Key
	if !proto.Equal(f.read(t, req).Context.Entries[0], gate) {
		t.Fatal("focus drift")
	}
	section.Focus += "x"
	f.deny(t, new(traceAccess).access(), req, proof.ErrStale)

	other := foreign.append(t, foreign.submission("initial", 0, foreign.definitions(t)...))
	foreign.append(
		t,
		foreign.submission("share", other.Sequence, foreign.edge("shared", foreign.primary, "bread", run[1].Id)),
	)
	linked := foreign.root()
	linked.Selector = &v1.ProofsGetRequest_Context{Context: &v1.ProofsGetRequest_ContextSelector{Section: "index"}}
	linked.PageSize = 1
	page := foreign.read(t, linked)
	linked.Snapshot, linked.Continuation = page.Snapshot, page.Continuation
	foreign.deny(t, (&traceAccess{deny: f.scope.Change}).access(), linked, proof.ErrForbidden)
	proofExec(t, f.store, "UPDATE epic_tasks SET attempt=2 WHERE epic=?", f.scope.Change)
	section.Focus = ""
	f.deny(t, new(traceAccess).access(), req, proof.ErrStale)
}
