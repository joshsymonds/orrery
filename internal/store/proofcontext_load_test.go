package store

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

type heldProofPolicy struct {
	release chan struct{}
	entered chan struct{}
}

func (p heldProofPolicy) AuthorizeProof(
	ctx context.Context, _ proof.Principal, _ *proofScope, _ *proofOutput,
) error {
	select {
	case p.entered <- struct{}{}:
	default:
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.release:
		return nil
	}
}

// Block inside the transaction so a fast machine cannot hide pool starvation.
func TestProofContextSessionHost(t *testing.T) {
	f, _ := traceStore(t)
	f.append(t, f.submission("context", 0, f.definitions(t)...))
	s := f.store
	if err := s.SyncPane(
		t.Context(),
		"-L orrery",
		Pane{Host: "ctl", ID: "ctl-1", Pane: "%1"},
		epicCreated(),
	); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	policy := heldProofPolicy{release: make(chan struct{}), entered: make(chan struct{}, 1)}
	access := new(traceAccess).access()
	access.Authorizer = policy
	done := make(chan error, readConns)
	for range readConns {
		go func() {
			_, err := proof.BuildContext(ctx, s, access, "verification", f.root())
			done <- err
		}()
	}
	select {
	case <-policy.entered:
	case err := <-done:
		t.Fatalf("proof returned before authorization: %v", err)
	}
	if s.contextRead.Stats().InUse == 0 || s.read.Stats().InUse != 0 || len(done) != 0 {
		t.Fatalf("context pool %+v, session pool %+v", s.contextRead.Stats(), s.read.Stats())
	}
	checkBusySessionRouting(t, s)
	close(policy.release)
	for range readConns {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func checkBusySessionRouting(t *testing.T, s *Store) {
	t.Helper()
	release := (slowCallFixture{store: s}).holdReadConnections(t)
	defer release()
	routeCtx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	host, found, err := s.SessionHost(routeCtx, "ctl-1")
	if err != nil || !found || host != "ctl" {
		t.Fatalf("session host %q found %v: %v", host, found, err)
	}
	place, found, err := s.SessionPlace(routeCtx, "ctl-1")
	if err != nil || !found || place.Host != host {
		t.Fatalf("session place %+v found %v: %v", place, found, err)
	}
}

func TestProofContextScopeChecks(t *testing.T) {
	f, _ := traceStore(t)
	records := f.definitions(t)
	for i := range 128 {
		record := proto.CloneOf(records[1])
		record.Id = fmt.Sprintf("inventory-%d", i)
		records = append(records, record)
	}
	first := f.append(t, f.submission("context", 0, records...))
	var statements []string
	f.store.contextRead.report = func(call Call) { statements = call.Queries }
	policy := &poolPolicy{store: f.store}
	access := new(traceAccess).access()
	access.Authorizer = policy
	query := f.root()
	query.PageSize = proof.ContextPageSize
	query.Selector = &v1.ProofsGetRequest_Context{Context: &v1.ProofsGetRequest_ContextSelector{Section: "index"}}
	read := func() *v1.ProofsGetResponse {
		t.Helper()
		policy.members = nil
		statements = nil
		page, err := f.store.ReadProofs(t.Context(), access, query)
		if err != nil {
			t.Fatal(err)
		}
		if len(statements) == 0 || slices.Contains(statements, "GetProofRecord") {
			t.Fatalf("expected bulk history read, got %v", statements)
		}
		if len(policy.members) != 2 {
			t.Fatalf(
				"got %d checks for %d records, want root and one distinct scope",
				len(policy.members),
				len(records),
			)
		}
		return page
	}
	page := read()
	if page.Continuation == "" {
		t.Fatal("missing continuation")
	}
	original := proto.CloneOf(page)
	page.Context.Entries[0].Consumer.Scope.Repository = "caller edit"
	later := proto.CloneOf(records[1])
	later.Id = "later"
	f.append(t, f.submission("later", first.Sequence, later))
	read() // Warm the shared prefix past the historical cursor.
	query.Snapshot = original.Snapshot
	if !proto.Equal(read(), original) {
		t.Fatal("page changed after caller edit or newer write")
	}
	query.Continuation = original.Continuation
	next := read()
	query.Continuation = ""
	query.GetContext().Focus = next.Context.Entries[0].Key
	if !proto.Equal(read().Context.Entries[0], next.Context.Entries[0]) {
		t.Fatal("focus did not select the same entry on the second page")
	}
}

func TestProofApplicationOffGeneralReaders(t *testing.T) {
	f, in := applicationFixture(t, false)
	var general, contextCalls int
	f.store.read.report = func(Call) { general++ }
	f.store.contextRead.report = func(Call) { contextCalls++ }
	prepareApplication(t, f, in)
	if general != 0 || contextCalls != 1 {
		t.Fatalf("application took %d general and %d context reads", general, contextCalls)
	}
}
