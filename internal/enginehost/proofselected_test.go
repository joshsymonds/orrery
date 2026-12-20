package enginehost

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
)

// The only package in this fixture is small. The fixture's justfile has
// inert reapers. The selected runner, deadline wrapper and budget are real.
func measuredRecipe(t *testing.T, whole bool) (ProjectRecipes, proof.InputRequest, proof.RunAuthority) {
	t.Helper()
	project, req := reducedProject(t)
	// Check what reaches the test binary through the real batch and -exec wrapper.
	t.Setenv("GOMAXPROCS", "4")
	t.Setenv("FIXTURE_PG_SCRATCH", t.TempDir())
	t.Setenv("ORRERY_TEST_PG_TMPDIR", os.Getenv("FIXTURE_PG_SCRATCH"))
	scope := req.Receiver.Scope
	repo := scope.Repository
	files := map[string]string{
		"testdata/test-budget.json": "{}",
		"go.mod":                    "module github.com/joshsymonds/orrery\n\ngo 1.27\n",
	}
	fixture := `package small
import ("testing";"os";"path/filepath";"fmt";"flag")
func TestPresent(t *testing.T){
 if err:=os.MkdirAll(filepath.Join(os.Getenv("TMUX_TMPDIR"),fmt.Sprintf("tmux-%d",os.Getuid())),0700);err!=nil{t.Fatal(err)}
 if os.TempDir()=="/tmp" {t.Fatal("shared scratch")}
 if want:=os.Getenv("FIXTURE_PG_SCRATCH");want==""||os.Getenv("ORRERY_TEST_PG_TMPDIR")!=want {t.Fatal("lost PostgreSQL scratch")}
 if n:=flag.Lookup("test.parallel").Value.String();n!="2" {t.Fatalf("parallel=%s, want 2 for four CPUs",n)}
 if err:=os.WriteFile(filepath.Join(t.ArtifactDir(),"note"),[]byte("evidence"),0600);err!=nil{t.Fatal(err)}
 f,err:=os.OpenFile(os.Getenv("FIXTURE_RUNS"),os.O_CREATE|os.O_APPEND|os.O_WRONLY,0600)
 if err!=nil{t.Fatal(err)}
 if _,err=f.WriteString("run");err!=nil{t.Fatal(err)}
 if err=f.Close();err!=nil{t.Fatal(err)}
}
`
	for _, name := range []string{"scripts/test-budget.sh", "scripts/test-deadline.sh"} {
		data, err := os.ReadFile(filepath.Join("../..", name))
		if err != nil {
			t.Fatal(err)
		}
		files[name] = string(data)
		stepGitTestWrite(t, repo, name, string(data))
		if err = os.Chmod(filepath.Join(repo, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	scope.Base = stepGitTestCommit(t, repo, files)
	req.Requested.Coverage.Basis = scope.Base
	candidate := map[string]string{"small/a_test.go": fixture}
	if whole {
		// This disposable module has no Orrery integration packages. Review a
		// catalog containing only its actual whole suite, before taking the diff.
		decl := project.Pin.Effective
		decl.Recipes = decl.Recipes[:1]
		decl.Obligations = slices.DeleteFunc(
			slices.Clone(decl.Obligations),
			func(o proof.Obligation) bool { return o.Recipe != decl.Recipes[0].ID },
		)
		var catalog bytes.Buffer
		if err := toml.NewEncoder(&catalog).Encode(decl); err != nil {
			t.Fatal(err)
		}
		base := stepGitTestCommit(t, repo, map[string]string{
			proof.DeclarationPath: catalog.String(),
			projectFileRel:        commandEnvProjectWith(`["/usr/bin/env", "PROJECT_RECIPE_ENV=reviewed"]`),
		})
		pin, err := proof.Resolve(
			t.Context(),
			proofReader{project.Hosts},
			proof.ResolveRequest{Host: "origin", Repository: repo, Base: base, Authority: "review"},
		)
		if err != nil {
			t.Fatal(err)
		}
		project.Pin = *pin
		req.Requested.DeclarationSha256 = pin.SHA256
		scope.Base, req.Requested.Coverage.Basis = base, base
		candidate["small/a.go"] = "package small\nfunc missed() int{return 42}\n"
		recipe := project.Pin.Effective.Recipes[0]
		req.Requested.Recipe, req.Requested.Argv, req.Requested.Coverage.Kind = recipe.ID, recipe.Argv, "check"
		project.Expected = nil
		for _, id := range wholeMeasurements() {
			project.Expected = append(project.Expected, proof.RecipeExpected{Member: id, Obligation: id, Witness: id})
		}
	}
	scope.Candidate = stepGitTestCommit(t, repo, candidate)
	auth := proof.RunAuthority{
		Isolation: repo,
		Access: proof.Access{
			Principal:  proof.Principal{Kind: "session", ID: "reader"},
			Authorizer: &physicalFixture{},
		},
	}
	return project, req, auth
}

func TestSelectedMeasuredRecipe(t *testing.T) {
	project, req, auth := measuredRecipe(t, false)
	scope := req.Receiver.Scope
	resolved, err := project.Resolve(t.Context(), auth, req)
	if err != nil {
		t.Fatal(err)
	}
	peer := project
	peer.Pin.Authority = "peer review"
	review, err := peer.Resolve(t.Context(), auth, req)
	if err != nil {
		t.Fatal(err)
	}
	measurement := proof.Measurement(resolved.Actual)
	if measurement == nil || !slices.Equal(measurement, proof.Measurement(review.Actual)) ||
		resolved.Actual.Digest == review.Actual.Digest {
		t.Fatalf(
			"expected shared measurement with distinct receiver seals, gaps %v / %v",
			resolved.Unknowns,
			review.Unknowns,
		)
	}
	for _, ids := range [][]string{{"selected-sockets"}, {"selected-budget"}, {"selected-race", "selected-sockets", "selected-budget"}} {
		t.Run(strings.Join(ids, "+"), func(t *testing.T) {
			work := proof.RunWork{
				Fence:         proof.Fence{WorkID: t.Name(), Generation: 1},
				WardenRequest: "run",
				Source: proof.MemberSet{
					Inputs: resolved, Execution: &v1.ProofRecord_Execution{Members: ids}},
			}
			spec, err := project.Check(t.Context(), auth, work)
			if err != nil {
				t.Fatal(err)
			}
			checkSelectedMeasurement(t, spec, scope, ids)
		})
	}
}

func checkSelectedMeasurement(t *testing.T, spec ProofCheck, scope *v1.ProofRecord_Scope, ids []string) {
	t.Helper()
	obs, check := executeMeasurement(t, spec, scope)
	wantIntegrity := proofIntact
	if slices.Contains(ids, "selected-race") {
		wantIntegrity = proofMixed
	}
	if len(obs.Members) != len(ids) || obs.Truncated || obs.Integrity != wantIntegrity {
		t.Fatalf("membership or truncation: %v", obs.Coverage.Gaps)
	}
	for _, id := range ids {
		want := proofIntact
		// The explicit race requires TestAbsent. Its siblings only require
		// the measured package, which passed and produced real CPU lines.
		if id == "selected-race" {
			want = proofMissing
		}
		if !slices.ContainsFunc(
			obs.Members,
			func(m *v1.ProofRecord_Member) bool {
				return m.Name == id && m.Witness == id && m.State == want && len(m.Outputs) > 0
			},
		) {
			t.Fatalf("%s expected %v: %v, gaps %v", id, want, obs.Members, obs.Coverage.Gaps)
		}
	}
	for _, a := range check.kept.Artifacts {
		if filepath.Base(a.Path) == "selected-race.jsonl" {
			raw, readErr := check.capture.blobs.read(a.Blob)
			if readErr != nil || !strings.Contains(string(raw), `"Action":"artifacts"`) {
				t.Fatalf("artifact event missing: %v", readErr)
			}
			return
		}
	}
	t.Fatal("race JSONL missing from capture")
}

func executeMeasurement(
	t *testing.T,
	spec ProofCheck,
	scope *v1.ProofRecord_Scope,
) (*v1.ProofRecord_Observation, *physicalCheck) {
	t.Helper()
	ctx := t.Context()
	host := hostexec.NewLocal()
	root := filepath.Join(t.TempDir(), "candidate")
	count := filepath.Join(t.TempDir(), "runs")
	t.Setenv("FIXTURE_RUNS", count)
	if err := addStepWorktree(ctx, host, scope.Repository, root, scope.Candidate); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	x := spec.exchange
	prefix, err := x.prepare(ctx, host, root, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = host.Command(
		ctx,
		hostexec.CommandCall{Dir: root, Argv: slices.Concat(prefix, x.recipe.Argv)},
	); err != nil {
		t.Fatal(err)
	}
	check := physicalCheck{
		spec:        spec,
		exchangeDir: dir,
		capture:     evidenceCapture{host: boundedProjectHost{host}, blobs: newTestBlobs(t)},
		saved:       ProofPlacement{Current: &v1.ProofRecord_Attempt{Run: "occurrence"}},
	}
	obs := &v1.ProofRecord_Observation{AttemptId: x.req.AttemptID, Coverage: &v1.ProofRecord_Coverage{}}
	if err = check.projectObservation(ctx, obs); err != nil {
		t.Fatal(err)
	}
	if data, readErr := os.ReadFile(count); readErr != nil || string(data) != "run" {
		t.Fatalf("race calls %q: %v, gaps %v", data, readErr, obs.Coverage.Gaps)
	}
	return obs, &check
}
func wholeMeasurements() []string {
	return []string{"whole-race", "whole-sockets", "whole-budget", "coverage-profile", "coverage-floor"}
}

// Count starts inside the test binary. The unused function keeps the
// measured floor red while the race and its other reports are intact.
func TestWholeMeasuredRecipe(t *testing.T) {
	project, req, auth := measuredRecipe(t, true)
	ctx := t.Context()
	resolved, err := project.Resolve(ctx, auth, req)
	if err != nil {
		t.Fatal(err)
	}
	work := proof.RunWork{
		Fence:         proof.Fence{WorkID: t.Name(), Generation: 1},
		WardenRequest: "run",
		Source: proof.MemberSet{
			Inputs:    resolved,
			Execution: &v1.ProofRecord_Execution{Members: wholeMeasurements()},
		},
	}
	spec, err := project.Check(ctx, auth, work)
	if err != nil {
		t.Fatal(err)
	}
	obs, check := executeMeasurement(t, spec, req.Receiver.Scope)
	for _, id := range wholeMeasurements() {
		want := proofIntact
		if id == "coverage-floor" {
			want = v1.ProofRecord_OUTCOME_FAILED
		}
		if !slices.ContainsFunc(obs.Members, func(m *v1.ProofRecord_Member) bool {
			return m.Name == id && m.State == want && m.Witness == id && len(m.Outputs) > 0
		}) {
			t.Errorf("%s missing %v", id, want)
		}
	}
	if obs.Coverage.Kind != proof.MemberReport || len(obs.Coverage.Gaps) > 0 || obs.Truncated {
		t.Errorf("coverage %v manifest gaps %v", obs.Coverage, resolved.Actual.Coverage.Gaps)
	}
	for _, name := range []string{"whole-race.jsonl", "coverage.out"} {
		found := false
		for _, a := range check.kept.Artifacts {
			found = found || filepath.Base(a.Path) == name
		}
		if !found {
			t.Errorf("missing %s", name)
		}
	}
}
