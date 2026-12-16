//go:build proofreplay

package integration_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

const combinedDeclaration = `version=1
[[recipes]]
id = "claims"
directory = "."
argv = ["go", "run", "./scripts/proofproject", "run", "claims"]
discovery = [{kind="claim", argv=["go", "run", "./scripts/proofproject", "discover", "claims"], format="proofproject/v1", required=true}]
inputs = [
  {kind="external", name="accepted claim authority and witnesses", required=true},
  {kind="selection", name="base", required=true},
  {kind="tree", name="candidate", required=true},
  {kind="toolchain", name="devenv", required=true},
]
members = [
  {id="accepted-claim", selector="accepted-claim"},
]

[[obligations]]
id = "accepted-claim"
recipe = "claims"
scope = {required=true, phases=["claim"]}
witnesses = [{id="accepted-claim", member="accepted-claim", assertion="accepted-claim"}]
[[obligations]]
id="regression"
recipe="claims"
scope={required=true,phases=["green"]}
witnesses=[{id="accepted-claim",member="accepted-claim",assertion="existing tests still pass"}]
[[obligations]]
id="published"
recipe="claims"
scope={required=true,after_release=true,fresh=true,phases=["published"]}
witnesses=[{id="accepted-claim",member="accepted-claim",assertion="the shipped version is available"}]
`

const releasePolicyText = `version=1
[[bindings]]
stage="fulfillment"
scope={required=true,phases=["claim"]}
[[bindings]]
stage="release"
scope={required=true,phases=["green","claim"]}
[[bindings]]
stage="release"
gate="published"
scope={required=true,fresh=true,after_release=true,phases=["published"]}
[[bindings]]
stage="integrate"
scope={required=true,phases=["green"]}
[[bindings]]
stage="round"
scope={required=true,phases=["green"]}
[[bindings]]
stage="take_main"
scope={required=true,phases=["green"]}
[[bindings]]
stage="task"
scope={required=true,phases=["green"]}
`

const combinedClaim = "The reader expects the version the producer exports."

func reviewedChange(t *testing.T, c CutoverCase) CutoverCase {
	t.Helper()
	git := func(args ...string) string { return replayGit(t, c.Repository, args...) }

	git("switch", "--detach", c.Base)
	// Keep the reviewed go run argv while reusing the assembled dispatcher.
	replayWrite(t, c.Repository, "scripts/proofproject/main.go", `package main
import ("os";"syscall")
func main(){
 binary:=os.Getenv("REPLAY_DISPATCHER")
 if err:=os.Setenv("PATH",os.Getenv("REPLAY_PATH"));err!=nil{panic(err)}
 if err:=syscall.Exec(binary, append([]string{binary},os.Args[1:]...),os.Environ());err!=nil{panic(err)}
}
`)
	replayWrite(t, c.Repository, proof.DeclarationPath, combinedDeclaration)
	replayWrite(t, c.Repository, proof.StagePolicyPath, releasePolicyText)
	git("add", ".")
	git("commit", "-qm", "review delivery")
	c.Base = git("rev-parse", "HEAD")
	git("push", "-q", "origin", "HEAD:main")
	git("cherry-pick", c.Candidate)

	c.Candidate = git("rev-parse", "HEAD")
	for i := range c.Delivery {
		c.Delivery[i].Base = c.Base
		c.Delivery[i].Candidate = c.Candidate
	}
	return c
}

func releasePlan(t *testing.T, cases []CutoverCase) (*store.Store, string, []store.ChangeRow) {
	t.Helper()
	ctx := t.Context()
	at := newClockDriver(t).Now()
	path := filepath.Join(t.TempDir(), "orrery.db")
	st := traceStore(t, path)
	t.Cleanup(func() { traceCheck(t, st.Close()) })
	const actor = "director"
	rows := make([]store.ChangeRow, 0, len(cases))
	plan := &v1.DeliveryPlan{}

	for i, c := range cases {
		id := c.ID
		git := func(args ...string) string { return replayGit(t, c.Repository, args...) }
		policy := []byte(releasePolicyText)
		pin, err := proof.Resolve(
			ctx,
			replayBlob{git("rev-parse", c.Base+":"+proof.DeclarationPath), []byte(combinedDeclaration)},
			proof.ResolveRequest{Repository: c.Repository, Host: testHost, Base: c.Base, Authority: "reviewed replay"},
		)
		traceCheck(t, err)
		stages, err := proof.PinStages(pin, git("rev-parse", c.Base+":"+proof.StagePolicyPath), policy)
		traceCheck(t, err)
		spec := traceContract(
			traceProject{scope: &v1.ProofRecord_Scope{Change: id, Repository: c.Repository, Base: c.Base}},
			"R1",
		)
		spec.Title, spec.Intent, spec.Requirements[0].Text = "Version agreement", combinedClaim, combinedClaim
		item := spec.Requirements[0].Item
		item.Kind, item.Supplied, item.Conclusion = "capture", nil, combinedClaim
		item.Capture = []string{"sh", "-ec", fmt.Sprintf(`grep -Eq '^const Version = [12]$' core/version.go
if test -n "$ORRERY_DELIVERY_%[1]d"; then cmp core/version.go "$ORRERY_DELIVERY_%[1]d/core/version.go"; fi`, 1-i)}
		if len(cases) == 1 {
			item.Capture = []string{"sh", "-ec", "test -s core/version.go"}
			if c.Input.Variant != "" {
				item.Capture = reducedPlan(c, nil)[0].argv
			}
			spec.Requirements[0].Text = "The configured candidate check passes"
			item.Conclusion = spec.Requirements[0].Text
		}
		item.Limit = 60
		body, err := protojson.Marshal(spec)
		traceCheck(t, err)
		member := &v1.DeliveryChange{
			Id:            id,
			Title:         spec.Title,
			Repository:    c.Repository,
			Host:          testHost,
			Target:        "main",
			Base:          c.Base,
			Reason:        combinedClaim,
			Specification: string(body),
		}
		if i == 0 {
			if len(cases) == 1 {
				member.Owns = []string{"R1"}
			} else {
				member.Contributes = []string{"R1"}
			}
			traceCheck(
				t,
				st.ApplyEngine(ctx, []store.EngineOp{store.EngineAdd{ID: actor, Dir: c.Repository, State: "idle"}}, at),
			)
			traceCheck(
				t,
				st.CreateDesign(
					ctx,
					store.Design{ID: traceDesign, Title: spec.Title, Conversation: actor, Created: at},
				),
			)
			spec.Id = evidenceKillAgreement
			agreement, marshalErr := protojson.Marshal(spec)
			traceCheck(t, marshalErr)
			traceCheck(
				t,
				st.ProposeContractInDesign(
					ctx,
					traceDesign,
					spec.Id,
					store.ContractVersion{
						Title:      spec.Title,
						Repository: c.Repository,
						Body:       string(agreement),
						Writer:     actor,
						At:         at.Unix(),
					},
				),
			)
		} else {
			member.Owns = []string{"R1"}
		}
		plan.Changes = append(plan.Changes, member)
		row := store.ChangeRow{
			ID:           id,
			Repository:   c.Repository,
			Host:         testHost,
			Title:        spec.Title,
			Base:         c.Base,
			Phase:        "accepted",
			Created:      at,
			Changed:      at,
			ProofPin:     pin,
			ProofStages:  stages,
			Requirements: []store.ChangeRequirement{store.RequirementOf(spec.Requirements[0])},
		}
		row.ReleaseSteps = []store.EpicReleaseStep{
			{Kind: releasestep.KindPushMain, Params: releasestep.Params{Branch: "main"}},
		}
		row.Workflow.Name = store.DefaultWorkflowName
		rows = append(rows, row)
	}
	stage := func(context.Context, string, []string) (store.AcceptedOpen, error) { return store.AcceptedOpen{}, nil }
	req := &v1.DeliveryDecideRequest{
		Contract: evidenceKillAgreement,
		Version:  1,
		Action:   "plan",
		Reason:   combinedClaim,
		Proposed: plan,
	}
	_, err := st.DecideDelivery(ctx, req, "director", actor, at, nil, stage)
	traceCheck(t, err)
	req.Action, req.Proposed, req.Plan = "begin", nil, 1
	_, err = st.DecideDelivery(ctx, req, "owner", "", at, rows, stage)
	traceCheck(t, err)
	return st, path, rows
}

func versionChange(t *testing.T, build cutoverBuild, id string, i int) CutoverCase {
	t.Helper()
	c := reviewedChange(t, matchedTree(t, CutoverCase{ID: id, Input: ReplayInput{Scope: []string{"core"}}}, build.pin))
	git := func(args ...string) string { return replayGit(t, c.Repository, args...) }
	replayWrite(t, c.Repository, "core/version.go", fmt.Sprintf("package core\nconst Version = %d\n", i+1))
	git("add", ".")
	git("commit", "-qm", "local version")
	c.Candidate = git("rev-parse", "HEAD")
	return c
}

func releaseDelivery(t *testing.T) {
	ctx := t.Context()
	build := buildCutover(t)
	cases := []CutoverCase{versionChange(t, build, traceProducer, 0), versionChange(t, build, traceReader, 1)}
	st, path, rows := releasePlan(t, cases)
	at := rows[0].Created
	const actor = "director"
	req := &v1.DeliveryDecideRequest{Contract: evidenceKillAgreement, Version: 1, Plan: 1, Reason: combinedClaim}
	stage := func(context.Context, string, []string) (store.AcceptedOpen, error) { return store.AcceptedOpen{}, nil }
	for i, c := range cases {
		cases[i] = publishChange(t, st, path, build, c, rows[i], []string{"no-merge", "conflict"}[i])
	}
	delivery := func() *v1.DeliveryRecord {
		d, e := st.Delivery(ctx, &v1.DeliveryGetRequest{Change: traceReader})
		traceCheck(t, e)
		if d.State != store.PhaseVerifying {
			t.Fatal(d.State)
		}
		return d
	}
	judge := func(verdict, state string) *v1.DeliveryRecord {
		d := delivery()
		runs := map[string]string{}
		for _, e := range d.Requirements[0].Evidence {
			if !e.Applicable && e.InapplicableReason == "outside delivered revision" {
				t.Logf("R1 prior run=%s revision=%s inapplicable because %s", e.Run, e.Revision, e.InapplicableReason)
			}
			if e.Applicable && e.Phase == "interaction" && e.Verdict == verdict {
				runs[e.Change] = e.Run
			}
		}
		if runs[traceReader] == "" || runs[traceProducer] == "" || runs[traceReader] == runs[traceProducer] {
			t.Fatal(d.Requirements)
		}
		req.Action, req.Snapshot = "judge", d.Snapshot
		req.Verdicts = []*v1.DeliveryVerdict{
			{
				Requirement: "R1",
				Verdict:     verdict,
				Reason:      "Compared both delivered version files from each receiver",
				Runs:        []string{runs[traceReader], runs[traceProducer]},
			},
		}
		var foreign *store.WorkingConversationError
		if _, foreignErr := st.DecideDelivery(
			ctx,
			req,
			"judge",
			"former-director",
			at,
			nil,
			stage,
		); !errors.As(
			foreignErr,
			&foreign,
		) {
			t.Fatalf("foreign Director: %v", foreignErr)
		}
		t.Log("foreign Director rejected for current snapshot")
		result, e := st.DecideDelivery(ctx, req, "judge", actor, at, nil, stage)
		traceCheck(t, e)
		if result.State != state {
			t.Fatal(result.State)
		}
		t.Logf(
			"Director R1 %s state=%s snapshot=%s owner and contributor interactions=%v",
			verdict,
			result.State,
			d.Snapshot,
			runs,
		)
		return d
	}
	for i, c := range cases {
		combinedObservation(t, path, st, build, delivery(), rows[i], c, false)
	}
	old := judge("fails", "needs_work")
	c := &cases[0]
	replayWrite(t, c.Repository, "core/version.go", "package core\nconst Version = 2\n")
	replayGit(t, c.Repository, "commit", "-qam", "match reader")
	c.Candidate = replayGit(t, c.Repository, "rev-parse", "HEAD")
	*c = publishChange(t, st, path, build, *c, rows[0], "repair")
	current := delivery()
	if current.Snapshot == old.Snapshot {
		t.Fatal("delivery vector did not change")
	}
	req.Action, req.Snapshot = "judge", old.Snapshot
	_, err := st.DecideDelivery(ctx, req, "judge", actor, at, nil, stage)
	if !errors.Is(err, store.ErrContractVersion) {
		t.Fatalf("stale judgment: %v", err)
	}
	t.Logf("stale judgment refused old=%s current=%s", old.Snapshot, current.Snapshot)
	for i, c := range cases {
		combinedObservation(t, path, st, build, delivery(), rows[i], c, true)
	}
	judge("holds", "fulfilled")
}

func combinedObservation(
	t *testing.T,
	path string,
	st *store.Store,
	build cutoverBuild,
	d *v1.DeliveryRecord,
	row store.ChangeRow,
	c CutoverCase,
	pass bool,
) {
	t.Helper()
	ctx := t.Context()
	rev := proof.AgreementRevision{Contract: d.Contract, Version: d.Version, Plan: d.Plan.Revision}
	spec, err := st.FulfillmentSpec(
		ctx,
		d,
		proof.ActivationSpec{
			Actor:             "director",
			Authority:         row.ProofPin.Authority,
			Host:              testHost,
			Repository:        c.Repository,
			Change:            c.ID,
			Design:            d.Design,
			TargetRef:         "main",
			Original:          rev,
			Effective:         rev,
			Authorized:        rev,
			AgreementBase:     c.Base,
			ExecutionBase:     c.Base,
			Requirement:       "R1",
			PolicyDigest:      row.ProofStages.SHA256,
			DeclarationDigest: row.ProofPin.SHA256,
		},
	)
	traceCheck(t, err)
	policy, err := row.ProofStages.Policy(row.ProofPin)
	traceCheck(t, err)
	auth := proof.RunAuthority{Access: enginehost.ProofRunAccess(st, spec.Actor), Isolation: c.Repository}
	if policy.Bindings[0].Stage != "fulfillment" || strings.Join(policy.Bindings[0].Scope.Phases, ",") != "claim" ||
		policy.Bindings[1].Stage != "release" || !slices.Contains(policy.Bindings[1].Scope.Phases, "green") {
		t.Fatal(policy.Bindings)
	}
	t.Logf(
		"R1 receiver=%s regression inapplicable at fulfillment because green is due at release and fulfillment selects claim only",
		c.ID,
	)
	key, err := st.PrepareStage(ctx, auth, spec, policy.Bindings[0])
	traceCheck(t, err)
	m := stageMeasurement{
		path: path, st: st, build: build, row: row, candidate: c,
		auth: auth, spec: spec, key: key, binding: policy.Bindings[0],
		obligation: "accepted-claim", phase: "claim", argv: row.Requirements[0].Item.Capture, pass: pass,
	}
	m.run(t)
}

type stageMeasurement struct {
	path              string
	st                *store.Store
	build             cutoverBuild
	row               store.ChangeRow
	candidate         CutoverCase
	auth              proof.RunAuthority
	spec              proof.ActivationSpec
	key               proof.StageKey
	binding           proof.StageBinding
	obligation, phase string
	argv              []string
	pass              bool
}

func (m stageMeasurement) run(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	path, st, build, row, c := m.path, m.st, m.build, m.row, m.candidate
	auth, spec, key, binding := m.auth, m.spec, m.key, m.binding
	ob, phase, argv, pass := m.obligation, m.phase, m.argv, m.pass
	root := filepath.Join(t.TempDir(), "wt")
	replayGit(t, c.Repository, "worktree", "add", "--detach", root, c.Candidate)
	const id = "accepted-claim"
	req := proof.RecipeRequest{
		Version:           proof.Version,
		Pin:               *row.ProofPin,
		DeclarationSHA256: row.ProofPin.SHA256,
		Base:              c.Base,
		Candidate:         c.Candidate,
		Root:              root,
		Artifacts:         releaseArtifacts(t),
		Phase:             phase,
		LocalChange:       c.ID,
		Delivery:          spec.Delivery,

		Expected: []proof.RecipeExpected{{Member: id, Obligation: ob, Witness: id}},
		Claims: []proof.RecipeClaim{
			{
				Agreement: &v1.ProofRecord_Agreement{
					Contract: spec.Effective.Contract,
					Version:  spec.Effective.Version,
					Plan:     spec.Effective.Plan,
				},
				Requirement: "R1",
				Phase:       phase,
				Conclusion:  row.Requirements[0].Item.Conclusion,
				Argv:        argv,
			},
		},
	}
	project := &enginehost.ProjectRecipes{
		Hosts:   hostexec.Map{testHost: releaseHost{Local: hostexec.NewLocal(), dispatcher: build.dispatcher}},
		Pin:     req.Pin,
		Stage:   key,
		Claims:  req.Claims,
		Arrived: row.Created,
		Limit:   60,
	}
	side := newReplaySide(t)
	discovery := dispatchDiscovery(t, side, build, c, &CutoverObservation{}, req, "claims")
	req.Manifest, req.Recheck, req.AttemptID, req.Artifacts = discovery.Manifest, req.Expected, key.Key()+"-"+ob, releaseArtifacts(
		t,
	)
	auth.Access.Stage = key
	placement := &releasePlacement{
		project:   project,
		st:        st,
		dir:       filepath.Dir(path),
		at:        row.Created,
		manifest:  req.Manifest,
		requested: make(chan struct{}),
		measured:  make(chan *v1.ProofRecord_Observation),
		attempt:   req.AttemptID,
		outputs:   req.Artifacts,
	}
	runs := enginehost.NewProofCoordinator(st, nil, nil, placement, placement)
	runs.Services.Executor = placement
	driver := enginehost.ProofStageDriver{StageService: placement, Runs: runs}
	claim := ""
	if spec.Requirement != "" {
		claim = row.Requirements[0].Item.Conclusion
	}
	// Run the real daemon capture only when selection and ownership reach Launch.
	drive, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		defer close(done)
		done <- driver.RunBinding(drive, auth, spec, binding, req.Pin, claim, []string{ob}, nil)
	}()
	defer func() { cancel(); <-done }()
	select {
	case err := <-done:
		t.Fatalf("stage ended before capture: %v", err)
	case <-placement.requested:
	}
	result, _ := captureBatch(t, build, side, c, req)
	obs := result.Observation
	if !proto.Equal(result.Manifest, req.Manifest) || len(obs.GetMembers()) != 1 || obs.Members[0].Name != id ||
		obs.GetAttemptId() != req.AttemptID ||
		obs.ExitCode == nil ||
		(obs.GetExitCode() == 0) != pass {
		t.Fatalf("interaction %v", obs)
	}
	if obs.GetExitCode() != 0 && obs.GetExitCode() != 1 {
		t.Fatal(obs)
	}
	if c.Input.Variant != "" && ob == "accepted-claim" {
		var output strings.Builder
		for _, file := range obs.Outputs {
			if file.Kind == "stdout" || file.Kind == "stderr" {
				output.Write(traceFile(t, filepath.Join(req.Artifacts, file.Name)))
			}
		}
		t.Logf(
			"isolated %s run=%s exit=%d output=%s",
			c.Input.Source,
			req.AttemptID,
			obs.GetExitCode(),
			output.String(),
		)
		diagnostic := map[string]string{"merge-compile": "not enough arguments in call to m.clearHolder", "merge-lint": "gocyclo"}[c.Input.Variant]
		if !pass && !strings.Contains(output.String(), diagnostic) {
			t.Fatalf("missing %s", diagnostic)
		}
	}
	placement.measured <- obs
	traceCheck(t, <-done)
	stored, err := st.Capture(ctx, req.AttemptID)
	traceCheck(t, err)
	evidence, err := st.EvidenceRun(ctx, placement.run)
	traceCheck(t, err)
	if evidence.Capture != stored.ID || stored.Commit != c.Candidate || evidence.Revision != stored.Commit ||
		evidence.LogHash != stored.LogHash ||
		evidence.Epic != c.ID ||
		stored.LogHash == "" {
		t.Fatal("unlinked capture", stored, evidence)
	}
	log := traceFile(t, filepath.Join(filepath.Dir(path), "evidence", "blobs", stored.LogHash+".log"))
	if traceHash(log) != stored.LogHash || !bytes.HasPrefix(log, []byte("{")) {
		t.Fatal("lost run report")
	}
	var saved v1.ProofRecord_Observation
	report, _, _ := bytes.Cut(log, []byte("\n"))
	traceCheck(t, protojson.Unmarshal(report, &saved))
	if !proto.Equal(obs, &saved) {
		t.Fatal("changed retained observation")
	}
	t.Logf(
		"stored evidence run=%s capture=%s report=%s inner exit=%d",
		evidence.ID,
		stored.ID,
		stored.LogHash,
		saved.GetExitCode(),
	)
	progress, err := st.InspectDelivery(ctx, auth, key.Activation)
	traceCheck(t, err)
	for _, p := range progress {
		if p.Key == key && p.Obligation == ob && p.VerdictID != "" &&
			p.Verdicts.GetReceiver().GetScope().GetCandidate() == c.Candidate &&
			(p.Verdicts.GetAssertion().GetOutcome() == traceOK) == pass {
			t.Logf(
				"R1 stage=%s receiver=%s revision=%s vector=%s obligation=%s run=%s exit=%d verdict=%s %s",
				key.Stage,
				c.ID,
				c.Candidate,
				spec.InputDigest,
				ob,
				req.AttemptID,
				obs.GetExitCode(),
				p.VerdictID,
				p.Verdicts.Assertion.Outcome,
			)
			return
		}
	}
	t.Fatal("missing verdict", progress)
}
func releaseArtifacts(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "outputs")
	traceCheck(t, os.Mkdir(dir, 0700))
	return dir
}

// releasePlacement connects the independently captured dispatcher report to
// the coordinator. Both the selected manifest and the receiver must match.
type releasePlacement struct {
	proof.UnavailableStages
	project      *enginehost.ProjectRecipes
	st           *store.Store
	dir, outputs string
	at           time.Time
	manifest     *v1.ProofRecord_Manifest
	report       *v1.ProofRecord_Observation
	attempt      string
	run          string
	requested    chan struct{}
	measured     chan *v1.ProofRecord_Observation
}

func (p *releasePlacement) DiscoverStage(
	ctx context.Context,
	a proof.RunAuthority,
	k proof.StageKey,
	in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	return p.project.DiscoverStage(ctx, a, k, in)
}

func (p *releasePlacement) Resolve(
	ctx context.Context,
	a proof.RunAuthority,
	in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	return p.project.Resolve(ctx, a, in)
}
func (p *releasePlacement) Decide(_ context.Context, j proof.Judgment) (*proof.Record, error) {
	r := j.Request.GetRequest()
	answer := proto.CloneOf(j.Request)
	answer.Id += "/decision"
	answer.State = traceOK
	answer.Reason = "Measure the configured command at the selected revision"
	decision := &v1.ProofRecord_Decision{RequestRecordId: j.Request.Id}
	answer.Payload = &v1.ProofRecord_Decision_{Decision: decision}
	switch {
	case r.GetSelection() != nil:
		decision.Operation = &v1.ProofRecord_Decision_Selection{
			Selection: &v1.ProofRecord_SelectionDecision{
				Dispositions: []*v1.ProofRecord_Disposition{
					{ObligationId: r.GetSelection().ObligationIds[0], Action: "run", Reason: answer.Reason},
				},
			},
		}
	case r.GetApplicability() != nil:
		app := r.GetApplicability()
		decision.Operation = &v1.ProofRecord_Decision_Applicability{
			Applicability: &v1.ProofRecord_ApplicabilityDecision{
				Receiver:      r.Receiver,
				ObservationId: app.ObservationId,
				Applicable:    traceOK,
				Coverage:      app.Required,
			},
		}
	case r.GetReview() != nil:
		rev := r.GetReview()
		execution := &v1.ProofRecord_Verdict{
			Outcome:        traceOK,
			Reason:         "Dispatcher returned a verified command report",
			ObservationIds: rev.ObservationIds,
			ExpectationIds: rev.ExpectationIds,
			Members:        []string{"accepted-claim"},
		}
		assertion := proto.CloneOf(execution)
		assertion.Reason = "The configured command passed at the measured inputs"
		if p.report.GetExitCode() != 0 {
			assertion.Outcome = v1.ProofRecord_OUTCOME_FAILED
			assertion.Reason = "The configured command failed at the measured inputs"
		}
		decision.Operation = &v1.ProofRecord_Decision_Review{
			Review: &v1.ProofRecord_Verdicts{Receiver: r.Receiver, Execution: execution, Assertion: assertion},
		}
	default:
		return nil, proof.ErrUnavailable
	}
	return answer, nil
}

func (p *releasePlacement) Launch(
	ctx context.Context,
	a proof.RunAuthority,
	w proof.RunWork,
) (*v1.ProofRecord_Attempt, error) {
	c := w.Source.Inputs.Receiver
	if !proto.Equal(w.Source.Inputs.Actual, p.manifest) {
		return nil, fmt.Errorf(
			"selected %s executed %s: %w",
			w.Source.Inputs.Actual.Digest,
			p.manifest.Digest,
			proof.ErrStale,
		)
	}
	if a.Access.Stage.Key()+"-"+c.Obligation != p.attempt {
		return nil, proof.ErrStale
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case p.requested <- struct{}{}:
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case p.report = <-p.measured:
	}
	if p.report.AttemptId != p.attempt || p.report.ManifestId != p.manifest.Digest {
		return nil, proof.ErrStale
	}
	row := store.Capture{
		ID:         p.report.AttemptId,
		Epic:       c.Scope.Change,
		Repository: c.Scope.Repository,
		Commit:     c.Scope.Candidate,
		Host:       testHost,
		Runner:     "local",
		Argv:       p.manifest.Argv,
		Limit:      60,
		Created:    p.at,
		Started:    p.at,
		Holder:     "replay",
		Grant:      "admitted",
	}
	p.run = w.WardenRequest
	run := store.EvidenceRun{ID: w.WardenRequest, Item: c.Requirement, Phase: c.Phase}
	if err := p.st.BindProofPlacement(ctx, w.Fence, nil, []byte(row.ID), row, run); err != nil {
		return nil, err
	}
	return &v1.ProofRecord_Attempt{
		AttemptId:  row.ID,
		Generation: w.Generation,
		ManifestId: w.Source.Execution.ManifestId,
		Run:        run.ID,
		Capture:    row.ID,
		Host:       row.Host,
		Consumers:  w.Source.Execution.Consumers,
	}, nil
}

// Clean has nothing to remove: Observe writes the retained blobs from the dispatcher report and keeps no holder or
// checkout of its own.
func (p *releasePlacement) Clean(context.Context, proof.RunAuthority, proof.RunWork) error {
	return nil
}

func (p *releasePlacement) Observe(
	ctx context.Context,
	_ proof.RunAuthority,
	w proof.RunWork,
	retain func(*proof.Record) error,
) (*v1.ProofRecord_Executed, error) {
	a := w.Attempt
	dir := filepath.Join(p.dir, "evidence", "blobs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	data, err := protojson.Marshal(p.report)
	if err != nil {
		return nil, err
	}
	for _, file := range p.report.Outputs {
		raw, e := os.ReadFile(filepath.Join(p.outputs, file.Name))
		if e != nil {
			return nil, e
		}
		if traceHash(raw) != file.Sha256 || file.Run != a.AttemptId {
			return nil, proof.ErrIntegrity
		}
		data = append(data, '\n')
		data = append(data, raw...)
	}
	digest, size := traceHash(data), int64(len(data))
	if err := os.WriteFile(filepath.Join(dir, digest+".log"), data, 0600); err != nil {
		return nil, err
	}
	if err := p.st.KeepProofCapture(
		ctx,
		w.Fence,
		[]byte(a.Capture),
		a.Capture,
		w.WardenRequest,
		store.EvidenceCapture{LogHash: digest, LogBytes: size, At: p.at},
	); err != nil {
		return nil, err
	}
	out := &v1.ProofRecord_Output{Run: a.Run, Kind: "log", Sha256: digest, Size: &size, Integrity: traceOK}
	obs := &v1.ProofRecord_Observation{
		AttemptId:  a.AttemptId,
		ManifestId: a.ManifestId,
		Integrity:  traceOK,
		ExitCode:   new(int32),
		Coverage:   &v1.ProofRecord_Coverage{Kind: "reported", Basis: a.AttemptId, Members: []string{"accepted-claim"}},
		Members: []*v1.ProofRecord_Member{
			{
				Name:    "accepted-claim",
				Witness: "accepted-claim",
				State:   traceOK,
				Reason:  "Captured command report",
				Outputs: []*v1.ProofRecord_Output{out},
			},
		},
		Outputs: []*v1.ProofRecord_Output{out},
	}
	raw, err := proto.Marshal(obs)
	if err != nil {
		return nil, err
	}
	obs.Digest = traceHash(raw)
	record := &proof.Record{
		Version:   proof.Version,
		Id:        a.AttemptId + "/comparison",
		RequestId: w.Source.RequestID,
		Scope:     w.Source.Inputs.Receiver.Scope,
		State:     traceOK,
		Reason:    "Measured candidate command",
		Payload:   &v1.ProofRecord_Observation_{Observation: obs},
	}
	if err := retain(record); err != nil {
		return nil, err
	}
	return &v1.ProofRecord_Executed{Attempt: a, ObservationIds: []string{record.Id}}, nil
}
