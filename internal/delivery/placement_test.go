package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

func placementSteps(hosts hostexec.Map) *enginehost.Steps {
	return enginehost.NewSteps(enginehost.StepsConfig{Host: "local", Hosts: hosts})
}

func TestPlacementPausedCorrection(t *testing.T) {
	f := newCheckFixture(t, "true")
	s := f.state(t)
	s.agreement().AuthorizeWork = true
	s.Execution = paused
	i := s.Invocations[0]
	i.Generation = 1
	i.State = ended
	i.Stopped = true
	i.Fault = "stopped"
	ch := s.Changes[0]
	ch.Revision = s.agreement().Base
	ch.Commission.Owned = []string{"file"}
	s.Findings = []*v1.Finding{{Id: "gap", CorrectionChange: "render", Generation: 1}}
	s.notify(i.Id, "gap", "correction")
	s.Candidates[0].Checks = []string{"verified"}
	before := proto.CloneOf(s.Design)
	f.steps = placementSteps(hostexec.Map{"build": hostexec.NewLocal()})
	out := new(v1.ControlResponse)
	request := &v1.ControlRequest{
		Generation:  1,
		DesignId:    s.id,
		OperationId: "move",
		Action:      &v1.ControlRequest_MoveHost{MoveHost: "build"},
	}
	if err := f.control(t.Context(), s, request, out); err != nil {
		t.Fatal(err)
	}
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	s = f.state(t)
	if f.placementHost(s) != "build" || out.Placement.GetHost() != "build" {
		t.Fatal(s.Placement)
	}
	before.Placement = s.Placement
	if !proto.Equal(before, s.Design) {
		t.Fatal("move changed agreement, authority or work", s.Design)
	}
	if err := s.execution(active); err != nil {
		t.Fatal(err)
	}
	if err := s.retry(i.Id); err != nil {
		t.Fatal(err)
	}
	next := s.invocation(s.Changes[0].Engineer)
	if next.Base != ch.Revision || next.Id == i.Id || s.Notices[0].Recipient != next.Id {
		t.Fatal(next, s.Notices)
	}
	f.steps = placementSteps(nil)
	if err := f.startQueued(t.Context(), s, next); err == nil || next.State != queued {
		t.Fatal("launched on missing host", next)
	}
}

func TestPlacementRefusesUnknownAndLiveWriter(t *testing.T) {
	f := newCheckFixture(t, "true")
	s := f.state(t)
	f.steps = placementSteps(hostexec.Map{"build": hostexec.NewLocal()})
	for _, host := range []string{"build", "missing", ""} {
		if err := f.move(t.Context(), s, host, new(v1.ControlResponse)); err == nil {
			t.Fatal(host)
		}
	}
	s.Invocations[0].State = ended
	if err := f.move(t.Context(), s, "missing", new(v1.ControlResponse)); err == nil || f.placementHost(s) != "local" {
		t.Fatal("missing host selected")
	}
}

func TestPlacementSourceReplacement(t *testing.T) {
	f := newCheckFixture(t, "true")
	s := f.state(t)
	f.steps = placementSteps(hostexec.Map{"build": hostexec.NewLocal()})
	s.Placement = &v1.DesignPlacement{Host: "build"}
	ctx := t.Context()
	f.discover(ctx, s)
	if s.Environment.GetVersion() == "" {
		t.Fatal("fixture needs approved environment")
	}
	repo := s.agreement().Repository
	if err := os.Rename(repo, repo+"-prior"); err != nil {
		t.Fatal(err)
	}
	roleGit(t, filepath.Dir(repo), "clone", "--local", repo+"-prior", repo)
	i := s.enqueue(reviewer, "review", s.agreement().Base, subject(candidateKind, "fixed"))
	if err := f.placeRole(ctx, s, i, &enginehost.StepStart{Host: "build", ReadOnly: true}); err == nil {
		t.Fatal("placed from substituted source")
	}
}

func TestPlacementStepRecovery(t *testing.T) {
	f := newCheckFixture(t, "true")
	s := f.state(t)
	ctx := t.Context()
	s.Invocations = nil
	s.Placement = &v1.DesignPlacement{Host: "build", Status: "selected"}
	s.assign(s.Changes[0], "correction")
	i := s.invocation(s.Changes[0].Engineer)
	f.steps = placementSteps(hostexec.Map{"build": hostexec.NewLocal()})
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	ops := []store.EngineOp{
		store.StepAdd{
			ID:        i.Id,
			Host:      "build",
			Workspace: f.roleDir(s, i),
			Agent:     i.Profile,
			Prompt:    "correct",
			Revision:  i.Base,
		},
	}
	if err := f.db.ApplyEngine(ctx, ops, f.now()); err != nil {
		t.Fatal(err)
	}
	if err := f.move(ctx, s, "local", new(v1.ControlResponse)); err == nil {
		t.Fatal("moved an unobserved writer")
	}
	if err := f.recoverInvocation(ctx, s, i); err != nil {
		t.Fatal(err)
	}
	got := f.state(t)
	if got.Placement.ObservedHost != "build" || len(got.Invocations) != 1 || got.Invocations[0].Host != "build" ||
		got.Invocations[0].State != running {
		t.Fatal(got.Design)
	}
}

type offlineHost struct{}

func (offlineHost) Reach() (bool, <-chan struct{}) { return false, nil }
func (offlineHost) Heard() time.Time               { return time.Time{} }

func TestPlacementOffline(t *testing.T) {
	f := newCheckFixture(t, "true")
	s := f.state(t)
	s.Invocations = nil
	s.assign(s.Changes[0], "correction")
	i := s.invocation(s.Changes[0].Engineer)
	f.steps = enginehost.NewSteps(
		enginehost.StepsConfig{
			Host:  "local",
			Hosts: hostexec.Map{"build": hostexec.NewLocal()},
			Placement: enginehost.NewPlacement(
				enginehost.PlacementConfig{
					Controller: "local",
					Hosts:      map[string]enginehost.Reacher{"build": offlineHost{}},
				},
			),
		},
	)
	if err := f.move(t.Context(), s, "build", new(v1.ControlResponse)); err != nil {
		t.Fatal(err)
	}
	if err := f.placeRole(t.Context(), s, i, &enginehost.StepStart{Host: "build"}); err == nil {
		t.Fatal("started on offline host")
	}
}

// Both the Step workspace and the final session directory are checked
// through the selected node, even when that node is on the controller.
type interruptedCheckout struct {
	hostexec.Host
	*holderhost.Local
	offlineHost
	controller bool
	target     string
	lost       chan struct{}
	guard      <-chan time.Time
	drop       bool
	checked    bool
}

func (h *interruptedCheckout) Reach() (bool, <-chan struct{}) {
	// A stale heartbeat can outlive the local node's Take.
	if h.controller {
		return true, nil
	}
	return h.Ready()
}

func (h *interruptedCheckout) Ready() (bool, <-chan struct{}) {
	select {
	case <-h.lost:
		return false, nil
	default:
		return true, h.lost
	}
}

func (h *interruptedCheckout) Stat(ctx context.Context, path string) (os.FileInfo, error) {
	info, err := h.Host.Stat(ctx, path)
	if err != nil || h.checked || path != h.target {
		return info, err
	}
	h.checked = true
	if h.drop {
		close(h.lost)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-h.guard:
			return nil, errors.New("Stat still blocked after host loss")
		}
	}
	return info, os.Rename(path, path+"-lost")
}

func TestPlacementDiscoveryInterruption(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, host, reason string
		final              bool
	}{
		{"lost checkout", "build", "workspace", false},
		{"lost contact", "build", "host contact", false},
		{"controller workspace", "local", "host contact", false},
		{"controller final admission", "local", "host contact", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCheckFixture(t, "true")
			s := f.state(t)
			s.Draft = s.agreement()
			s.Draft.OperationId = "proposal"
			s.Generation, s.Agreements, s.Invocations = 0, nil, nil
			s.Placement = &v1.DesignPlacement{Host: tc.host}
			d := &v1.Deliberation{
				Proposal: s.Draft.OperationId,
				Request:  &v1.DesignReviewRequest{ReviewerProfile: "reviewer"},
			}
			s.Deliberations = []*v1.Deliberation{d}
			i := s.draftTask(s.Draft, d, discovery, journeysScope)
			d.Assignments = []string{i.Id}
			target, destination := f.roleDir(s, i), "local"
			if tc.host == f.host {
				destination = "build"
				if !tc.final {
					target = s.Draft.Repository
				}
			}
			h := &interruptedCheckout{
				Host: hostexec.NewLocal(), lost: make(chan struct{}), target: target,
				controller: tc.host == f.host, drop: tc.reason == "host contact",
			}
			f.steps = enginehost.NewSteps(enginehost.StepsConfig{
				Host: f.host, Store: f.db, Hosts: hostexec.Map{tc.host: h, destination: hostexec.NewLocal()},
				Sessions: enginehost.NewManager(enginehost.Config{
					HostName: f.host, Hosts: map[string]holderhost.Host{tc.host: h},
				}),
				Placement: enginehost.NewPlacement(enginehost.PlacementConfig{
					Controller: f.host,
					Hosts:      map[string]enginehost.Reacher{tc.host: h, destination: &interruptedCheckout{}},
				}),
			})
			guard, stop := waittest.Guard(t)
			defer stop()
			h.guard = guard
			ctx := t.Context()
			if err := f.save(ctx, s); err != nil {
				t.Fatal(err)
			}
			err := f.reconcile(ctx, s.id)
			index, inspectErr := f.inspect(ctx, "", &v1.InspectRequest{DesignId: s.id, Part: "index"})
			if inspectErr != nil {
				t.Fatal(inspectErr)
			}
			saved := index.Msg.Design
			if len(saved.GetInvocations()) != 1 {
				t.Fatal(saved)
			}
			got := saved.Invocations[0]
			if !h.checked || err == nil || got.Id != i.Id || got.State != queued || got.ReviewTask == nil ||
				got.ReviewTask.Sealed != 0 ||
				!strings.Contains(saved.Placement.GetStatus(), tc.reason) {
				t.Fatalf("launch %v, placement %v, invocation %v", err, saved.Placement, got)
			}
			req := &v1.ControlRequest{
				DesignId: s.id, OperationId: "rescue", Action: &v1.ControlRequest_MoveHost{MoveHost: destination},
			}
			out := new(v1.ControlResponse)
			if err = f.write(ctx, owner, req, out, func(current *state) error {
				return f.control(ctx, current, req, out)
			}); err != nil || out.Placement.GetHost() != destination {
				t.Fatal(err, out)
			}
		})
	}
}
