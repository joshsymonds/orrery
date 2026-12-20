package enginehost

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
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
	if len(resolved.Unknowns) > 0 && proof.Measurement(resolved.Actual) != nil {
		t.Fatal("incomplete discovery offered for reuse")
	}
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

func reducedClaims(t *testing.T) (ProjectRecipes, proof.InputRequest, proof.RunAuthority) {
	t.Helper()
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
	return project, req, auth
}

func TestProofInteractionSources(t *testing.T) {
	ctx := t.Context()
	project, req, auth := reducedClaims(t)
	scope := req.Receiver.Scope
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
	receiver := proof.InputRequest{Receiver: req.Receiver, Requested: current.Actual}
	app := ProofApplicability{Resolver: &project}
	if err := app.verifyInputs(ctx, auth, receiver); err != nil {
		t.Fatal(err)
	}
	project.Claims[0].Argv = []string{"/bin/sh", "-ec", "echo matched"}
	if err := app.verifyInputs(ctx, auth, receiver); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("claim changed before credit: %v", err)
	}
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
) *physicalCheck {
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
		return nil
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
	return &check
}

func TestNamedOutputBeforeAndAfter(t *testing.T) {
	project, req, auth := reducedClaims(t)
	ctx := t.Context()
	scope := req.Receiver.Scope
	project.Claims = []proof.RecipeClaim{
		{
			Agreement: &v1.ProofRecord_Agreement{
				Contract: "settings",
				Version:  1,
				Plan:     1,
			},
			Requirement: "R1",
			Phase:       "claim",
			Conclusion:  "Show the command environment",
			Argv:        []string{"/bin/sh", "-ec", `cat .orrery/project.toml > "$ORRERY_ARTIFACTS/settings.txt"`},
			Artifacts:   []string{"settings.txt"},
		},
	}
	after := scope.Candidate
	for _, point := range []struct{ revision, env string }{{scope.Base, "reviewed"}, {after, "candidate"}} {
		scope.Candidate = point.revision
		inputs, err := project.Resolve(ctx, auth, req)
		if err != nil {
			t.Fatal(err)
		}
		check := runInteraction(t, &project, auth, inputs, proofIntact)
		checkNamedSettings(t, check, point.env)
		if point.revision == after {
			receiver := proof.InputRequest{Receiver: req.Receiver, Requested: inputs.Actual}
			app := ProofApplicability{Resolver: &project}
			if err = app.verifyInputs(ctx, auth, receiver); err != nil {
				t.Fatal(err)
			}
			project.Claims[0].Artifacts = []string{"other.txt"}
			if err = app.verifyInputs(ctx, auth, receiver); !errors.Is(err, proof.ErrStale) {
				t.Fatalf("reused after output changed: %v", err)
			}
		}
	}
}

func checkNamedSettings(t *testing.T, check *physicalCheck, env string) {
	t.Helper()
	const name = "claims/0/settings.txt"
	for _, a := range check.kept.Artifacts {
		if a.Path != name {
			continue
		}
		data, err := check.capture.blobs.read(a.Blob)
		if err != nil || !strings.Contains(string(data), "PROJECT_RECIPE_ENV="+env) {
			t.Fatalf("wrong retained settings %q: %v", data, err)
		}
		// Same length, different bytes. On reattachment the original digest must still govern.
		data[0] ^= 1
		file := filepath.Join(check.spec.exchange.req.Artifacts, name)
		if err = os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		obs := &v1.ProofRecord_Observation{
			AttemptId: check.spec.exchange.req.AttemptID,
			Coverage:  &v1.ProofRecord_Coverage{},
		}
		if err = check.projectObservation(t.Context(), obs); !errors.Is(err, proof.ErrIntegrity) {
			t.Fatalf("accepted substituted output: %v", err)
		}
		return
	}
	t.Fatal("missing retained settings")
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

func TestIsolatedMemberEvidence(t *testing.T) {
	t.Parallel()
	out := &v1.ProofRecord_Output{Integrity: proofIntact}
	obs := &v1.ProofRecord_Observation{
		Coverage: &v1.ProofRecord_Coverage{Members: []string{"ok", "floor"}},
		Members: []*v1.ProofRecord_Member{
			{Name: "ok", State: proofIntact, Witness: "a", Outputs: []*v1.ProofRecord_Output{out}},
			{
				Name:    "floor",
				State:   v1.ProofRecord_OUTCOME_FAILED,
				Reason:  "79%",
				Witness: "b",
				Outputs: []*v1.ProofRecord_Output{out},
			},
			{Name: "budget", State: proofMissing, Reason: "empty"},
		},
	}
	report := &v1.ProofRecord_Observation{
		Integrity: proofMixed,
		ExitCode:  proto.Int32(1),
		Coverage:  &v1.ProofRecord_Coverage{Gaps: []string{"floor: 79%", "budget: empty"}},
	}
	if !isolatedMembers(report, obs) {
		t.Fatal("lost complete independent outputs")
	}
	report.Truncated = true
	if isolatedMembers(report, obs) {
		t.Error("accepted truncated common evidence")
	}
	report.Truncated = false
	report.Coverage.Gaps = append(report.Coverage.Gaps, "missing: shared")
	if isolatedMembers(report, obs) {
		t.Error("accepted unassigned gap")
	}
}

func TestFulfillmentRecipeDiscovery(t *testing.T) {
	project, req := reducedProject(t)
	scope := req.Receiver.Scope
	auth := proof.RunAuthority{
		Isolation: scope.Repository,
		Access: proof.Access{
			Principal:  proof.Principal{Kind: "session", ID: "reader"},
			Authorizer: &physicalFixture{},
		},
	}
	spec := proof.ActivationSpec{
		Node: "delivery", Actor: "reader", Authority: project.Pin.Authority, Change: scope.Change,
		AgreementBase: scope.Base, Repository: scope.Repository, Host: project.Pin.Host,
		Candidate: scope.Candidate, DeclarationDigest: project.Pin.SHA256, InputDigest: "delivery",
	}
	inv := RecipeInventory{Prepare: func(
		_ context.Context, _ proof.RunAuthority, key proof.StageKey, _ proof.InputRequest,
	) (ProjectRecipes, error) {
		project.Stage = key
		return project, nil
	}}
	discover := func(id string) error {
		spec.Requirement = id
		a, err := proof.FreezeActivation(spec)
		if err != nil {
			t.Fatal(err)
		}
		req.Receiver.ConsumerId, req.Receiver.Requirement = id, id
		key := proof.StageKey{Stage: "fulfillment", Activation: a}
		auth.Access.Stage = key
		got, err := inv.DiscoverStage(t.Context(), auth, key, req)
		if err == nil && !proto.Equal(got.Receiver, req.Receiver) {
			t.Fatal("replaced receiver")
		}
		return err
	}
	for _, id := range []string{"R1", "R2"} {
		if err := discover(id); err != nil {
			t.Fatal(id, err)
		}
	}
	spec.InputDigest = "different delivery"
	if err := discover("R3"); !errors.Is(err, proof.ErrStale) {
		t.Fatal("accepted a changed combination", err)
	}
	data, err := os.ReadFile(os.Getenv("RECIPE_LOG"))
	if err != nil || strings.Count(string(data), "called") != 1 {
		t.Fatalf("want one discovery, got %q: %v", data, err)
	}
}

// A disconnected node cannot answer unbounded cleanup RPCs while the
// controller waits for the proof drive to stop.
type discoveryCleanupHost struct {
	hostexec.Host
	cancel    context.CancelFunc
	removed   []string
	unbounded bool
	canceled  bool
}

func (h *discoveryCleanupHost) Command(context.Context, hostexec.CommandCall) ([]byte, error) {
	h.cancel()
	return nil, context.Canceled
}

func (h *discoveryCleanupHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	if slices.Contains(call.Args, "remove") {
		h.note(ctx, filepath.Base(call.Args[len(call.Args)-1]))
	}
	return h.Host.Git(ctx, call)
}

func (h *discoveryCleanupHost) RemoveAll(ctx context.Context, path string) error {
	h.note(ctx, "exchange")
	return h.Host.RemoveAll(ctx, path)
}

func (h *discoveryCleanupHost) note(ctx context.Context, name string) {
	h.removed = append(h.removed, name)
	_, bounded := ctx.Deadline()
	h.unbounded = h.unbounded || !bounded
	h.canceled = h.canceled || ctx.Err() != nil
}

func TestDiscoveryCleanupAfterCancellation(t *testing.T) {
	project, req := reducedProject(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := &discoveryCleanupHost{Host: hostexec.NewLocal(), cancel: cancel}
	project.Hosts = hostexec.Map{"origin": h}
	auth := proof.RunAuthority{Isolation: req.Receiver.Scope.Repository, Access: proof.Access{
		Principal: proof.Principal{Kind: "session", ID: "reader"}, Authorizer: &physicalFixture{},
	}}
	if _, err := project.Resolve(ctx, auth, req); !errors.Is(err, context.Canceled) {
		t.Fatalf("discovery: %v", err)
	}
	if h.unbounded || h.canceled || !slices.Equal(h.removed, []string{"candidate", "reviewed", "exchange"}) {
		t.Fatalf("cleanup %v, unbounded %t, canceled %t", h.removed, h.unbounded, h.canceled)
	}
}

func TestRequiredClaimOutput(t *testing.T) {
	t.Parallel()
	x := projectExchange{req: proof.RecipeRequest{
		AttemptID: "attempt", Claims: []proof.RecipeClaim{{Artifacts: []string{"card.png"}}},
		Expected: []proof.RecipeExpected{{Member: "accepted", Witness: "image"}},
	}}
	for _, tc := range []struct {
		name, kind string
		linked     bool
		want       bool
	}{
		{"claims/0/card.png", "artifact", true, true},
		{"claims/1/card.png", "artifact", true, false},
		{"claims/0/card.png", "stdout", true, false},
		{"claims/0/card.png", "artifact", false, false},
		{"", "", false, false},
	} {
		m := &v1.ProofRecord_Member{Name: "accepted", Witness: "image", State: proofIntact}
		report := &v1.ProofRecord_Observation{Integrity: proofIntact, Members: []*v1.ProofRecord_Member{m}}
		if tc.name != "" {
			out := &v1.ProofRecord_Output{
				Run:       "attempt",
				Kind:      tc.kind,
				Name:      tc.name,
				Sha256:    strings.Repeat("a", 64),
				Size:      new(int64(7)),
				Integrity: proofIntact,
			}
			report.Outputs = []*v1.ProofRecord_Output{out}
			if tc.linked {
				m.Outputs = report.Outputs
				report.Members = []*v1.ProofRecord_Member{{Name: m.Name, Witness: m.Witness, State: proofIntact}, m}
			}
		}
		if err := x.verifyReport(report); (err == nil) != tc.want {
			t.Errorf("report %+v: %v", tc, err)
		}
	}
}

func TestNamedOutputsNeedMeasuredIdentity(t *testing.T) {
	t.Parallel()
	item := proof.RecipeExpected{Member: "card", Witness: "card", Obligation: "draw"}
	x := projectExchange{
		req: proof.RecipeRequest{
			Base:     "base",
			Phase:    "claim",
			Expected: []proof.RecipeExpected{item},
			Manifest: &v1.ProofRecord_Manifest{},
			Claims: []proof.RecipeClaim{
				{Requirement: "R1", Argv: []string{"./draw"}, Artifacts: []string{"card.png"}},
			},
		},
	}
	m := &v1.ProofRecord_Manifest{
		Tree:     "tree",
		Coverage: &v1.ProofRecord_Coverage{Kind: "claim", Basis: "base", Members: []string{"card"}},
	}
	var err error
	m.Digest, err = proof.ManifestDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	result := proof.RecipeResult{Manifest: m, Expected: x.req.Expected}
	if _, err = x.selection(result, "tree"); !errors.Is(err, proof.ErrIntegrity) {
		t.Fatalf("accepted discovery without any output identity: %v", err)
	}
}
