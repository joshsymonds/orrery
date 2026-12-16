package enginehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// fakeReviewedSource is the builder the composition supplies. Only its ReviewedSource answers; the transfer Build is not used
// by the binding producer and refuses if it were called.
type fakeReviewedSource struct {
	source    ft.ReviewedSource
	err       error
	revisions []string
}

func (f *fakeReviewedSource) Build(context.Context, ft.Execution, ft.Access) (ft.Plan, ft.Blobs, error) {
	return ft.Plan{}, nil, errors.New("binding producer does not build transfers")
}

func (f *fakeReviewedSource) ReviewedSource(
	_ context.Context,
	_ ft.Execution,
	_ ft.Access,
	revision string,
) (ft.ReviewedSource, error) {
	f.revisions = append(f.revisions, revision)
	if f.err != nil {
		return ft.ReviewedSource{}, f.err
	}
	return f.source, nil
}

// ordinaryBuilder has no ReviewedSource, so it cannot derive the reviewed tree and must be refused.
type ordinaryBuilder struct{}

func (ordinaryBuilder) Build(context.Context, ft.Execution, ft.Access) (ft.Plan, ft.Blobs, error) {
	return ft.Plan{}, nil, errors.New("unused")
}

// bindingFixture is one reviewed direct capture, produced, published and reopened through the production composition. Its
// reservation carries the approved outputs and a real recipe, its placement is the checkpoint the producer retained, and its
// history is the owner the broker wrote. Every argument of ReopenReviewedBinding is a value a test may change; the fixture
// itself is only read.
type bindingFixture struct {
	x           *occurrenceFixture
	expected    ReviewedSelector
	reservation ReviewedReservation
	ports       ReviewedPorts
	source      ft.ReviewedSource
	history     fleet.History
	binding     fleet.Binding
	data        []byte
	exec        ft.Execution
	access      ft.Access
}

// reopenArgs carries every input of ReopenReviewedBinding so a refusal case changes exactly one of them.
type reopenArgs struct {
	install    FleetInstallation
	origins    FleetOrigins
	ports      ReviewedPorts
	data       []byte
	history    fleet.History
	exec       ft.Execution
	access     ft.Access
	generation string
	builder    ft.Builder
}

func newBindingFixture(t *testing.T) *bindingFixture {
	t.Helper()
	ctx := t.Context()
	x := newOccurrenceFixture(t)
	expected := x.produce(t)
	exchange := projectExchange{req: proof.RecipeRequest{
		Version:   proof.Version,
		Pin:       proof.Pin{Repository: "reviewed-pin", Base: x.reviewed},
		Phase:     "check",
		Root:      filepath.Join(x.stateDir, "root"),
		Artifacts: filepath.Join(x.stateDir, "artifacts"),
		Expected: []proof.RecipeExpected{
			{
				Obligation: "obligation-1",
				Member:     "unit",
				Witness:    "witness-1",
				Packages:   []string{"./pkg"},
				Tests:      []string{"TestOne"},
			},
		},
		Manifest: &v1.ProofRecord_Manifest{},
	}}
	reservation := ReviewedReservation{
		Selector: expected,
		Source:   x.reviewed,
		Outputs:  reviewedOutputs(),
		exchange: exchange,
	}
	producer := &occurrenceProducer{expected: expected, source: x.reviewed}
	ports := producer.ports()
	ports.Reopen = func(context.Context, ReviewedSelector) (ReviewedReservation, error) { return reservation, nil }
	// The placement the producer checkpointed before the start, which the reopened owner must match.
	producer.retained = &ReviewedPlacement{Generation: 1, Grant: "grant-1", Host: "worker-1", Attempt: "attempt-1"}

	authority := x.authority(ctx, t, func() ReviewedPorts { return ports })
	sel := expected
	prov, err := authority.Resolve(ctx, x.invocation(&sel))
	if err != nil {
		t.Fatalf("resolve reviewed occurrence: %v", err)
	}
	binding, err := prov.Inputs.Evidence(x.run)
	if err != nil {
		t.Fatal(err)
	}
	req, err := authority.Bind(ctx, binding)
	if err != nil {
		t.Fatalf("bind request: %v", err)
	}
	if err = prov.Publish(ctx, &binding, req); err != nil {
		t.Fatalf("publish request: %v", err)
	}
	// The broker's ownership for the request, appended to the store the way the restart path reads it back.
	if err = x.st.AppendFleetRecords(ctx, fleet.Append{
		RequestID: req.GetRequestId(),
		Records:   x.ownershipRecords(req.GetRequestId(), "attempt-1", "grant-1"),
	}); err != nil {
		t.Fatalf("append ownership: %v", err)
	}
	history, err := x.st.ReadFleetHistory(ctx, req.GetRequestId())
	if err != nil {
		t.Fatal(err)
	}
	records := history.Records
	data, err := json.Marshal(expected)
	if err != nil {
		t.Fatal(err)
	}
	digest := reviewedDigest
	return &bindingFixture{
		x:           x,
		expected:    expected,
		reservation: reservation,
		ports:       ports,
		source: ft.ReviewedSource{Revision: x.reviewed, Files: []ft.ReviewedFile{{
			Path: "main.go", Mode: 0o644, SHA256: digest, SizeBytes: 12,
		}}},
		history: history,
		binding: binding,
		data:    data,
		exec: ft.Execution{
			Grant: ft.Grant{
				Request: req,
				Board:   records[0],
				Ruling:  records[1],
				Lease:   records[2],
				Attempt: records[3],
			},
			Binding: binding,
		},
		access: ft.Access{
			Policy: ft.Policy{Tool: ft.ToolConfig{Entry: "tool", LockSHA256: digest, ClosureSHA256: digest}},
		},
	}
}

// args is the production input set: the installation, origins and ports of the composition, the original and its history,
// the execution and access of this attempt, the deployment generation and the composition's builder.
func (b *bindingFixture) args() reopenArgs {
	x := b.x
	return reopenArgs{
		install: x.installation(),
		origins: func(_ context.Context, name, repo string) (FleetOrigin, error) {
			if name != x.origin.Authority.Name || repo != x.repo {
				return FleetOrigin{}, ErrFleetRoute
			}
			return x.origin, nil
		},
		ports:      b.ports,
		data:       b.data,
		history:    b.history,
		exec:       b.exec,
		access:     b.access,
		generation: "deployment-generation-1",
		builder:    &fakeReviewedSource{source: b.source},
	}
}

func reopenBinding(ctx context.Context, a reopenArgs) (*ft.ReviewedBinding, error) {
	return ReopenReviewedBinding(
		ctx,
		a.install,
		a.origins,
		a.ports,
		a.data,
		a.history,
		a.exec,
		a.access,
		a.generation,
		a.builder,
	)
}

func TestFleetR9_ReviewedBindingProducer(t *testing.T) {
	ctx := t.Context()
	b := newBindingFixture(t)

	t.Run("binds-the-approved-occurrence", func(t *testing.T) {
		a := b.args()
		builder, ok := a.builder.(*fakeReviewedSource)
		if !ok {
			t.Fatalf("builder %T is not the fake reviewed source", a.builder)
		}
		binding, err := reopenBinding(ctx, a)
		if err != nil {
			t.Fatalf("reopen reviewed binding: %v", err)
		}
		if binding.Version != ft.ReviewedVersion || binding.Candidate != b.expected.Launch.Candidate {
			t.Fatalf("version %d candidate %q", binding.Version, binding.Candidate)
		}
		if binding.Proof != b.expected.Identity.Generation || binding.Deployment != "deployment-generation-1" {
			t.Fatalf("proof %d deployment %q", binding.Proof, binding.Deployment)
		}
		if binding.Reporter != b.expected.Launch.Launch || binding.Selection != b.expected.Identity.Selection {
			t.Fatalf("reporter %q selection %q", binding.Reporter, binding.Selection)
		}
		if binding.Source.Revision != b.expected.Identity.Reviewed ||
			!slices.Equal(builder.revisions, []string{b.expected.Identity.Reviewed}) {
			t.Fatalf("source revision %q, builder asked %v", binding.Source.Revision, builder.revisions)
		}
		if binding.Request.RequestID != b.history.Request.GetRequestId() || binding.Request.AttemptID != "attempt-1" ||
			!proto.Equal(binding.Request.Message, b.history.Request) {
			t.Fatalf("request %q attempt %q", binding.Request.RequestID, binding.Request.AttemptID)
		}
		recipe, err := b.reservation.Recipe("attempt-1")
		if err != nil || !bytes.Equal(binding.Request.Recipe, recipe) {
			t.Fatalf("recipe does not match the reservation: %v", err)
		}
		if binding.Tool != (ft.ReviewedTool{Entry: "tool", LockSHA256: reviewedDigest, ClosureSHA256: reviewedDigest}) {
			t.Fatalf("tool %+v", binding.Tool)
		}
		if !slices.Equal(binding.Outputs, reviewedOutputs()) {
			t.Fatalf("outputs %+v", binding.Outputs)
		}
		if _, err = binding.Commitment(); err != nil {
			t.Fatalf("binding is not a complete exchange: %v", err)
		}
	})

	refusals := map[string]struct {
		mutate func(*reopenArgs)
		want   error
	}{
		"ordinary-original": {func(a *reopenArgs) {
			a.data = []byte(`{"work":"w"}`)
		}, ErrReviewedAuthority},
		"empty-deployment-generation": {func(a *reopenArgs) {
			a.generation = ""
		}, ErrReviewedAuthority},
		"padded-deployment-generation": {func(a *reopenArgs) {
			a.generation = " deployment-generation-1"
		}, ErrReviewedAuthority},
		"nil-builder": {func(a *reopenArgs) {
			a.builder = nil
		}, ErrReviewedAuthority},
		"builder-without-reviewed-source": {func(a *reopenArgs) {
			a.builder = ordinaryBuilder{}
		}, ErrReviewedAuthority},
		"incomplete-ports": {func(a *reopenArgs) {
			a.ports = ReviewedPorts{}
		}, ErrReviewedAuthority},
		"substituted-selector": {func(a *reopenArgs) {
			tampered := b.expected
			tampered.Identity.Environment = "another-environment"
			a.data, _ = json.Marshal(tampered)
		}, ErrReviewedSubstitution},
		"grant-request-changed": {func(a *reopenArgs) {
			req := proto.CloneOf(a.exec.Grant.Request)
			req.Keys[0].WorkId = "capture-2"
			a.exec.Grant.Request = req
		}, ErrReviewedSubstitution},
		"grant-attempt-changed": {func(a *reopenArgs) {
			attempt := proto.CloneOf(a.exec.Grant.Attempt)
			attempt.GetAttempt().GrantId = "grant-2"
			a.exec.Grant.Attempt = attempt
		}, ErrReviewedSubstitution},
		"launch-argv-changed": {func(a *reopenArgs) {
			a.exec.Binding.Argv = []string{"/bin/sh", "other.sh"}
		}, ErrReviewedSubstitution},
		"no-active-owner": {func(a *reopenArgs) {
			a.history.Records = a.history.Records[:1]
		}, ErrReviewedAuthority},
		"builder-fails": {func(a *reopenArgs) {
			a.builder = &fakeReviewedSource{err: errors.New("source refused")}
		}, nil},
		"builder-other-revision": {func(a *reopenArgs) {
			a.builder = &fakeReviewedSource{
				source: ft.ReviewedSource{Revision: "5555555555555555555555555555555555555555"},
			}
		}, ErrReviewedSubstitution},
		"empty-tool-entry": {func(a *reopenArgs) {
			a.access.Policy.Tool.Entry = ""
		}, ft.ErrReviewed},
		"host-path-in-tool": {func(a *reopenArgs) {
			a.access.Policy.Tool.Entry = filepath.Join(a.install.StateDir, "tool")
		}, ErrReviewedAuthority},
	}
	for name, tc := range refusals {
		t.Run("refuses-"+name, func(t *testing.T) {
			a := b.args()
			tc.mutate(&a)
			binding, err := reopenBinding(ctx, a)
			if err == nil || binding != nil {
				t.Fatalf("reopen accepted the binding: %+v err=%v", binding, err)
			}
			if tc.want == nil {
				if !strings.Contains(err.Error(), "source refused") {
					t.Fatalf("err = %v, want the builder's refusal", err)
				}
			} else if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}
