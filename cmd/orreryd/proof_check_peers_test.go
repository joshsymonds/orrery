package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

func peerStages(t *testing.T, n int) []*groupStage {
	t.Helper()
	return compositionPeers(t, n, "integrate")
}
func compositionPeers(t *testing.T, n int, stage string) []*groupStage {
	t.Helper()
	data, policyErr := os.ReadFile("../../" + proof.StagePolicyPath)
	if policyErr != nil {
		t.Fatal(policyErr)
	}
	decl := ""
	clean := strings.ReplaceAll(
		string(data),
		`checks = [{ name="check", phase="check", argv=["scripts/in-devenv", "-c", "just check"], limit=1800 }]
`,
		"",
	)
	// These peer cases deliberately exercise a project mapping a whole
	// check to integration. Orrery's own integration selects affected readers.
	if stage == "integrate" {
		clean = strings.Replace(clean, `stage = "integrate"
scope = { required = true, phases = ["check-changed"`, `stage = "integrate"
scope = { required = true, phases = ["check", "check-changed"`, 1)
	}
	policyText := strings.Replace(clean, `stage = "`+stage+`"`, `stage = "`+stage+`"
checks = [{ name="check", phase="check", argv=["scripts/in-devenv", "-c", "just check"], limit=1800 }]`, 1)
	if stage == "print" {
		stage = store.TakeMainKind
		policyText, decl = printPolicy, printCatalog
	}
	targets := make([]string, n)
	for i := range targets {
		targets[i] = stage
	}
	return projectPeers(t, policyText, decl, targets)
}

func projectPeers(t *testing.T, policyText, decl string, targets []string) []*groupStage {
	t.Helper()
	ctx := t.Context()
	n := len(targets)
	p, pin, stages, policy := productionFixtureFiles(t, policyText, decl)
	peers := make([]string, n-1)
	for i := range peers {
		peers[i] = fmt.Sprintf("test-1234567/peer-%d", i)
	}
	first := activationDelivery(t, p, pin, stages, nil, peers...)
	placement := &groupPlacement{productionStages: p, finish: true, peer: true}
	if decl != "" {
		placement.coverage = map[string][]string{"book": {"index", "print"}}
	}
	runs := enginehost.NewProofCoordinator(p.st, p.host.captures, p.check, placement, placement)
	runs.Services.Executor = placement
	runs.Services.Model = proof.RespondFunc(func(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
		r, err := placement.Decide(ctx, j)
		if choices := r.GetDecision().GetSelection().GetDispositions(); len(choices) == 1 {
			for _, rec := range j.Citations {
				if rec.GetObservation() != nil {
					choices[0].Action = "reuse"
					choices[0].Reason = "same verified inputs"
					choices[0].Coverage = &v1.ProofRecord_Coverage{Basis: "same suite", Members: []string{rec.Id}}
					break
				}
			}
		}
		return r, err
	})
	out := make([]*groupStage, 0, n)
	for i, id := range append([]string{first.ID}, peers...) {
		stage := targets[i]
		binding := policy.Bindings[slices.IndexFunc(policy.Bindings, func(b proof.StageBinding) bool { return b.Stage == stage })]
		row, readErr := p.st.Epic(ctx, id)
		if readErr != nil {
			t.Fatal(readErr)
		}
		node := store.NodeRun{
			Path: "integrate",
			Node: stage, Kind: stage,
			ID:       fmt.Sprintf("run-%d", i),
			Attempt:  1,
			Round:    1,
			Mark:     1,
			Revision: row.StoredBase,
			State:    "running",
		}
		if stage == store.TakeMainKind {
			node.Path = "M2/take_main"
		}
		if slices.Contains(targets, store.TakeMainKind) {
			node.Revision = "merged-origin"
		}
		if err := p.st.StartNodes(ctx, id, []store.NodeRun{node}, nil, routingNow()); err != nil {
			t.Fatal(err)
		}
		spec, a, _, agreementErr := p.agreement(ctx, row)
		if agreementErr != nil {
			t.Fatal(agreementErr)
		}
		if node.Revision != row.StoredBase {
			if err := p.st.ClaimBatch(ctx, id, node.Path, node.Attempt, node.Revision, "refs", "{}", nil); err != nil {
				t.Fatal(err)
			}
			spec.Provisional = true
			spec.Composition = &proof.Composition{}
		}
		spec.InputDigest, spec.ResolutionDigest = "test-input", "test-resolution"
		spec.Node, spec.Attempt, spec.Round, spec.Generation, spec.Candidate = node.Path, node.Attempt, node.Round, node.Mark, node.Revision
		key, stageErr := p.st.PrepareStage(ctx, a, spec, binding)
		if stageErr != nil {
			t.Fatal(stageErr)
		}
		a.Access.Stage = key
		out = append(
			out,
			&groupStage{
				p:         p,
				pin:       pin,
				spec:      spec,
				binding:   binding,
				a:         a,
				key:       key,
				placement: placement,
				runs:      runs,
				driver:    enginehost.ProofStageDriver{StageService: placement, Runs: runs},
			},
		)
	}
	return out
}

func runPeer(ctx context.Context, s *groupStage) error {
	return s.driver.RunBinding(ctx, s.a, s.spec, s.binding, *s.pin, "", groupObligations(), nil)
}

// A fresh driver with a separate database connection cannot see any of
// the original coordinator's in-memory notification state.
func reopenReceiver(t *testing.T, s *groupStage) {
	t.Helper()
	path, err := store.Path(s.p.getenv)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if e := st.Close(); e != nil {
			t.Error(e)
		}
	})
	p := &productionStages{
		st: st, StageCompletion: st, DeliveryInspection: st,
		host: s.p.host, hosts: s.p.hosts, getenv: s.p.getenv,
		discovery: new(enginehost.RecipeDiscovery),
	}
	s.p = p
	s.placement.productionStages = p
	s.a.Access = enginehost.ProofRunAccess(st, s.spec.Actor)
	s.a.Access.Stage = s.key
	runs := enginehost.NewProofCoordinator(st, p.host.captures, p.check, s.placement, s.placement)
	runs.Services.Model = s.runs.Services.Model
	runs.Services.Executor = s.placement
	s.driver.Runs, s.runs = runs, runs
	p.driver = s.driver
	p.StageDecisions, p.StageScheduling = s.driver, s.driver
}

func TestCompletedPeerChecks(t *testing.T) {
	t.Parallel()
	peers := peerStages(t, 2)
	for i, s := range peers {
		if i > 0 {
			reopenReceiver(t, s)
		}
		if err := runPeer(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	if got := peers[0].placement.launches.Load(); got != 1 {
		t.Fatalf("%d launches for identical suite", got)
	}
}

func TestConcurrentPeerChecks(t *testing.T) {
	t.Parallel()
	peers := compositionPeers(t, 7, store.TakeMainKind)
	results := make(chan error, len(peers))
	for _, s := range peers {
		go func() { results <- runPeer(t.Context(), s) }()
	}
	for range peers {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	verifyPeerResults(t, peers, 1)
}

func verifyPeerResults(t *testing.T, peers []*groupStage, launches int64) {
	t.Helper()
	if got := peers[0].placement.launches.Load(); got != launches {
		t.Errorf("%d launches, want %d", got, launches)
	}
	seen := map[string]bool{}
	for _, s := range peers {
		rows, err := s.p.InspectDelivery(t.Context(), s.a, s.key.Activation)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range groupObligations() {
			r := groupRow(rows, id)
			if r == nil || !r.Resolved() || seen[r.ApplicationID] || seen[r.VerdictID] {
				t.Fatalf("%s missing independent %s decision", s.spec.Change, id)
			}
			seen[r.ApplicationID], seen[r.VerdictID] = true, true
		}
	}
}

type denyPeerOutput struct{ own string }

func (d denyPeerOutput) AuthorizeProof(
	_ context.Context,
	_ proof.Principal,
	scope *v1.ProofRecord_Scope,
	out *v1.ProofRecord_Output,
) error {
	if scope.Change != d.own && out != nil {
		return proof.ErrForbidden
	}
	return nil
}

func TestPeerBoundaries(t *testing.T) {
	t.Parallel()
	for _, test := range []string{"different tree", "denied output", "private sample", "legacy"} {
		t.Run(test, func(t *testing.T) {
			t.Parallel()
			peers := peerStages(t, 2)
			a, b := peers[0], peers[1]
			if test == "private sample" {
				a.a.Independent = true
			}
			if test == "legacy" {
				a.placement.peer = false
			}
			if err := runPeer(t.Context(), a); err != nil {
				t.Fatal(err)
			}
			first := a.placement.launches.Load()
			if test == "different tree" {
				b.placement.changedTree = true
			}
			if test == "denied output" {
				b.a.Access.Authorizer = denyPeerOutput{b.spec.Change}
				model := b.runs.Services.Model
				b.runs.Services.Model = proof.RespondFunc(
					func(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
						for _, rec := range j.Citations {
							if rec.GetObservation() != nil && rec.GetScope().GetChange() != b.spec.Change {
								return nil, fmt.Errorf("exposed foreign observation %s", rec.Id)
							}
						}
						return model.Decide(ctx, j)
					},
				)
			}
			if err := runPeer(t.Context(), b); err != nil {
				t.Fatal(err)
			}
			verifyPeerResults(t, peers, first+1)
		})
	}
}

// Interrupt after admission has committed, before returning the observation.
type interruptedPeer struct {
	*groupPlacement
	interrupt context.CancelFunc
}

func (p interruptedPeer) Observe(
	_ context.Context,
	_ proof.RunAuthority,
	_ proof.RunWork,
	_ func(*proof.Record) error,
) (*v1.ProofRecord_Executed, error) {
	p.interrupt()
	return nil, context.Canceled
}

// On restart the receiver can return to the flow before the producer is
// resumed. Only an actual daemon wake may schedule the next pass.
func TestPeerFlowWake(t *testing.T) {
	t.Parallel()
	peers := compositionPeers(t, 2, store.TakeMainKind)
	a, b := peers[0], peers[1]
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a.runs.Services.Executor = interruptedPeer{a.placement, cancel}
	if err := runPeer(ctx, a); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost observation: %v", err)
	}
	h := a.p.host
	runs := h.proofRuns
	runs.Services.Executor = a.placement
	runs.Services.Model = a.runs.Services.Model
	runs.Services.Resolver = a.placement
	// Keep the restarted coordinator's per-change lock. Copying the old
	// application lets a concurrent member advance the proof predecessor
	// between another member's verdict read and append.
	application, ok := runs.Services.Application.(enginehost.ProofApplicability)
	if !ok {
		t.Fatal("expected the daemon's proof application service")
	}
	application.Resolver, application.Model = a.placement, a.placement
	runs.Services.Application = application
	b.driver.Runs = runs
	var advanced bool
	h.flowWake.set(func(ids []string) {
		if !slices.Contains(ids, b.spec.Change) {
			return
		}
		if err := runPeer(t.Context(), b); err != nil {
			t.Errorf("resumed peer: %v", err)
			return
		}
		advanced = true
	})
	if err := runPeer(t.Context(), b); !errors.Is(err, proof.ErrCheckRunning) {
		t.Fatalf("receiver did not wait: %v", err)
	}
	if advanced {
		t.Fatal("receiver ran before producer")
	}
	if err := runs.Resume(t.Context(), a.a); err != nil {
		t.Fatal(err)
	}
	if !advanced {
		t.Fatal("recovered proof never woke the waiting Change")
	}
	verifyPeerResults(t, peers, 1)
}

func TestPeerRecovery(t *testing.T) {
	t.Parallel()
	peers := compositionPeers(t, 2, store.TakeMainKind)
	checkPeerRecovery(t, peers, groupObligations())
	verifyPeerResults(t, peers, 1)
}

func checkPeerRecovery(t *testing.T, peers []*groupStage, members []string) {
	t.Helper()
	a, b := peers[0], peers[1]
	run := func(ctx context.Context, s *groupStage) error {
		return s.driver.RunBinding(ctx, s.a, s.spec, s.binding, *s.pin, "", members, nil)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a.runs.Services.Executor = interruptedPeer{a.placement, cancel}
	if err := run(ctx, a); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost observation: %v", err)
	}
	if a.placement.launches.Load() != 1 {
		t.Fatal("no admission")
	}
	reopenReceiver(t, b)
	if err := run(t.Context(), b); !errors.Is(err, proof.ErrCheckRunning) || b.placement.launches.Load() != 1 {
		t.Fatalf(
			"early receiver needs to wait for the admitted producer: err=%v launches=%d",
			err,
			b.placement.launches.Load(),
		)
	}
	reopenReceiver(t, a)
	if err := a.runs.Resume(t.Context(), a.a); err != nil {
		t.Fatal(err)
	}
	reopenReceiver(t, b)
	if err := run(t.Context(), b); err != nil {
		t.Fatal(err)
	}
}

const printPolicy = `version=1
[[bindings]]
stage="take_main"
checks=[{name="print",phase="print",argv=["./tool","test"],limit=120}]
scope={phases=["print"],required=true}
`
const printCatalog = `version=1
[[recipes]]
id="book"
directory="."
argv=["./tool","test"]
members=[{id="index",selector="index"},{id="print",selector="print"}]
[[obligations]]
id="index"
recipe="book"
scope={phases=["print"],required=true}
witnesses=[{id="index",member="index",assertion="index complete"}]
[[obligations]]
id="print"
recipe="book"
scope={phases=["print"],required=true}
witnesses=[{id="print",member="print",assertion="book readable"}]
`

func TestBookProject(t *testing.T) {
	t.Parallel()
	peers := compositionPeers(t, 2, "print")
	for _, s := range peers {
		if err := s.driver.RunBinding(
			t.Context(),
			s.a,
			s.spec,
			s.binding,
			*s.pin,
			"",
			[]string{"index", "print"},
			nil,
		); err != nil {
			t.Fatal(err)
		}
		rows, err := s.p.InspectDelivery(t.Context(), s.a, s.key.Activation)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"index", "print"} {
			if row := groupRow(rows, name); row == nil || !row.Resolved() {
				t.Fatalf("unresolved %s", name)
			}
		}
	}
	if got := peers[0].placement.launches.Load(); got != 1 {
		t.Fatalf("%d book runs", got)
	}
}

// Leave the physical producer queued before admission until every
// subscriber has actually seen its placement choice.
type admissionBarrier struct {
	*groupPlacement
	queued, release chan struct{}
	entries         atomic.Int64
	reviewed, early atomic.Bool
}

func (p *admissionBarrier) Launch(
	ctx context.Context,
	auth proof.RunAuthority,
	w proof.RunWork,
) (*v1.ProofRecord_Attempt, error) {
	if p.entries.Add(1) > 1 && !p.reviewed.Load() {
		p.early.Store(true)
	}
	select {
	case p.queued <- struct{}{}:
	default:
	}
	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("placement: %w", ctx.Err())
	case <-p.release:
		return p.groupPlacement.Launch(ctx, auth, w)
	}
}

func TestWaitingPeerFailure(t *testing.T) {
	t.Parallel()
	peers := compositionPeers(t, 4, store.TakeMainKind)
	a := peers[0]
	p := &admissionBarrier{groupPlacement: a.placement, queued: make(chan struct{}, 1), release: make(chan struct{})}
	a.runs.Services.Executor = p
	model := a.runs.Services.Model
	waiting := make(chan string, 20)
	a.runs.Services.Model = proof.RespondFunc(func(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
		r, err := model.Decide(ctx, j)
		if strings.Contains(j.Request.Reason, "Matching producer") {
			waiting <- j.Request.Scope.Change
		}
		if j.Request.Scope.Change == a.spec.Change && r.GetDecision().GetReview() != nil {
			r.GetDecision().GetReview().Assertion.Outcome = v1.ProofRecord_OUTCOME_FAILED
			p.reviewed.Store(true)
		}
		return r, err
	})
	run := func(ctx context.Context, s *groupStage) <-chan error {
		done := make(chan error, 1)
		go func() { done <- runPeer(ctx, s) }()
		return done
	}
	ctx := t.Context()
	first := run(ctx, a)
	select {
	case <-p.queued:
	case err := <-first:
		t.Fatalf("no queue: %v", err)
	}
	stopped, cancel := context.WithCancel(ctx)
	defer cancel()
	interrupted := run(stopped, peers[1])
	select {
	case <-waiting:
	case err := <-interrupted:
		t.Fatalf("did not wait: %v", err)
	}
	cancel()
	if err := <-interrupted; err == nil {
		t.Fatal("canceled subscriber claimed a result")
	}
	b, c := run(ctx, peers[2]), run(ctx, peers[3])
	seen := map[string]bool{}
	for !seen[peers[2].spec.Change] || !seen[peers[3].spec.Change] {
		select {
		case id := <-waiting:
			seen[id] = true
		case err := <-b:
			t.Fatalf("early receiver: %v", err)
		case err := <-c:
			t.Fatalf("early receiver: %v", err)
		}
	}
	if p.entries.Load() != 1 || p.launches.Load() != 0 {
		t.Fatal("duplicate admission before producer")
	}
	close(p.release)
	for _, done := range []<-chan error{first, b, c} {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if p.early.Load() || p.entries.Load() != 2 {
		t.Fatalf("unexpected placement entries: %d early=%t", p.entries.Load(), p.early.Load())
	}
	verifyPeerResults(t, []*groupStage{a, peers[2], peers[3]}, 2)
}

func TestCheckMeasurementRefusals(t *testing.T) {
	t.Parallel()
	s := peerStages(t, 1)[0]
	m := &v1.ProofRecord_Manifest{
		Recipe:            "book",
		Argv:              []string{"./tool"},
		Directory:         ".",
		DeclarationSha256: s.pin.SHA256,
		Coverage:          &v1.ProofRecord_Coverage{Kind: "print", Basis: "base"},
	}
	in, err := s.placement.Resolve(
		t.Context(),
		s.a,
		proof.InputRequest{
			Requested: m,
			Receiver:  &v1.ProofRecord_Consumer{Scope: &v1.ProofRecord_Scope{Change: "owner"}},
		},
	)
	if err != nil || proof.Measurement(in.Actual) == nil {
		t.Fatalf("baseline %v", err)
	}
	for _, mutate := range []func(*v1.ProofRecord_Manifest){
		func(m *v1.ProofRecord_Manifest) {
			m.Config = append([]*v1.ProofRecord_Input{m.Config[len(m.Config)-1]}, m.Config...)
		},
		func(m *v1.ProofRecord_Manifest) { m.RequestedOverlays = []*v1.ProofRecord_Overlay{{}} },
		func(m *v1.ProofRecord_Manifest) { m.Coverage.Gaps = []string{"unknown"} },
	} {
		changed := proto.CloneOf(in.Actual)
		mutate(changed)
		changed.Digest, err = proof.ManifestDigest(changed)
		if err != nil || proof.Measurement(changed) != nil {
			t.Fatal("bad identity", err)
		}
	}
	in.Actual.Tree = "stale"
	if proof.Measurement(in.Actual) != nil {
		t.Fatal("accepted stale digest")
	}
}

// Two Changes at the same provisional commit owe the same reviewed suite.
// The sync and integration have different node, activation and review owners.
func crossStagePeers(t *testing.T, differentCommand bool) []*groupStage {
	t.Helper()
	data, err := os.ReadFile("../../" + proof.StagePolicyPath)
	if err != nil {
		t.Fatal(err)
	}
	policy := strings.Replace(string(data), `stage = "integrate"
scope = { required = true, phases = ["check-changed"`, `stage = "integrate"
checks = [{ name="check", phase="check", argv=["scripts/in-devenv", "-c", "just check"], limit=1800 }]
scope = { required = true, phases = ["check", "check-changed"`, 1)
	if differentCommand {
		policy = strings.Replace(policy, "just check", "just check-branch", 1)
	}
	return projectPeers(t, policy, "", []string{store.TakeMainKind, "integrate"})
}

func TestCrossStageChecks(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"completed", "concurrent", "recovering", "different command"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			peers := crossStagePeers(t, mode == "different command")
			a, b := peers[0], peers[1]
			ctx := t.Context()
			want := int64(1)
			switch mode {
			case "different command":
				want++
				fallthrough
			case "completed":
				if err := runPeer(ctx, a); err != nil {
					t.Fatal(err)
				}
				reopenReceiver(t, b)
			case "concurrent":
				done := make(chan error, len(peers))
				for _, s := range peers {
					go func() { done <- runPeer(ctx, s) }()
				}
				for range peers {
					if err := <-done; err != nil {
						t.Error(err)
					}
				}
				verifyPeerResults(t, peers, 1)
				return
			case "recovering":
				checkPeerRecovery(t, peers, groupObligations())
				verifyPeerResults(t, peers, 1)
				return
			}
			if err := runPeer(ctx, b); err != nil {
				t.Fatal(err)
			}
			verifyPeerResults(t, peers, want)
		})
	}
}

// The repository's pinned policy selects this same recipe at both boundaries,
// independently of the whole project check that only the sync owes.
func TestSelectedPeerChecks(t *testing.T) {
	t.Parallel()
	t.Run("admission", selectedPeerAdmission)
	for _, mode := range []string{"match", "recovering", "external", "withdrawn", "independent"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			peers := projectPeers(t, "", "", []string{store.TakeMainKind, "integrate"})
			a, b := peers[0], peers[1]
			members := []string{"selected-lint", "selected-race", "selected-sockets", "selected-budget"}
			a.placement.coverage = map[string][]string{"go-selected": members}
			run := func(s *groupStage) {
				t.Helper()
				if err := s.driver.RunBinding(ctx, s.a, s.spec, s.binding, *s.pin, "", members, nil); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "recovering" {
				checkPeerRecovery(t, peers, members)
			} else {
				run(a)
			}
			if got := a.placement.launches.Load(); got != 1 {
				t.Fatalf("producer launches = %d", got)
			}
			original, err := a.p.InspectDelivery(ctx, a.a, a.key.Activation)
			if err != nil {
				t.Fatal(err)
			}
			want := int64(1)
			switch mode {
			case "external":
				b.placement.changedMember = members[0]
				want++
			case "withdrawn":
				if err := a.p.st.InvalidateStage(ctx, a.a, a.key.Activation, "withdrawn"); err != nil {
					t.Fatal(err)
				}
				want++
			case "independent":
				model := b.runs.Services.Model
				b.runs.Services.Model = proof.RespondFunc(
					func(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
						r, err := model.Decide(ctx, j)
						for _, d := range r.GetDecision().GetSelection().GetDispositions() {
							if j.Request.GetRequest().GetReceiver().Obligation == members[0] {
								d.Action, d.SeparateSample, d.Coverage = "run", proto.Bool(true), nil
							}
						}
						return r, err
					},
				)
				want++
			}
			if mode != "recovering" {
				run(b)
			}
			if got := b.placement.launches.Load(); got != want {
				t.Errorf("selected Go suite launched %d times, want %d", got, want)
			}
			rows, err := b.p.InspectDelivery(ctx, b.a, b.key.Activation)
			if err != nil {
				t.Fatal(err)
			}
			for i, id := range members {
				row := groupRow(rows, id)
				if row == nil || !row.Resolved() {
					t.Fatalf("unresolved %s", id)
				}
				borrowed := mode != "withdrawn" && (mode == "match" || mode == "recovering" || i != 0)
				source := groupRow(original, id)
				if source == nil || !source.Resolved() || source.ApplicationID == row.ApplicationID ||
					source.VerdictID == row.VerdictID {
					t.Fatalf("missing distinct reviews of %s", id)
				}
				cited := row.Verdicts.Execution.ObservationIds
				if len(cited) != 1 || slices.Equal(cited, source.Verdicts.Execution.ObservationIds) != borrowed {
					t.Errorf("%s cites %v, want borrowed=%t", id, cited, borrowed)
				}
			}
			if mode == "match" {
				if err := a.p.st.InvalidateStage(ctx, a.a, a.key.Activation, "withdrawn after use"); err != nil {
					t.Fatal(err)
				}
				_, err = b.p.InspectDelivery(ctx, b.a, b.key.Activation)
				if !errors.Is(err, store.ErrStalePeerSource) {
					t.Fatalf("rechecked citation after withdrawal: %v", err)
				}
			}
		})
	}
}

// Hold the producer before admission. A canceled receiver and a receiver
// whose node has ended must not control the producer or inherit its result.
func selectedPeerAdmission(t *testing.T) {
	t.Parallel()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	peers := projectPeers(t, "", "", []string{store.TakeMainKind, "integrate", "integrate", "integrate"})
	a := peers[0]
	due := []string{"selected-race"}
	a.placement.coverage = map[string][]string{"go-selected": due}
	p := &admissionBarrier{groupPlacement: a.placement, queued: make(chan struct{}, 1), release: make(chan struct{})}
	a.runs.Services.Executor = p
	model := a.runs.Services.Model
	waiting := make(chan string, len(peers))
	a.runs.Services.Model = proof.RespondFunc(func(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
		if strings.Contains(j.Request.Reason, "Matching producer") {
			waiting <- j.Request.Scope.Change
		}
		return model.Decide(ctx, j)
	})
	start := func(ctx context.Context, s *groupStage) <-chan error {
		done := make(chan error, 1)
		go func() {
			done <- s.driver.RunBinding(ctx, s.a, s.spec, s.binding, *s.pin, "", due, nil)
		}()
		return done
	}
	first := start(ctx, a)
	select {
	case <-p.queued:
	case err := <-first:
		t.Fatalf("producer never queued: %v", err)
	}
	join := func(ctx context.Context, s *groupStage) <-chan error {
		t.Helper()
		done := start(ctx, s)
		select {
		case id := <-waiting:
			if id != s.spec.Change {
				t.Fatalf("wrong subscriber %s", id)
			}
		case <-p.queued:
			t.Fatal("second admission while the producer is queued")
		case err := <-done:
			t.Fatalf("subscriber did not wait: %v", err)
		}
		return done
	}
	stopped, cancel := context.WithCancel(ctx)
	defer cancel()
	canceled := join(stopped, peers[1])
	cancel()
	if err := <-canceled; err == nil {
		t.Fatal("canceled receiver completed")
	}
	stale := join(ctx, peers[2])
	current := join(ctx, peers[3])
	ended := []store.NodeEnd{{Path: peers[2].spec.Node, Outcome: "failed"}}
	if err := a.p.st.EndNodes(ctx, peers[2].spec.Change, ended, routingNow()); err != nil {
		t.Fatal(err)
	}
	close(p.release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-stale; !errors.Is(err, proof.ErrStale) {
		t.Fatalf("ended receiver: %v", err)
	}
	if err := <-current; err != nil {
		t.Fatal(err)
	}
	if p.entries.Load() != 1 || p.launches.Load() != 1 {
		t.Fatalf("admissions=%d launches=%d", p.entries.Load(), p.launches.Load())
	}
}

// Keep production citation loading, selection and joint assessment in this
// path. Only the step replies and physical executor are scripted.
func TestSelectedPeerAssessment(t *testing.T) {
	t.Parallel()
	peers := projectPeers(t, "", "", []string{store.TakeMainKind, "integrate"})
	due := []string{"selected-race"}
	p := peers[0].placement
	p.coverage = map[string][]string{"go-selected": due}
	executor := &proofObservation{groupPlacement: p}
	script := &proofStepScript{results: make(map[string]string), offerReuse: true}
	for _, s := range peers {
		model, err := s.p.model(&v1.ProofRecord_Scope{
			Change: s.spec.Change, Repository: s.spec.Repository, Candidate: s.spec.Candidate,
		}, s.spec.Actor)
		if err != nil {
			t.Fatal(err)
		}
		model.Steps = script
		s.driver.Runs = enginehost.NewProofCoordinator(s.p.st, s.p.host.captures, s.p.check, p, &model)
		s.driver.Runs.Services.Executor = executor
		if err := s.driver.RunBinding(t.Context(), s.a, s.spec, s.binding, *s.pin, "", due, nil); err != nil {
			t.Fatal(err)
		}
	}
	script.mu.Lock()
	defer script.mu.Unlock()
	t.Logf(
		"launches %d, observations %d, verifier starts %+v",
		p.launches.Load(),
		executor.observations.Load(),
		script.starts,
	)
	if p.launches.Load() != 1 || executor.observations.Load() != 1 ||
		script.starts != (proofStepCounts{selection: 1, assessment: 2}) {
		t.Fatal("expected one shared execution and a separate assessment for each receiver")
	}
}

// A reviewed reporter can opt an ordinary phase into peer matching without
// claiming that the whole phase implements a named project gate.
func TestProjectPeerPhase(t *testing.T) {
	t.Parallel()
	const policy = `version=1
[[bindings]]
stage="take_main"
scope={phases=["print"],required=true}
[[bindings]]
stage="integrate"
scope={phases=["print"],required=true}
`
	for _, tc := range []struct {
		phase, declared string
		secondary       bool
		want            int64
	}{
		{"print", "print", false, 1},
		{"print", "other", false, 2},
		{"check-changed", "", false, 2},
		{"print", "print", true, 2},
	} {
		t.Run(tc.phase+"-"+tc.declared, func(t *testing.T) {
			t.Parallel()
			rename := func(s string) string { return strings.ReplaceAll(s, `phases=["print"]`, `phases=["`+tc.phase+`"]`) }
			stages, catalog := rename(policy), rename(printCatalog)
			if tc.secondary {
				stages += `[[bindings]]
stage="integration"
scope={phases=["layout"],required=true}
`
				catalog = strings.ReplaceAll(catalog, `phases=["print"]`, `phases=["layout","print"]`)
			}
			peers := projectPeers(t, stages, catalog, []string{store.TakeMainKind, "integrate"})
			peers[0].placement.peerPhase = tc.declared
			for _, s := range peers {
				if err := s.driver.RunBinding(
					t.Context(),
					s.a,
					s.spec,
					s.binding,
					*s.pin,
					"",
					[]string{"index"},
					nil,
				); err != nil {
					t.Fatal(err)
				}
			}
			if got := peers[0].placement.launches.Load(); got != tc.want {
				t.Fatalf("launches=%d want %d", got, tc.want)
			}
		})
	}
}
