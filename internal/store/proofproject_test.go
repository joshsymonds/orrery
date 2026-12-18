package store

import (
	"context"
	"errors"
	"testing"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

type waitingProject struct {
	traceAccess
	started chan struct{}
	result  chan struct{}
}

func (p *waitingProject) ProofProject(
	ctx context.Context,
	_ ChangeRow,
	head *v1.ProofsGetResponse_Identity,
	_ string,
) ([]*contextEntry, error) {
	p.started <- struct{}{}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.result:
		head.Tree = "resolved"
		return []*contextEntry{{Fact: &v1.ProofsGetResponse_Entry_Identity{Identity: head}}}, nil
	}
}

func (p *waitingProject) read(ctx context.Context, f traceFixture, section string) (*v1.ProofsGetResponse, error) {
	access := p.access()
	access.Authorizer = p
	req := f.root()
	req.Selector = &v1.ProofsGetRequest_Context{Context: &v1.ProofsGetRequest_ContextSelector{Section: section}}
	return f.store.ReadProofs(ctx, access, req)
}

// Hold all Git results until the inbox dispatch and device reads finish.
func TestProofProjectDispatch(t *testing.T) {
	f, _ := traceStore(t)
	f.append(t, f.submission("inventory", 0, f.definitions(t)...))
	s := f.store
	if _, err := s.RegisterDevice(t.Context(), "device", "owner", "web", "browser", epicCreated()); err != nil {
		t.Fatal(err)
	}
	for range readConns {
		if _, err := s.QueueWork(
			t.Context(),
			"host",
			fleetv1.WorkKind_WORK_KIND_GIT,
			WorkOwner{},
			[]byte("git"),
			epicCreated(),
		); err != nil {
			t.Fatal(err)
		}
	}
	{
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		p := &waitingProject{started: make(chan struct{}, readConns), result: make(chan struct{})}
		finished := make(chan struct{}, readConns)
		for i := range readConns {
			go func() {
				page, err := p.read(ctx, f, []string{"comparisons", "gates"}[i%2])
				if ctx.Err() != nil {
					return
				}
				finished <- struct{}{}
				entries := page.GetContext().GetEntries()
				if err != nil || len(entries) == 0 || entries[0].GetIdentity().GetTree() != "resolved" {
					t.Errorf("proof read: %v, %v", page, err)
				}
			}()
		}
		for range readConns {
			select {
			case <-p.started:
			case <-finished:
				t.Fatal("proof returned before reaching Git")
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
		dispatched, device := make(chan bool, 1), make(chan bool, 1)
		go func() {
			items, err := s.UnsettledWork(ctx, "host")
			if err == nil {
				items, err = s.ClaimWork(ctx, "host", inboxIDs(items), epicCreated())
			}
			dispatched <- err == nil && len(items) == readConns
		}()
		go func() {
			_, err := s.Device(ctx, "device")
			device <- err == nil
		}()
		if !<-dispatched || !<-device {
			t.Fatalf("dispatch or device blocked waiting for Git, pool=%+v", s.read.Stats())
		}
		close(p.result)
		for range readConns {
			select {
			case <-finished:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
		if len(p.started) != 0 {
			t.Fatal("unexpected additional project reads")
		}
	}
}

func TestProofProjectRevalidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"unrelated append", nil},
		{"stored base", proof.ErrStale},
		{"receiver", proof.ErrStale},
		{"access", proof.ErrForbidden},
		{"cancel", context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, other := traceStore(t)
			f.append(t, f.submission("inventory", 0, f.definitions(t)...))
			snapshot := f.read(t, f.root()).Snapshot
			{
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				p := &waitingProject{started: make(chan struct{}, 1), result: make(chan struct{})}
				var page *v1.ProofsGetResponse
				var err error
				done := make(chan struct{})
				go func() { defer close(done); page, err = p.read(ctx, f, "comparisons") }()
				select {
				case <-p.started:
				case <-done:
					t.Fatalf("no project read: %v", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				switch tc.name {
				case "unrelated append":
					other.append(t, other.submission("other", 0, other.definitions(t)...))
				case "stored base":
					proofExec(t, f.store, "UPDATE epics SET stored_base='replacement' WHERE id=$1", f.scope.Change)
				case "receiver":
					proofExec(t, f.store, "UPDATE epic_tasks SET attempt=2 WHERE epic=$1", f.scope.Change)
				case "access":
					p.deny = f.scope.Change
				case "cancel":
					cancel()
				}
				if tc.name != "cancel" {
					close(p.result)
				}
				<-done
				if tc.want == nil {
					if err != nil || page.GetSnapshot() != snapshot {
						t.Fatalf("snapshot changed during Git: %v, %v", page, err)
					}
				} else if page != nil || !errors.Is(err, tc.want) {
					t.Fatalf("page returned=%t, got %v, want %v", page != nil, err, tc.want)
				}
			}
		})
	}
}
