package enginehost

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
)

// The only package in this fixture is small. The fixture's justfile has
// inert reapers. The selected runner, deadline wrapper and budget are real.
func TestSelectedMeasuredRecipe(t *testing.T) {
	project, req := reducedProject(t)
	scope := req.Receiver.Scope
	repo := scope.Repository
	files := map[string]string{
		"testdata/test-budget.json": "{}",
		"go.mod":                    "module github.com/joshsymonds/orrery\n\ngo 1.27\n",
	}
	fixture := `package small
import ("testing";"os";"path/filepath")
func TestPresent(t *testing.T){
 if os.TempDir()=="/tmp" {t.Fatal("shared scratch")}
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
	scope.Candidate = stepGitTestCommit(t, repo, map[string]string{"small/a_test.go": fixture})
	auth := proof.RunAuthority{
		Isolation: repo,
		Access: proof.Access{
			Principal:  proof.Principal{Kind: "session", ID: "reader"},
			Authorizer: &physicalFixture{},
		},
	}
	resolved, err := project.Resolve(t.Context(), auth, req)
	if err != nil {
		t.Fatal(err)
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
