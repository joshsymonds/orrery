package enginehost

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// retireFixture is one reserved, never-submitted task-gate member. Its executor refuses to launch with launchErr, and
// its ownership records each detach with the event that committed it.
type retireFixture struct {
	proof.UnavailableRuns
	work      proof.RunWork
	auth      proof.RunAuthority
	saved     ProofPlacement
	savedErr  error
	launchErr error
	detachErr error
	launches  int
	detached  []*v1.ProofRecord_Consumer
	links     []*v1.ProofRecord_Link
}

func newRetireFixture(t *testing.T, member string) *retireFixture {
	t.Helper()
	f := &retireFixture{work: unstartableWork(t, member), launchErr: missingExpectedMember(member)}
	f.auth = retireAuth(TaskGate)
	return f
}

// unstartableWork is a reserved run with one owner for one member. Its measured manifest excludes that member.
func unstartableWork(t *testing.T, member string) proof.RunWork {
	t.Helper()
	receiver := &v1.ProofRecord_Consumer{
		Scope: &v1.ProofRecord_Scope{
			Repository: "repo",
			Change:     "change",
			Base:       "base",
			Candidate:  "candidate",
		},
		ConsumerId: "gate/" + member,
		Phase:      "check-changed",
		Slot:       proto.Uint32(0),
	}
	execution := &v1.ProofRecord_Execution{
		ManifestId: "manifest",
		Generation: 1,
		Members:    []string{member},
		Consumers:  []*v1.ProofRecord_Consumer{receiver},
	}
	request := &proof.Record{
		Id: "request",
		Payload: &v1.ProofRecord_Request_{
			Request: &v1.ProofRecord_Request{
				Receiver:  receiver,
				Operation: &v1.ProofRecord_Request_Execution{Execution: execution},
			},
		},
	}
	actual := excludedManifest(t, receiver, member)
	return proof.RunWork{
		Fence: proof.Fence{WorkID: "work", Generation: 1},
		State: "reserved",
		Source: proof.MemberSet{
			RequestID: "request",
			Execution: execution,
			Inputs: proof.ResolvedInputs{
				InputRequest: proof.InputRequest{Receiver: receiver, Requested: proto.CloneOf(actual)},
				Actual:       actual,
			},
		},
		Owners: []proof.Ownership{{
			Receiver:    receiver,
			Request:     request,
			Expectation: &proof.Record{Id: "expectation"},
			Obligation:  &proof.Record{Id: "obligation"},
			Members:     []string{member},
		}},
	}
}

// excludedManifest is a complete sealed measured manifest in which the reviewed selection rules out member as a
// not-applicable reader. Every inventory holds a verified, identified row, as InputGaps requires, and the selection
// identities match the consumer's base and candidate, as ExcludesReader requires.
func excludedManifest(t *testing.T, receiver *v1.ProofRecord_Consumer, member string) *v1.ProofRecord_Manifest {
	t.Helper()
	measured := func(name, identity string) *v1.ProofRecord_Input {
		return &v1.ProofRecord_Input{
			Name:       name,
			State:      v1.ProofRecord_OUTCOME_SUCCEEDED,
			Identity:   identity,
			Sha256:     sha256Hex(identity),
			Provenance: "controlled fixture",
		}
	}
	m := &v1.ProofRecord_Manifest{
		Recipe:            "recipe",
		Argv:              []string{"/bin/check", member},
		Directory:         ".",
		DeclarationSha256: sha256Hex("declaration"),
		Tree:              "tree",
		Coverage: &v1.ProofRecord_Coverage{
			Kind:    receiver.Phase,
			Basis:   receiver.Scope.Base,
			Members: []string{"other-member"},
		},
		Sources:      []*v1.ProofRecord_Input{measured("sources", "src")},
		Dependencies: []*v1.ProofRecord_Input{measured("dependencies", "deps")},
		Toolchain:    []*v1.ProofRecord_Input{measured("toolchain", "toolchain")},
		Environment:  []*v1.ProofRecord_Input{measured("environment", "env")},
		Config:       []*v1.ProofRecord_Input{measured("config", "config")},
		External:     []*v1.ProofRecord_Input{measured("external", "external")},
		SelectionBases: []*v1.ProofRecord_Input{
			measured("base", receiver.Scope.Base),
			measured("HEAD", receiver.Scope.Candidate),
			measured("candidate", receiver.Scope.Candidate),
			measured(member, "not applicable"),
		},
	}
	seal(t, m)
	return m
}

func retireAuth(stage string) proof.RunAuthority {
	auth := proof.RunAuthority{Isolation: "repo"}
	auth.Access.Principal.ID = "session"
	auth.Access.Stage = proof.StageKey{Stage: stage, Gate: "gate"}
	return auth
}

func (f *retireFixture) RecoverableRun(
	_ context.Context,
	_ proof.RunAuthority,
	fence proof.Fence,
) (proof.RunWork, error) {
	if f.work.Fence != fence {
		return proof.RunWork{}, proof.ErrStale
	}
	return f.work, nil
}

func (f *retireFixture) SavedPlacement(context.Context, proof.Fence) (ProofPlacement, error) {
	return f.saved, f.savedErr
}

func (f *retireFixture) Launch(context.Context, proof.RunAuthority, proof.RunWork) (*v1.ProofRecord_Attempt, error) {
	f.launches++
	return nil, f.launchErr
}

// DetachConsumer records the link the coordinator committed. The audit must name this membership as detached.
func (f *retireFixture) DetachConsumer(_ context.Context, e proof.RunEvent, c *v1.ProofRecord_Consumer) error {
	if f.detachErr != nil {
		return f.detachErr
	}
	if e.Fence != f.work.Fence || len(e.Write.Records) != 1 {
		return proof.ErrStale
	}
	link := e.Write.Records[0].GetLink()
	if link == nil || link.Relation != "detached" || !proto.Equal(link.Receiver, c) {
		return proof.ErrIntegrity
	}
	f.links = append(f.links, link)
	f.detached = append(f.detached, c)
	f.work.Owners = slices.DeleteFunc(f.work.Owners, func(o proof.Ownership) bool { return proto.Equal(o.Receiver, c) })
	return nil
}

func (*retireFixture) ProofPredecessor(context.Context, string, string) (int64, error) { return 0, nil }

// ProofDelivery reports no prior delivery as the store does, with sql.ErrNoRows.
func (*retireFixture) ProofDelivery(context.Context, proof.RunAuthority, string, string) (*proof.Record, error) {
	return nil, sql.ErrNoRows
}

func (*retireFixture) AppendAuthorizedProofs(context.Context, proof.Access, proof.Append) (proof.Receipt, error) {
	return proof.Receipt{}, proof.ErrUnavailable
}

// noPlacementReader hides SavedPlacement, so the coordinator cannot verify that nothing was placed.
type noPlacementReader struct{ proof.OwnershipStore }

func retireHost(
	ledger ProofRunLedger,
	ownership proof.OwnershipStore,
	executor proof.PhysicalExecutor,
) *ProofCoordinator {
	return &ProofCoordinator{Ledger: ledger, Services: ProofRunServices{Ownership: ownership, Executor: executor}}
}

// takeMainStage is the proof stage of the take_main binding, the same value as the take_main run kind.
const takeMainStage = "take_main"

// retirableStages are the stages whose reserved, never-started member may be retired.
func retirableStages() []string { return []string{TaskGate, takeMainStage} }

func TestUnstartableMemberRetired(t *testing.T) {
	const member = "selected-absent"
	for _, stage := range retirableStages() {
		t.Run(stage, func(t *testing.T) {
			f := newRetireFixture(t, member)
			f.auth = retireAuth(stage)
			h := retireHost(f, f, f)
			if err := h.drive(t.Context(), f.auth, f.work.Fence); err != nil {
				t.Fatalf("typed unstartable member was not retired: %v", err)
			}
			if f.launches != 1 || len(f.detached) != 1 || len(f.work.Owners) != 0 {
				t.Fatalf("launches %d detached %d owners %d", f.launches, len(f.detached), len(f.work.Owners))
			}
			if f.links[0].FromId != "request" || f.links[0].Relation != "detached" {
				t.Fatalf("detach did not audit the membership: %v", f.links[0])
			}
		})
	}
}

func TestUnstartableMemberRefusals(t *testing.T) {
	const member = "selected-absent"
	cases := []struct {
		name   string
		stage  string
		change func(*retireFixture)
		// ownership replaces the default fixture as the ownership store when set.
		ownership func(*retireFixture) proof.OwnershipStore
		// launch is the error the executor returns. It defaults to the typed sentinel.
		launch error
		// want is the error drive must return. It defaults to the launch error.
		want error
	}{
		{name: "attempted", change: func(f *retireFixture) { f.work.PriorAttemptID = "prior" }},
		{name: "observed", change: func(f *retireFixture) { f.work.Observations = []*proof.Record{{Id: "obs"}} }},
		{name: "placed", change: func(f *retireFixture) {
			f.saved = ProofPlacement{Initial: &v1.ProofRecord_Attempt{AttemptId: "placed"}}
		}},
		{name: "placement_unreadable", change: func(f *retireFixture) { f.savedErr = errors.New("store down") }},
		{
			name: "no_placement_reader",
			ownership: func(f *retireFixture) proof.OwnershipStore {
				return noPlacementReader{f}
			},
		},
		{name: "not_reserved", change: func(f *retireFixture) { f.work.State = "submitted" }},
		{name: "fulfillment_stage", stage: "fulfillment"},
		{name: "two_owners", change: func(f *retireFixture) {
			second := proto.CloneOf(f.work.Owners[0].Receiver)
			second.ConsumerId = "gate/other"
			f.work.Owners = append(
				f.work.Owners,
				proof.Ownership{Receiver: second, Request: f.work.Owners[0].Request, Members: []string{member}},
			)
		}},
		{name: "two_members", change: func(f *retireFixture) {
			f.work.Owners[0].Members = []string{member, "other"}
		}},
		{name: "reader_not_excluded", change: func(f *retireFixture) {
			f.work.Source.Inputs.Actual = excludedManifest(t, f.work.Owners[0].Receiver, "unrelated")
		}},
		{name: "untyped_invalid", launch: proof.ErrInvalid},
		{name: "stale", launch: proof.ErrStale},
	}
	for _, stage := range retirableStages() {
		for _, tc := range cases {
			t.Run(stage+"/"+tc.name, func(t *testing.T) {
				f := newRetireFixture(t, member)
				f.auth = retireAuth(stage)
				if tc.stage != "" {
					f.auth = retireAuth(tc.stage)
				}
				if tc.change != nil {
					tc.change(f)
				}
				if tc.launch != nil {
					f.launchErr = tc.launch
				}
				var ownership proof.OwnershipStore = f
				if tc.ownership != nil {
					ownership = tc.ownership(f)
				}
				h := retireHost(f, ownership, f)
				err := h.drive(t.Context(), f.auth, f.work.Fence)
				want := f.launchErr
				if tc.want != nil {
					want = tc.want
				}
				if !errors.Is(err, want) {
					t.Fatalf("drive returned %v, want %v", err, want)
				}
				if len(f.detached) != 0 || f.launches != 1 {
					t.Fatalf("refused membership was detached %d times after %d launches", len(f.detached), f.launches)
				}
			})
		}
	}
}

func TestUnstartableMemberDetachFailure(t *testing.T) {
	const member = "selected-absent"
	f := newRetireFixture(t, member)
	f.detachErr = errors.New("ledger refused")
	h := retireHost(f, f, f)
	err := h.drive(t.Context(), f.auth, f.work.Fence)
	if err == nil || !errors.Is(err, errExpectedMemberMissing) || !strings.Contains(err.Error(), "ledger refused") {
		t.Fatalf("detach failure was not returned with the launch error: %v", err)
	}
}

// missingExpectedMember is the error a reviewed project returns when a reserved member has no expectation.
func TestMissingExpectedMemberSentinel(t *testing.T) {
	err := missingExpectedMember("selected-absent")
	if !errors.Is(err, errExpectedMemberMissing) || !errors.Is(err, proof.ErrInvalid) {
		t.Fatalf("typed sentinel does not wrap ErrInvalid: %v", err)
	}
	if other := proof.ErrInvalid; errors.Is(other, errExpectedMemberMissing) {
		t.Fatal("plain ErrInvalid matches the typed sentinel")
	}
}

// The reviewed project's Check reports a selected member without an expectation as the typed error, after rediscovery
// matched the reserved inputs exactly.
func TestCheckReportsMissingExpectedMember(t *testing.T) {
	ctx := t.Context()
	project, req := reducedProject(t)
	scope := req.Receiver.Scope
	auth := proof.RunAuthority{
		Isolation: scope.Repository,
		Access: proof.Access{
			Principal:  proof.Principal{Kind: "session", ID: "reader"},
			Authorizer: &physicalFixture{},
		},
	}
	resolved, err := project.Resolve(ctx, auth, req)
	if err != nil {
		t.Fatal(err)
	}
	work := func(members ...string) proof.RunWork {
		return proof.RunWork{
			Fence:         proof.Fence{WorkID: "job", Generation: 1},
			WardenRequest: "run",
			State:         "reserved",
			Source: proof.MemberSet{
				RequestID: "request",
				Inputs:    resolved,
				Execution: &v1.ProofRecord_Execution{ManifestId: "manifest", Generation: 1, Members: members},
			},
		}
	}

	_, err = project.Check(ctx, auth, work("selected-race", "selected-absent"))
	if !errors.Is(err, errExpectedMemberMissing) || !errors.Is(err, proof.ErrInvalid) {
		t.Fatalf("missing expected member was not typed: %v", err)
	}
	_, err = project.Check(ctx, auth, work())
	if !errors.Is(err, proof.ErrInvalid) || errors.Is(err, errExpectedMemberMissing) {
		t.Fatalf("empty selection must stay a plain ErrInvalid: %v", err)
	}
}

// checkingStore is the production executor's store with its recipe check replaced. ProofCheck returns whatever check
// returns. Detaches are recorded instead of committed.
type checkingStore struct {
	*physicalFixture
	check    func(context.Context, proof.RunAuthority, proof.RunWork) (ProofCheck, error)
	detached []*v1.ProofRecord_Consumer
}

func (s *checkingStore) ProofCheck(
	ctx context.Context,
	auth proof.RunAuthority,
	work proof.RunWork,
) (ProofCheck, ProofPlacement, error) {
	spec, err := s.check(ctx, auth, work)
	if err != nil {
		return ProofCheck{}, ProofPlacement{}, err
	}
	return spec, ProofPlacement{}, nil
}

func (s *checkingStore) DetachConsumer(_ context.Context, _ proof.RunEvent, c *v1.ProofRecord_Consumer) error {
	s.detached = append(s.detached, c)
	return nil
}

// productionExecutor runs the real ProofPhysical.Launch against a store whose recipe check is the given function.
func productionExecutor(
	t *testing.T,
	check func(context.Context, proof.RunAuthority, proof.RunWork) (ProofCheck, error),
) (*ProofPhysical, *checkingStore, *physicalFixture) {
	t.Helper()
	f := newPhysicalFixture(t)
	store := &checkingStore{physicalFixture: f, check: check}
	executor := &ProofPhysical{Store: store, Captures: f.executor.Captures}
	return executor, store, f
}

// Through the production executor, a real Check refusal reaches the coordinator unchanged. The measured manifest does not
// exclude the reader, so the membership is kept and the error is returned.
func TestLaunchPropagatesMissingMemberWithoutRetirement(t *testing.T) {
	ctx := t.Context()
	project, req := reducedProject(t)
	scope := req.Receiver.Scope
	auth := proof.RunAuthority{
		Isolation: scope.Repository,
		Access: proof.Access{
			Principal:  proof.Principal{Kind: "session", ID: "reader"},
			Authorizer: &physicalFixture{},
		},
	}
	resolved, err := project.Resolve(ctx, auth, req)
	if err != nil {
		t.Fatal(err)
	}
	const member = "selected-absent"
	work := proof.RunWork{
		Fence:         proof.Fence{WorkID: "job", Generation: 1},
		WardenRequest: "run",
		State:         "reserved",
		Source: proof.MemberSet{
			RequestID: "request",
			Inputs:    resolved,
			Execution: &v1.ProofRecord_Execution{
				ManifestId: "manifest",
				Generation: 1,
				Members:    []string{member},
				Consumers:  []*v1.ProofRecord_Consumer{resolved.Receiver},
			},
		},
		Owners: []proof.Ownership{{
			Receiver:    resolved.Receiver,
			Request:     &proof.Record{Id: "request"},
			Expectation: &proof.Record{Id: "expectation"},
			Obligation:  &proof.Record{Id: "obligation"},
			Members:     []string{member},
		}},
	}
	executor, store, f := productionExecutor(t, project.Check)
	f.works = []proof.RunWork{work}
	auth.Access.Stage = proof.StageKey{Stage: TaskGate, Gate: "gate"}
	auth.Access.Authorizer = f

	if _, launchErr := executor.Launch(ctx, auth, work); !errors.Is(launchErr, errExpectedMemberMissing) ||
		!errors.Is(launchErr, proof.ErrInvalid) {
		t.Fatalf("production executor did not carry the typed refusal: %v", launchErr)
	}
	h := retireHost(&retireFixture{}, store, executor)
	if err := h.drive(ctx, auth, work.Fence); !errors.Is(err, errExpectedMemberMissing) {
		t.Fatalf("drive kept nothing and returned %v, want the typed refusal", err)
	}
	if len(store.detached) != 0 {
		t.Fatalf("reader that the measured manifest does not exclude was detached %d times", len(store.detached))
	}
}

// Through the production executor, the controlled typed refusal and an excluded reader retire the membership with a
// detach. The recipe check is controlled because a live rediscovery does not exclude the reader.
func TestLaunchRetiresExcludedMemberThroughExecutor(t *testing.T) {
	const member = "selected-absent"
	for _, stage := range retirableStages() {
		t.Run(stage, func(t *testing.T) {
			ctx := t.Context()
			base := unstartableWork(t, member)
			executor, store, f := productionExecutor(
				t,
				func(context.Context, proof.RunAuthority, proof.RunWork) (ProofCheck, error) {
					return ProofCheck{}, missingExpectedMember(member)
				},
			)
			f.works = []proof.RunWork{base}
			auth := retireAuth(stage)
			auth.Access.Authorizer = f

			h := retireHost(&retireFixture{}, store, executor)
			if err := h.drive(ctx, auth, base.Fence); err != nil {
				t.Fatalf("excluded member was not retired through the executor: %v", err)
			}
			if len(store.detached) != 1 || !proto.Equal(store.detached[0], base.Owners[0].Receiver) {
				t.Fatalf("detached %v, want the owner's receiver", store.detached)
			}
		})
	}
}

func TestTakeMainUnstartableGap(t *testing.T) {
	const member = "changed-script"
	for _, tc := range []struct {
		name   string
		change func(*retireFixture)
	}{
		{"gap", func(*retireFixture) {}},
		{"placed", func(f *retireFixture) {
			f.saved = ProofPlacement{Initial: &v1.ProofRecord_Attempt{AttemptId: "placed"}}
		}},
		{"unreadable", func(f *retireFixture) { f.savedErr = errors.New("store unavailable") }},
		{"prior", func(f *retireFixture) { f.work.PriorAttemptID = "prior" }},
		{"stale", func(f *retireFixture) { f.launchErr = proof.ErrStale }},
		{"other stage", func(f *retireFixture) { f.auth = retireAuth(TaskGate) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRetireFixture(t, member)
			f.auth = retireAuth(takeMainStage)
			in := &f.work.Source.Inputs
			in.Unknowns = []string{"uncovered path: scripts/fixture"}
			in.Actual.Coverage.Gaps = in.Unknowns
			seal(t, in.Actual)
			tc.change(f)
			err := retireHost(f, f, f).drive(t.Context(), f.auth, f.work.Fence)
			if !errors.Is(err, f.launchErr) || len(f.detached) != 0 {
				t.Fatalf("unexpected retirement: %v", err)
			}
			if gap, ok := errors.AsType[*UnstartableMergeError](
				err,
			); ok != (tc.name == "gap") ||
				ok && (gap.Member != member || !strings.Contains(gap.Error(), in.Unknowns[0])) {
				t.Fatalf("planner needs the verified selection gap only on an unplaced merge: %v", err)
			}
		})
	}
}

func (f *retireFixture) Recoverable(context.Context, proof.RunAuthority) ([]proof.RunWork, error) {
	return []proof.RunWork{f.work}, nil
}

// Startup shares recovery with the normal pass of every open Change. The
// runner owns fresh merge starts and can stop after a confirmed refusal.
func TestStartupMergeReservations(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mutate   func(*retireFixture)
		launches int
	}{
		{"unplaced", func(*retireFixture) {}, 0},
		{"placed", func(f *retireFixture) {
			f.saved = ProofPlacement{Initial: &v1.ProofRecord_Attempt{AttemptId: "placed"}}
		}, 1},
		{"other gate", func(f *retireFixture) { f.auth = retireAuth(TaskGate) }, 1},
		{"placement unknown", func(f *retireFixture) { f.savedErr = errors.New("cannot read placement") }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRetireFixture(t, "restart")
			f.auth = retireAuth(takeMainStage)
			f.launchErr = proof.ErrUnavailable
			tc.mutate(f)
			h := retireHost(f, f, f)
			err := h.ResumeStartup(t.Context(), f.auth)
			want := f.savedErr
			if tc.launches != 0 {
				want = f.launchErr
			}
			if !errors.Is(err, want) || f.launches != tc.launches || len(f.detached) != 0 {
				t.Fatalf("startup: launches=%d detached=%d err=%v", f.launches, len(f.detached), err)
			}
			if tc.name == "unplaced" {
				if err := h.Resume(t.Context(), f.auth); !errors.Is(err, f.launchErr) || f.launches != 1 {
					t.Fatalf("runner lost launch: %d err=%v", f.launches, err)
				}
			}
		})
	}
}
