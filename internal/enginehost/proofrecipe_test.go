package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleettransport"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

func reducedProject(t *testing.T) (ProjectRecipes, proof.InputRequest) {
	t.Helper()
	ctx := t.Context()
	h := hostexec.NewLocal()
	hosts := hostexec.Map{"origin": h}
	repo := stepGitTestRepo(t)
	catalog, err := os.ReadFile("../../" + proof.DeclarationPath)
	if err != nil {
		t.Fatal(err)
	}
	tools := t.TempDir()
	binary := filepath.Join(tools, "recipe")
	t.Setenv("GOFLAGS", "")
	t.Setenv("RECIPE_LOG", filepath.Join(tools, "calls"))
	wrapper := filepath.Join(tools, "go")
	if err := os.WriteFile(wrapper, []byte(`#!/bin/sh
if [ "$1" != run ] || [ "$2" != ./scripts/proofproject ]; then
  PATH="$RECIPE_PATH" exec go "$@"
fi
shift 2
test "$PROJECT_RECIPE_ENV" = reviewed || { echo "missing reviewed environment" >&2; exit 1; }
echo called >> "$RECIPE_LOG"
exec "$(dirname "$0")/recipe" "$@"
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RECIPE_PATH", os.Getenv("PATH"))
	t.Setenv("PATH", tools+":"+os.Getenv("PATH"))
	base := stepGitTestCommit(
		t,
		repo,
		map[string]string{
			proof.DeclarationPath: string(catalog),
			projectFileRel:        commandEnvProjectWith(`["/usr/bin/env", "PROJECT_RECIPE_ENV=reviewed"]`),
			"justfile":            "reap-test-tmux:\n    test ! -e stale-socket\nreap-test-holders:\n    test ! -e stale-holder\n",
			"go.mod":              "module github.com/joshsymonds/orrery\n\ngo 1.25\n",
		},
	)
	stepGitTestWrite(t, repo, "scripts/test-deadline.sh", "#!/bin/sh\nexec \"$@\"\n")
	if err = os.Chmod(filepath.Join(repo, "scripts/test-deadline.sh"), 0755); err != nil {
		t.Fatal(err)
	}
	candidate := stepGitTestCommit(
		t,
		repo,
		map[string]string{
			"scripts/test-deadline.sh": "#!/bin/sh\nexec \"$@\"\n",
			"small/a_test.go":          "package small\nimport \"testing\"\nfunc TestPresent(t *testing.T){}\n",
			projectFileRel:             commandEnvProjectWith(`["/usr/bin/env", "PROJECT_RECIPE_ENV=candidate"]`),
		},
	)
	pin, err := proof.Resolve(
		ctx,
		proofReader{hosts},
		proof.ResolveRequest{Host: "origin", Repository: repo, Base: base, Authority: "review"},
	)
	if err != nil {
		t.Fatal(err)
	}
	reviewed, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}

	if _, err = h.Command(
		ctx,
		hostexec.CommandCall{Dir: reviewed, Argv: []string{"go", "build", "-o", binary, "./scripts/proofproject"}},
	); err != nil {
		t.Fatal(err)
	}

	project := ProjectRecipes{
		Hosts:   hosts,
		Pin:     *pin,
		Limit:   60,
		Arrived: commandTestTime(),
		Expected: []proof.RecipeExpected{
			{
				Member:     "selected-race",
				Obligation: "selected-race",
				Witness:    "selected-race",
				Tests:      []string{"TestAbsent"},
			},
		},
	}
	scope := &v1.ProofRecord_Scope{Repository: repo, Change: "change", Candidate: candidate, Base: base}
	recipe := pin.Effective.Recipes[1]
	req := proof.InputRequest{
		Receiver: &v1.ProofRecord_Consumer{Scope: scope, Slot: new(uint32)},
		Requested: &v1.ProofRecord_Manifest{
			DeclarationSha256: pin.SHA256,
			Recipe:            recipe.ID,
			Argv:              recipe.Argv,
			Directory:         recipe.Directory,
			Coverage:          &v1.ProofRecord_Coverage{Basis: base, Kind: "check-changed"},
		},
	}
	return project, req
}

func TestProofRecipeBridge(t *testing.T) {
	ctx := t.Context()
	project, req := reducedProject(t)
	scope := req.Receiver.Scope
	repo, base, candidate := scope.Repository, scope.Base, scope.Candidate
	h := hostexec.NewLocal()
	auth := proof.RunAuthority{
		Isolation: repo,
		Access: proof.Access{
			Principal:  proof.Principal{Kind: "session", ID: "reader"},
			Authorizer: &physicalFixture{},
		},
	}
	resolved, err := project.Resolve(ctx, auth, req)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Requested.Digest == "" || req.Requested.Digest != "" {
		t.Fatal("unsigned or mutated request")
	}
	req.Requested.Digest = "wrong"
	if _, err = project.Resolve(ctx, auth, req); !errors.Is(err, proof.ErrIntegrity) {
		t.Fatalf("accepted bad request digest: %v", err)
	}
	req.Requested.Digest = ""
	t.Log("candidate", candidate, "manifest", resolved.Actual.Digest, "gaps", resolved.Unknowns)
	scope.Base = candidate
	req.Requested.Coverage.Basis = candidate
	changed, err := project.Resolve(ctx, auth, req)
	if err != nil || changed.Actual.Digest == resolved.Actual.Digest ||
		!slices.Contains(changed.Actual.Coverage.Members, "selected-race") {
		t.Fatalf("changed basis or required test lost: %v", err)
	}
	scope.Base = base
	req.Requested.Coverage.Basis = base
	work := proof.RunWork{
		Fence:         proof.Fence{WorkID: "job", Generation: 1},
		WardenRequest: "run",
		Source: proof.MemberSet{
			Inputs:    resolved,
			Execution: &v1.ProofRecord_Execution{Members: []string{"selected-race", "selected-sockets"}},
		},
	}
	spec, err := project.Check(ctx, auth, work)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "candidate")
	if err = addStepWorktree(ctx, h, repo, root, candidate); err != nil {
		t.Fatal(err)
	}
	runReducedRecipe(t, spec, root, h)
	t.Setenv("GOFLAGS", "-trimpath")
	verifyRuntimeDrift(t, spec, root, h)
	if _, err = project.Check(ctx, auth, work); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("runtime drift: %v", err)
	}
}

func runReducedRecipe(t *testing.T, spec ProofCheck, root string, h hostexec.Host) {
	t.Helper()
	ctx := t.Context()
	x := spec.exchange
	dir := t.TempDir()
	prefix, err := x.prepare(ctx, h, root, dir)
	if err != nil {
		t.Fatal(err)
	}
	run := hostexec.CommandCall{Dir: root, Argv: slices.Concat(prefix, x.recipe.Argv)}
	if _, err = h.Command(ctx, run); err != nil {
		t.Fatal(err)
	}
	check := physicalCheck{
		spec:        spec,
		exchangeDir: dir,
		capture:     evidenceCapture{host: h, blobs: evidenceBlobs{dir: t.TempDir()}},
		saved:       ProofPlacement{Current: &v1.ProofRecord_Attempt{Run: "occurrence"}},
	}
	obs := &v1.ProofRecord_Observation{AttemptId: x.req.AttemptID, Coverage: &v1.ProofRecord_Coverage{}}
	if err = check.projectObservation(ctx, obs); err != nil {
		t.Fatal(err)
	}
	if obs.Integrity != proofMixed ||
		!slices.ContainsFunc(
			obs.Members,
			func(m *v1.ProofRecord_Member) bool { return m.Name == "selected-race" && m.State == proofMissing },
		) ||
		len(obs.Members) != 2 || len(check.kept.Artifacts) < 2 || obs.Outputs[1].Kind != proofArtifactKind ||
		obs.Outputs[0].Run != "occurrence" {
		t.Fatalf("incomplete observation %v", obs)
	}
	t.Log("missing required name, mixed batch", obs.Coverage, "retained", len(check.kept.Artifacts))
	digest := x.req.Manifest.Digest
	x.req.Manifest.Digest = "wrong"
	if err = check.projectObservation(ctx, obs); !errors.Is(err, proof.ErrIntegrity) {
		t.Fatalf("wrong digest: %v", err)
	}
	x.req.Manifest.Digest = digest
	if err = os.WriteFile(filepath.Join(x.req.Artifacts, obs.Outputs[1].Name), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = check.projectObservation(ctx, obs); !errors.Is(err, proof.ErrIntegrity) {
		t.Fatalf("artifact tamper: %v", err)
	}
}

func verifyRuntimeDrift(t *testing.T, spec ProofCheck, root string, host hostexec.Host) {
	t.Helper()
	ctx := t.Context()
	exchange := spec.exchange
	prefix, err := exchange.prepare(ctx, host, root, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, err = host.Command(ctx, hostexec.CommandCall{Dir: root, Argv: slices.Concat(prefix, exchange.recipe.Argv)})
	var command *hostexec.CommandError
	if !errors.As(err, &command) || !strings.Contains(string(command.Stderr), proof.ErrStale.Error()) {
		t.Fatalf("execution accepted drift or failed for another reason: %v", err)
	}
}

func TestReaderSelectionConflict(t *testing.T) {
	item := proof.RecipeExpected{Member: "reader", Obligation: "reader", Witness: "reader"}
	ex := projectExchange{req: proof.RecipeRequest{Expected: []proof.RecipeExpected{item}}}
	negative := &v1.ProofRecord_Input{
		Name:       item.Member,
		State:      v1.ProofRecord_OUTCOME_NOT_APPLICABLE,
		Provenance: "no changed reader",
	}
	m := &v1.ProofRecord_Manifest{
		Coverage:       &v1.ProofRecord_Coverage{},
		SelectionBases: []*v1.ProofRecord_Input{negative},
	}
	result := proof.RecipeResult{Manifest: m}
	if err := ex.verifySelection(result); err != nil {
		t.Fatal(err)
	}
	m.Coverage.Members = []string{item.Member}
	result.Expected = []proof.RecipeExpected{item}
	if err := ex.verifySelection(result); !errors.Is(err, proof.ErrIntegrity) {
		t.Fatalf("selected and excluded: %v", err)
	}
	result.Expected = nil
	m.Coverage.Members = nil
	m.SelectionBases = append(m.SelectionBases, negative)
	if err := ex.verifySelection(result); !errors.Is(err, proof.ErrIntegrity) {
		t.Fatalf("duplicate exclusion: %v", err)
	}
	m.SelectionBases = m.SelectionBases[:1]
	ex.req.Expected[0].Tests = []string{"TestRequired"}
	if err := ex.verifySelection(result); !errors.Is(err, proof.ErrIntegrity) {
		t.Fatalf("named test excluded: %v", err)
	}
}

func TestProofInteractionSources(t *testing.T) {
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
	for _, recipe := range project.Pin.Effective.Recipes {
		if recipe.ID == "claims" {
			req.Requested.Recipe = recipe.ID
			req.Requested.Argv = recipe.Argv
			req.Requested.Directory = recipe.Directory
			req.Requested.Coverage.Kind = "claim"
		}
	}
	project.Claims = []proof.RecipeClaim{{
		Agreement: &v1.ProofRecord_Agreement{Contract: "agreement", Version: 1, Plan: 1},
		Phase:     "claim", Requirement: "interaction", Witnesses: []string{"matched"},
		Argv: []string{"/bin/sh", "-ec", `test "$(cat "$ORRERY_DELIVERY_1/value")" = "$(cat expected)"; echo matched`},
	}}
	peer := stepGitTestRepo(t)
	broken := stepGitTestCommit(t, peer, map[string]string{"value": "broken"})
	fixed := stepGitTestCommit(t, peer, map[string]string{"value": "fixed"})
	scope.Candidate = stepGitTestCommit(t, scope.Repository, map[string]string{"expected": "fixed"})
	stage := proof.ActivationSpec{
		Actor:             "owner",
		Authority:         "review",
		Node:              "fulfillment",
		Host:              project.Pin.Host,
		Change:            scope.Change,
		Repository:        scope.Repository,
		Candidate:         scope.Candidate,
		DeclarationDigest: project.Pin.SHA256,
		Delivery: []proof.DeliveryMember{
			{Change: scope.Change, Repository: scope.Repository, Candidate: scope.Candidate},
			{Change: "peer", Repository: peer, Candidate: broken},
		},
	}
	activate := func() {
		activation, err := proof.FreezeActivation(stage)
		if err != nil {
			t.Fatal(err)
		}
		project.Stage = proof.StageKey{Activation: activation, Stage: "fulfillment"}
	}
	activate()
	old, err := project.DiscoverStage(ctx, auth, project.Stage, req)
	if err != nil {
		t.Fatal(err)
	}
	runInteraction(t, &project, auth, old, v1.ProofRecord_OUTCOME_FAILED)
	t.Log("measured peer consumption at", broken, "failed interaction despite corrected checkout HEAD")
	stage.Delivery[1].Candidate = fixed
	activate()
	if _, err = project.Materialize(ctx, auth, project.Stage, "claims", old); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("changed peer accepted: %v", err)
	}
	current, err := project.Resolve(ctx, auth, req)
	if err != nil {
		t.Fatal(err)
	}
	runInteraction(t, &project, auth, current, v1.ProofRecord_OUTCOME_SUCCEEDED)
	t.Log("changed peer rejected for old result, corrected interaction passed at", fixed)
	project.Claims[0].Argv = []string{"/bin/sh", "-ec", "echo matched"}
	unread, err := project.Resolve(ctx, auth, req)
	if err != nil {
		t.Fatal(err)
	}
	runInteraction(t, &project, auth, unread, v1.ProofRecord_OUTCOME_UNAVAILABLE)
	t.Log("rejected a matching witness from a command that never read the peer")
	stage.Delivery[1].Repository = t.TempDir()
	stage.Delivery[1].Inputs = current.Actual.Digest
	activate()
	if _, err = project.Resolve(ctx, auth, req); err == nil {
		t.Fatal("missing source accepted with claimed digest")
	}
	t.Log("missing source rejected despite claimed digest")
	stage.Delivery[1].Repository = scope.Repository
	stage.Delivery[1].Base = scope.Candidate
	stage.Delivery[1].Candidate = stepGitTestCommit(t, scope.Repository, map[string]string{"expected": "spoof"})
	activate()
	if _, err = project.Resolve(ctx, auth, req); err == nil {
		t.Fatal("substituted source accepted")
	}
	t.Log("substituted same-repository source rejected")
}

func runInteraction(
	t *testing.T,
	project *ProjectRecipes,
	auth proof.RunAuthority,
	in proof.ResolvedInputs,
	want v1.ProofRecord_Outcome,
) {
	t.Helper()
	ctx := t.Context()
	work := proof.RunWork{
		Fence:         proof.Fence{WorkID: "interaction", Generation: 1},
		WardenRequest: "run",
		Source: proof.MemberSet{
			Inputs:    in,
			Execution: &v1.ProofRecord_Execution{Members: []string{"accepted-claim"}},
		},
	}
	spec, err := project.Check(ctx, auth, work)
	if err != nil {
		t.Fatal(err)
	}
	x := spec.exchange
	h := hostexec.NewLocal()
	root := filepath.Join(t.TempDir(), "candidate")
	if err = addStepWorktree(ctx, h, project.Pin.Repository, root, x.req.Candidate); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	prefix, err := x.prepare(ctx, h, root, dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.Command(ctx, hostexec.CommandCall{Dir: root, Argv: slices.Concat(prefix, x.recipe.Argv)})
	if want == v1.ProofRecord_OUTCOME_UNAVAILABLE {
		if err == nil || !strings.Contains(err.Error(), "no measured read") {
			t.Fatalf("expected unread peer rejection: %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	check := physicalCheck{
		spec:        spec,
		exchangeDir: dir,
		capture:     evidenceCapture{host: h, blobs: evidenceBlobs{dir: t.TempDir()}},
		saved:       ProofPlacement{Current: &v1.ProofRecord_Attempt{Run: "interaction"}},
	}
	obs := &v1.ProofRecord_Observation{AttemptId: x.req.AttemptID, Coverage: &v1.ProofRecord_Coverage{}}
	if err = check.projectObservation(ctx, obs); err != nil || len(obs.Members) != 1 || obs.Members[0].State != want {
		t.Fatalf("interaction %v: %v", obs, err)
	}
}

func TestInventoryDiscovery(t *testing.T) {
	project, req := reducedProject(t)
	auth := proof.RunAuthority{
		Isolation: req.Receiver.Scope.Repository,
		Access: proof.Access{
			Principal:  proof.Principal{Kind: "session", ID: "reader"},
			Authorizer: &physicalFixture{},
		},
	}
	calls := func() int {
		data, err := os.ReadFile(os.Getenv("RECIPE_LOG"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(data), "called")
	}
	project.inventory = make(discoveryResults)
	resolve := func() *v1.ProofRecord_Manifest {
		result, err := project.Resolve(t.Context(), auth, req)
		if err != nil || !proto.Equal(result.Receiver, req.Receiver) {
			t.Fatal(result, err)
		}
		return result.Actual
	}
	first := resolve()
	first.Digest = "tampered"
	req.Receiver.ConsumerId += "second"
	if resolve().Digest == first.Digest || calls() != 1 {
		t.Fatalf("shared mutable result or repeated discovery: %d", calls())
	}
	req.Receiver.Scope.Base = req.Receiver.Scope.Candidate
	req.Requested.Coverage.Basis = req.Receiver.Scope.Base
	resolve()
	project.inventory = make(discoveryResults)
	resolve()
	if calls() != 3 {
		t.Fatalf("stale discovery across base or snapshot: %d", calls())
	}
}

func TestReviewedRecipeUsesHostEnvironment(t *testing.T) {
	fixture, req := reducedProject(t)
	project := ProjectRecipes{Hosts: fixture.Hosts, Pin: fixture.Pin}
	_, err := project.exchange(req)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "reviewed"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "request"), []byte("request"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROOF_TEST_HOST", "inherited")
	prefix := recipePrefix(dir)
	argv := slices.Concat(prefix, []string{"/bin/sh", "-ec", `printf '%s ' "$PROOF_TEST_HOST"; cat`})
	if _, err := hostexec.NewLocal().Command(t.Context(), hostexec.CommandCall{Dir: dir, Argv: argv}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "result")); err != nil || string(got) != "inherited request" {
		t.Fatalf("reporter output %q: %v", got, err)
	}
}

// reviewedReturnCase is the returned outputs and files one refusal case edits before its check is built.
type reviewedReturnCase struct {
	outputs []fleettransport.ReviewedOutput
	files   map[string][]byte
}

// reviewedAttempt is the attempt a managed reviewed exchange's result reports.
const reviewedAttempt = "attempt-1"

// reviewedMember is the approved member's exact bytes in a managed return.
func reviewedMember() []byte { return []byte("member bytes") }

// reviewedReturnFixture is one managed reviewed return: the approved outputs, the returned files keyed by approved path, and the
// result bytes. mutate edits the report before it is encoded, so a test can change what the result claims.
func reviewedReturnFixture(
	t *testing.T,
	phase string,
	mutate func(*proof.RecipeResult),
) ([]byte, []fleettransport.ReviewedOutput, map[string][]byte) {
	t.Helper()
	size := int64(len(reviewedMember()))
	result := proof.RecipeResult{
		Version:           proof.Version,
		DeclarationSHA256: "decl",
		Phase:             phase,
		Manifest:          reviewedManifest(phase),
		Observation: &v1.ProofRecord_Observation{
			AttemptId:  reviewedAttempt,
			ManifestId: "manifest-1",
			Integrity:  proofIntact,
			Coverage:   &v1.ProofRecord_Coverage{Kind: phase, Basis: "base-1"},
			Outputs: []*v1.ProofRecord_Output{
				{
					Run:       reviewedAttempt,
					Name:      "out.xml",
					Sha256:    digestHex(reviewedMember()),
					Size:      &size,
					Integrity: proofIntact,
				},
			},
		},
	}
	if mutate != nil {
		mutate(&result)
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	outputs := []fleettransport.ReviewedOutput{
		{
			Path:     "out/result.json",
			Required: true,
			Delivery: wire.Delivery_DELIVERY_RETURN,
			Private:  "result.json",
			MaxBytes: 1 << 20,
		},
		{Path: "out/out.xml", Delivery: wire.Delivery_DELIVERY_RETURN, Private: "members/out.xml", MaxBytes: 1 << 20},
	}
	files := map[string][]byte{"out/result.json": data, "out/out.xml": reviewedMember()}
	return data, outputs, files
}

func reviewedManifest(phase string) *v1.ProofRecord_Manifest {
	return &v1.ProofRecord_Manifest{
		Digest:   "manifest-1",
		Coverage: &v1.ProofRecord_Coverage{Kind: phase, Basis: "base-1"},
	}
}

func digestHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// reviewedCheck is a physical check whose reviewed exchange was reopened through ReviewedPorts.Open with outputs. Its
// exchange directory is a path that does not exist, so any read of local exchange files fails.
func reviewedCheck(
	t *testing.T,
	phase string,
	outputs []fleettransport.ReviewedOutput,
	files map[string][]byte,
) *physicalCheck {
	t.Helper()
	sel := ReviewedSelector{
		Identity: ReviewedIdentity{
			Work: "work-1", Generation: 1, Request: "request-1", Capture: "capture-1", Manifest: "manifest-1",
			Selection: "selection-1", Arrival: "arrival-1", Reviewed: "reviewed-1", Environment: "environment-1",
		},
		Launch: ReviewedLaunch{Candidate: "candidate-1", Argv: []string{"recipe"}, Launch: "launch-1"},
	}
	ports := ReviewedPorts{
		Reopen: func(_ context.Context, s ReviewedSelector) (ReviewedReservation, error) {
			return ReviewedReservation{Selector: s, Source: s.Identity.Reviewed, Outputs: outputs}, nil
		},
		Compare:       func(context.Context, ReviewedSelector, ReviewedPlacement) error { return nil },
		Checkpoint:    func(context.Context, ReviewedGrant) error { return nil },
		VerifyReclaim: func(context.Context, ReviewedSelector, ReviewedPlacement) error { return nil },
		Bind: func(_ context.Context, c ReviewedCommit) error {
			_, err := reviewedBinding(c.Selector, c.Imported)
			return err
		},
		Consume: func(context.Context, ReviewedCommit) error { return nil },
	}
	opened, err := ports.Open(t.Context(), sel)
	if err != nil {
		t.Fatalf("reopen reviewed selector: %v", err)
	}
	exchange := &projectExchange{req: proof.RecipeRequest{
		Version:           proof.Version,
		DeclarationSHA256: "decl",
		AttemptID:         reviewedAttempt,
		Phase:             phase,
		Base:              "base-1",
		Manifest:          reviewedManifest(phase),
		Artifacts:         "/nonexistent-artifacts",
	}}
	return &physicalCheck{
		spec:        ProofCheck{exchange: exchange, reviewed: &opened},
		saved:       ProofPlacement{Current: &v1.ProofRecord_Attempt{Run: "run-1"}},
		work:        proof.RunWork{Source: proof.MemberSet{Execution: &v1.ProofRecord_Execution{}}},
		result:      gateResult{fleetFiles: files},
		capture:     evidenceCapture{blobs: evidenceBlobs{dir: t.TempDir()}, host: hostexec.NewLocal()},
		exchangeDir: "/nonexistent-exchange",
	}
}

func reviewedObservation() *v1.ProofRecord_Observation {
	return &v1.ProofRecord_Observation{
		AttemptId:  reviewedAttempt,
		ManifestId: "manifest-1",
		Coverage:   &v1.ProofRecord_Coverage{},
	}
}

// keptByPath maps each kept artifact's path to its hash and state.
func keptByPath(check *physicalCheck) map[string]string {
	kept := make(map[string]string)
	for _, artifact := range check.kept.Artifacts {
		kept[artifact.Path] = artifact.Hash + "/" + artifact.State
	}
	return kept
}

// TestManagedProjectObservation exercises projectObservation on a managed reviewed return. A managed return's bytes come
// only from its returned files, so a missing or corrupt exchange directory on the host cannot change the outcome.
func TestManagedProjectObservation(t *testing.T) {
	t.Run("returned-files-keep-result-and-member", func(t *testing.T) {
		_, outputs, files := reviewedReturnFixture(t, "green", nil)
		check := reviewedCheck(t, "green", outputs, files)
		obs := reviewedObservation()
		if err := check.projectObservation(t.Context(), obs); err != nil {
			t.Fatalf("managed observation: %v", err)
		}
		got := keptByPath(check)
		if got["result"] != digestHex(files["out/result.json"])+"/"+artifactKept ||
			got["out.xml"] != digestHex(reviewedMember())+"/"+artifactKept || len(got) != 2 {
			t.Fatalf("kept artifacts = %v", got)
		}
		if len(obs.Outputs) != 2 {
			t.Fatalf("observation outputs = %d, want the member and the result", len(obs.Outputs))
		}
	})

	t.Run("corrupt-exchange-files-are-never-read", func(t *testing.T) {
		exchangeDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(exchangeDir, "result"), []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, outputs, files := reviewedReturnFixture(t, "green", nil)
		check := reviewedCheck(t, "green", outputs, files)
		check.exchangeDir = exchangeDir
		if err := check.projectObservation(t.Context(), reviewedObservation()); err != nil {
			t.Fatalf("managed observation read the local exchange: %v", err)
		}
	})

	t.Run("negative-outcome-is-kept", func(t *testing.T) {
		mutate := func(result *proof.RecipeResult) {
			exit := int32(1)
			result.Observation.ExitCode = &exit
			result.Observation.Integrity = v1.ProofRecord_OUTCOME_FAILED
			result.Observation.Members = []*v1.ProofRecord_Member{{
				Name: "pkg", State: v1.ProofRecord_OUTCOME_FAILED, Reason: "boom",
			}}
			result.Observation.Coverage.Gaps = []string{"pkg: boom"}
			result.Observation.Outputs = nil
		}
		_, outputs, files := reviewedReturnFixture(t, "red", mutate)
		check := reviewedCheck(t, "red", outputs, files)
		check.spec.exchange.req.Claims = []proof.RecipeClaim{{Task: "task-1"}}
		obs := reviewedObservation()
		if err := check.projectObservation(t.Context(), obs); err != nil {
			t.Fatalf("negative outcome: %v", err)
		}
		if len(obs.Coverage.Gaps) != 0 || keptByPath(check)["result"] == "" {
			t.Fatalf("negative outcome: gaps=%v kept=%v", obs.Coverage.Gaps, keptByPath(check))
		}
	})

	t.Run("large-validated-return-kept-streamed", func(t *testing.T) {
		// A managed return whose member and result exceed the evidence cap is kept in full, as a local exchange is, when its
		// size and digest match the approved report exactly.
		big := make([]byte, evidenceCaptureArtifactCap+17)
		big[len(big)-1] = 42
		size := int64(len(big))
		mutate := func(result *proof.RecipeResult) {
			result.Observation.Outputs[0].Sha256 = digestHex(big)
			result.Observation.Outputs[0].Size = &size
		}
		_, outputs, files := reviewedReturnFixture(t, "green", mutate)
		outputs[1].MaxBytes = size
		files["out/out.xml"] = big
		check := reviewedCheck(t, "green", outputs, files)
		obs := reviewedObservation()
		if err := check.projectObservation(t.Context(), obs); err != nil {
			t.Fatalf("large validated member: %v", err)
		}
		if got := keptByPath(check)["out.xml"]; got != digestHex(big)+"/"+artifactKept {
			t.Fatalf("large member kept as %s, want kept in full", got)
		}
	})

	t.Run("large-validated-result-kept-streamed", func(t *testing.T) {
		// A result larger than the evidence cap is kept whole. Trailing whitespace pads it past the cap, which the strict
		// decoder accepts.
		_, outputs, files := reviewedReturnFixture(t, "green", nil)
		padded := append(append([]byte{}, files["out/result.json"]...), make([]byte, evidenceCaptureArtifactCap+1)...)
		for i := len(files["out/result.json"]); i < len(padded); i++ {
			padded[i] = ' '
		}
		outputs[0].MaxBytes = int64(len(padded))
		files["out/result.json"] = padded
		check := reviewedCheck(t, "green", outputs, files)
		if err := check.projectObservation(t.Context(), reviewedObservation()); err != nil {
			t.Fatalf("large validated result: %v", err)
		}
		if got := keptByPath(check)["result"]; got != digestHex(padded)+"/"+artifactKept {
			t.Fatalf("large result kept as %s, want kept in full", got)
		}
	})

	t.Run("refused", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*reviewedReturnCase)
			want   error
		}{
			{"missing-result", func(f *reviewedReturnCase) { delete(f.files, "out/result.json") }, proof.ErrIntegrity},
			{"missing-member", func(f *reviewedReturnCase) { delete(f.files, "out/out.xml") }, proof.ErrIntegrity},
			{"substituted-member-bytes", func(f *reviewedReturnCase) { f.files["out/out.xml"] = []byte("other") },
				proof.ErrIntegrity},
			{
				"unknown-returned-path",
				func(f *reviewedReturnCase) { f.files["out/extra.xml"] = []byte("x") },
				proof.ErrIntegrity,
			},
			{"excess-member-size", func(f *reviewedReturnCase) { f.outputs[1].MaxBytes = 3 }, proof.ErrIntegrity},
			{"duplicate-approved-path", func(f *reviewedReturnCase) { f.outputs[1].Path = "out/result.json" },
				ErrReviewedAuthority},
			{
				"duplicate-private",
				func(f *reviewedReturnCase) { f.outputs[1].Private = "result.json" },
				ErrReviewedAuthority,
			},
			{
				"unknown-private",
				func(f *reviewedReturnCase) { f.outputs[1].Private = "elsewhere/out.xml" },
				ErrReviewedAuthority,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, outputs, files := reviewedReturnFixture(t, "green", nil)
				fixture := &reviewedReturnCase{outputs: outputs, files: files}
				tc.mutate(fixture)
				check := reviewedCheck(t, "green", fixture.outputs, fixture.files)
				if err := check.projectObservation(t.Context(), reviewedObservation()); !errors.Is(err, tc.want) {
					t.Fatalf("err = %v, want %v", err, tc.want)
				}
			})
		}
	})

	t.Run("substituted-report-refused", func(t *testing.T) {
		// The report names a member whose returned bytes are not the ones it hashes.
		mutate := func(result *proof.RecipeResult) {
			result.Observation.Outputs[0].Sha256 = digestHex([]byte("another member"))
		}
		_, outputs, files := reviewedReturnFixture(t, "green", mutate)
		check := reviewedCheck(t, "green", outputs, files)
		if err := check.projectObservation(t.Context(), reviewedObservation()); !errors.Is(err, proof.ErrIntegrity) {
			t.Fatalf("err = %v, want integrity", err)
		}
	})

	t.Run("missing-authority-refused", func(t *testing.T) {
		_, outputs, files := reviewedReturnFixture(t, "green", nil)
		check := reviewedCheck(t, "green", outputs, files)
		check.spec.reviewed = nil
		if err := check.projectObservation(t.Context(), reviewedObservation()); !errors.Is(err, ErrReviewedAuthority) {
			t.Fatalf("no reservation: err = %v, want reviewed authority", err)
		}
		check.spec.reviewed = &ReviewedSelector{}
		if err := check.projectObservation(t.Context(), reviewedObservation()); !errors.Is(err, ErrReviewedAuthority) {
			t.Fatalf("unopened selector: err = %v, want reviewed authority", err)
		}
	})
}

// TestLegacyProjectObservation keeps ordinary exchange reads for work that has no returned files.
func TestLegacyProjectObservation(t *testing.T) {
	result, _, _ := reviewedReturnFixture(t, "green", nil)
	exchangeDir := t.TempDir()
	artifacts := filepath.Join(exchangeDir, "outputs")
	if err := os.MkdirAll(artifacts, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(exchangeDir, "result"), result, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artifacts, "out.xml"), reviewedMember(), 0o600); err != nil {
		t.Fatal(err)
	}
	check := reviewedCheck(t, "green", nil, nil)
	check.result = gateResult{}
	check.exchangeDir = exchangeDir
	check.spec.exchange.req.Artifacts = artifacts
	check.spec.reviewed = nil
	obs := reviewedObservation()
	if err := check.projectObservation(t.Context(), obs); err != nil {
		t.Fatalf("legacy observation: %v", err)
	}
	if got := keptByPath(check); got["out.xml"] != digestHex(reviewedMember())+"/"+artifactKept || len(got) != 2 {
		t.Fatalf("legacy kept artifacts = %v", got)
	}
}

// managedRunCheck is a managed reviewed check whose local checkout holds local. Those bytes differ from the return's, so a read
// of the local checkout would keep different artifacts than the return carries.
func managedRunCheck(
	t *testing.T,
	outputs []fleettransport.ReviewedOutput,
	files, local map[string][]byte,
	paths []string,
) *physicalCheck {
	t.Helper()
	check := reviewedCheck(t, "green", outputs, files)
	check.dir = t.TempDir()
	for path, data := range local {
		full := filepath.Join(check.dir, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	check.capture.row = &store.Capture{Files: paths}
	return check
}

// retainedCount counts the kept artifacts a check retained under path.
func retainedCount(check *physicalCheck, path string) int {
	count := 0
	for _, artifact := range check.kept.Artifacts {
		if artifact.Path == path {
			count++
		}
	}
	return count
}

// TestManagedCollectReports runs the run's artifacts and report through collectReports. A managed return keeps its files from
// the returned bytes only, never from the local checkout, and retains each file once.
func TestManagedCollectReports(t *testing.T) {
	local := map[string][]byte{"out/out.xml": []byte("local bytes"), "out/extra.txt": []byte("local extra")}

	t.Run("returned-bytes-replace-local-files", func(t *testing.T) {
		_, outputs, files := reviewedReturnFixture(t, "green", nil)
		check := managedRunCheck(t, outputs, files, local, []string{"out/out.xml"})
		if err := check.collectReports(t.Context(), reviewedObservation()); err != nil {
			t.Fatalf("managed collect: %v", err)
		}
		if got := keptByPath(check)["out/out.xml"]; got != digestHex(reviewedMember())+"/"+artifactKept {
			t.Fatalf("artifact kept from local checkout: %s", got)
		}
	})

	t.Run("local-file-absent-returned-file-kept", func(t *testing.T) {
		_, outputs, files := reviewedReturnFixture(t, "green", nil)
		check := managedRunCheck(t, outputs, files, nil, []string{"out/out.xml"})
		if err := check.collectReports(t.Context(), reviewedObservation()); err != nil {
			t.Fatalf("managed collect without local files: %v", err)
		}
		if got := keptByPath(check)["out/out.xml"]; got != digestHex(reviewedMember())+"/"+artifactKept {
			t.Fatalf("returned artifact not kept: %s", got)
		}
	})

	t.Run("returned-file-absent-local-file-not-kept", func(t *testing.T) {
		_, outputs, files := reviewedReturnFixture(t, "green", nil)
		check := managedRunCheck(t, outputs, files, local, []string{"out/extra.txt"})
		obs := reviewedObservation()
		if err := check.collectReports(t.Context(), obs); err != nil {
			t.Fatalf("managed collect with absent return: %v", err)
		}
		if got := keptByPath(check)["out/extra.txt"]; got != "/"+artifactMissing {
			t.Fatalf("local file kept for an absent return: %s", got)
		}
		if len(obs.Coverage.Gaps) == 0 || obs.Integrity != proofMixed {
			t.Fatalf("missing run artifact not a gap: gaps=%v integrity=%v", obs.Coverage.Gaps, obs.Integrity)
		}
	})

	t.Run("returned-over-cap-kept-as-over-cap", func(t *testing.T) {
		_, outputs, files := reviewedReturnFixture(t, "green", nil)
		outputs = append(outputs, fleettransport.ReviewedOutput{
			Path: "out/big.bin", Delivery: wire.Delivery_DELIVERY_RETURN, Private: "members/big.bin", MaxBytes: 1 << 30,
		})
		files["out/big.bin"] = make([]byte, evidenceCaptureArtifactCap+1)
		check := managedRunCheck(t, outputs, files, local, []string{"out/big.bin"})
		obs := reviewedObservation()
		if err := check.collectReports(t.Context(), obs); err != nil {
			t.Fatalf("managed collect over cap: %v", err)
		}
		if got := keptByPath(check)["out/big.bin"]; got != "/"+artifactOverCap || !obs.Truncated ||
			obs.Integrity != proofMixed {
			t.Fatalf("over-cap return: kept=%s truncated=%v integrity=%v", got, obs.Truncated, obs.Integrity)
		}
	})

	t.Run("duplicate-path-retained-once", func(t *testing.T) {
		_, outputs, files := reviewedReturnFixture(t, "green", nil)
		outputs[1].Path = "out.xml"
		files["out.xml"] = reviewedMember()
		delete(files, "out/out.xml")
		check := managedRunCheck(t, outputs, files, nil, []string{"out.xml"})
		if err := check.collectReports(t.Context(), reviewedObservation()); err != nil {
			t.Fatalf("managed collect with shared path: %v", err)
		}
		if n := retainedCount(check, "out.xml"); n != 1 {
			t.Fatalf("out.xml retained %d times, want once", n)
		}
	})

	t.Run("explicit-reviewed-without-returned-files-fails-closed", func(t *testing.T) {
		result, outputs, _ := reviewedReturnFixture(t, "green", nil)
		check := managedRunCheck(t, outputs, nil, local, []string{"out/out.xml"})
		exchangeDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(exchangeDir, "result"), result, 0o600); err != nil {
			t.Fatal(err)
		}
		check.exchangeDir = exchangeDir
		if err := check.collectReports(t.Context(), reviewedObservation()); !errors.Is(err, proof.ErrIntegrity) {
			t.Fatalf("reviewed check without returned files: err = %v, want integrity", err)
		}
		for _, artifact := range check.kept.Artifacts {
			if artifact.Hash != "" {
				t.Fatalf("reviewed check kept local bytes for %s", artifact.Path)
			}
		}
	})

	t.Run("legacy-keeps-local-artifacts", func(t *testing.T) {
		check := managedRunCheck(t, nil, nil, local, []string{"out/out.xml"})
		check.spec.reviewed = nil
		check.spec.exchange = nil
		check.result.Exit = 1
		if err := check.collectReports(t.Context(), reviewedObservation()); err != nil {
			t.Fatalf("legacy collect: %v", err)
		}
		if got := keptByPath(check)["out/out.xml"]; got != digestHex(local["out/out.xml"])+"/"+artifactKept {
			t.Fatalf("legacy artifact not kept from the local checkout: %s", got)
		}
	})
}

// TestManagedRequiredReturns validates approved required returns even when the report omits them, and keeps an optional
// output's missing state as a gap.
func TestManagedRequiredReturns(t *testing.T) {
	t.Run("required-member-omitted-from-report-refused", func(t *testing.T) {
		_, outputs, files := reviewedReturnFixture(t, "green", func(result *proof.RecipeResult) {
			result.Observation.Outputs = nil
		})
		outputs[1].Required = true
		delete(files, "out/out.xml")
		check := reviewedCheck(t, "green", outputs, files)
		if err := check.projectObservation(t.Context(), reviewedObservation()); !errors.Is(err, proof.ErrIntegrity) {
			t.Fatalf("required member absent: err = %v, want integrity", err)
		}
	})

	t.Run("optional-member-missing-state-is-gap", func(t *testing.T) {
		_, outputs, files := reviewedReturnFixture(t, "green", func(result *proof.RecipeResult) {
			result.Observation.Outputs = []*v1.ProofRecord_Output{{
				Run: reviewedAttempt, Name: "out.xml", Integrity: proofMissing,
			}}
		})
		delete(files, "out/out.xml")
		check := reviewedCheck(t, "green", outputs, files)
		obs := reviewedObservation()
		if err := check.projectObservation(t.Context(), obs); err != nil {
			t.Fatalf("optional member missing: %v", err)
		}
		if !slices.Contains(obs.Coverage.Gaps, "missing artifact: out.xml") {
			t.Fatalf("optional member missing state not a gap: %v", obs.Coverage.Gaps)
		}
	})
}

// A controller update or a candidate edit cannot substitute a new reporter
// for a Change whose original execution still names the old reviewed base.
func TestReviewedOutputPinnedReporter(t *testing.T) {
	ctx := t.Context()
	host := hostexec.NewLocal()
	repo := stepGitTestRepo(t)
	base := stepGitTestCommit(t, repo, map[string]string{
		projectFileRel: commandEnvProjectWith(`["/usr/bin/env","PROJECT_RECIPE_ENV=reviewed"]`),
		"reporter":     "pinned",
	})
	stepGitTestCommit(t, repo, map[string]string{"reporter": "candidate"})
	x := projectExchange{req: proof.RecipeRequest{Pin: proof.Pin{Base: base, Repository: repo}}}
	dir := t.TempDir()
	prefix, err := x.prepare(ctx, host, repo, dir)
	if err != nil {
		t.Fatal(err)
	}
	argv := slices.Concat(prefix, []string{"cat", "reporter"})
	if _, err = host.Command(ctx, hostexec.CommandCall{Dir: repo, Argv: argv}); err != nil {
		t.Fatal(err)
	}
	if got, readErr := os.ReadFile(filepath.Join(dir, "result")); readErr != nil || string(got) != "pinned" {
		t.Fatalf("reviewed reporter: %q %v", got, readErr)
	}
}
