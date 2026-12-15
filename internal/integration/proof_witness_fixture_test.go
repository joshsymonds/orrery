//go:build proofreplay

package integration_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/compose"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/testfacts"
)

const (
	recoveryPath    = "internal/enginehost/fleet_combination_test.go"
	siblingPath     = "internal/enginehost/siblings_test.go"
	absentPath      = "cmd/orreryd/fleet_recovery_test.go"
	recoveryTest    = "TestFleetR6_ControllerRecovery"
	controlTest     = "TestFleetR6_Control"
	witnessPass     = v1.ProofRecord_OUTCOME_SUCCEEDED
	witnessFail     = v1.ProofRecord_OUTCOME_FAILED
	witnessConflict = v1.ProofRecord_OUTCOME_CONTRADICTORY
)

type witnessRepo struct {
	dir   string
	scope *v1.ProofRecord_Scope
}

func (repo witnessRepo) command(t *testing.T, args ...string) (string, int32) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), args[0], args[1:]...)
	cmd.Dir = repo.dir
	cmd.Env = append(
		os.Environ(),
		"GOFLAGS=",
		"GOWORK=off",
		"GOPROXY=off",
		"GIT_AUTHOR_NAME=Replay",
		"GIT_COMMITTER_NAME=Replay",
		"GIT_AUTHOR_EMAIL=replay@example.invalid",
		"GIT_COMMITTER_EMAIL=replay@example.invalid",
	)
	data, err := cmd.CombinedOutput()
	if err == nil {
		return string(data), 0
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || args[0] == "git" {
		t.Fatalf("%v: %s %v", args, data, err)
	}
	return string(data), int32(exit.ExitCode())
}

func (repo witnessRepo) git(t *testing.T, args ...string) string {
	t.Helper()
	out, _ := repo.command(t, append([]string{"git"}, args...)...)
	return strings.TrimSpace(out)
}

func (repo witnessRepo) put(t *testing.T, name, data string) {
	t.Helper()
	file := filepath.Join(repo.dir, name)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func newWitnessRepo(t *testing.T) witnessRepo {
	t.Helper()
	remote := filepath.Join(t.TempDir(), "rulings.git")
	r := witnessRepo{dir: t.TempDir()}
	r.git(t, "init", "--bare", remote)
	r.git(t, "clone", remote, ".")
	r.put(t, "go.mod", "module replay.invalid/rulings\n\ngo 1.23\n")
	r.put(t, "internal/enginehost/controller.go", "package enginehost\nconst retries=0\n")
	r.put(
		t,
		"internal/enginehost/smoke_test.go",
		"package enginehost\nimport \"testing\"\nfunc TestSmoke(t *testing.T){}\n",
	)
	r.put(t, "policy", "format=v1\n")
	r.git(t, "add", ".")
	r.git(t, "commit", "-m", "pre-fix")
	base := r.git(t, "rev-parse", "HEAD")
	r.put(t, "internal/enginehost/controller.go", "package enginehost\nconst retries=1\n")
	r.put(t, "policy", "format=v2\n")
	r.put(t, recoveryPath, `package enginehost
import "testing"
func TestFleetR6_ControllerRecovery(t *testing.T){
 t.Logf("retries=%d",retries)
 if retries!=1 { t.Error("controller did not recover") }
}
`)
	r.put(t, siblingPath, `package enginehost
import "testing"
func TestFleetR6_Control(t *testing.T){t.Log("stable=yes")}
func TestFleetR6_Peer(t *testing.T){}
`)
	r.put(t, "internal/enginehost/skip_test.go", `package enginehost
import "testing"
func TestParent(t *testing.T){ t.Run("Child",func(t *testing.T){t.Skip("fixture unavailable")}) }
`)
	r.put(t, "internal/enginehost/build_test.go", "package enginehost\nvar _ = unrelatedMissingDependency\n")
	r.put(t, "internal/enginehost/weak_test.go", `package enginehost
import "testing"
func TestWeak(t *testing.T){t.Logf("retries=%d",retries); if retries<1 {t.Error("not positive")}}
`)
	r.git(t, "add", ".")
	r.git(t, "commit", "-m", "candidate witnesses")
	// Keep the build dependency on the solution side only.
	r.put(t, "internal/enginehost/dependency.go", "package enginehost\nconst unrelatedMissingDependency=1\n")
	r.git(t, "add", ".")
	r.git(t, "commit", "-m", "solution dependency")
	r.git(t, "push", "origin", "HEAD:refs/heads/replay")
	r.scope = &v1.ProofRecord_Scope{
		Base:       base,
		Candidate:  r.git(t, "rev-parse", "HEAD"),
		Change:     "rulings",
		Repository: remote,
		Target:     "replay",
		Design:     "fleet",
	}
	return r
}

func (repo witnessRepo) inventory(t *testing.T, paths ...string) compose.OverlayInventory {
	t.Helper()
	h := hostexec.NewLocal()
	base, tip := repo.scope.Base, repo.scope.Candidate
	id, err := compose.Overlay(t.Context(), h, repo.dir, base, tip, paths, "refs/orrery/"+t.Name())
	if err != nil {
		t.Fatal(err)
	}
	inv, err := compose.InspectOverlay(t.Context(), h, repo.dir, base, tip, id, paths)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf(
		"base=%s tree=%s candidate=%s tree=%s overlay=%s tree=%s requested=%v actual=%+v",
		base,
		inv.BaseTree,
		tip,
		inv.CandidateTree,
		id,
		inv.Tree,
		inv.Requested,
		inv.Entries,
	)
	return inv
}

func replayDigest(data string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(data))) }

func (repo witnessRepo) record(
	t *testing.T,
	slot proof.WitnessSlot,
	phase, member string,
	argv []string,
) proof.WitnessRun {
	t.Helper()
	c := proto.CloneOf(slot.Receiver)
	c.Phase = phase
	inv := slot.Inventory
	c.Scope.Candidate = inv.Candidate
	id := inv.Candidate
	manifest := &v1.ProofRecord_Manifest{Tree: inv.CandidateTree, Argv: argv, Directory: ".", Recipe: "fleet"}
	if phase == "red" {
		c.Scope.Candidate = inv.Base
		id = inv.Commit
		proof.RecordOverlay(manifest, &inv)
	}
	repo.git(t, "checkout", "--detach", id)
	if got := repo.git(t, "rev-parse", "HEAD^{tree}"); got != manifest.Tree {
		t.Fatal(got, manifest)
	}
	manifest.Digest = replayDigest(manifest.String())
	report, exit := repo.command(t, argv...)
	key := fmt.Sprintf("%s/%s/%d/", t.Name(), phase, c.GetSlot())
	record := func(kind string) *proof.Record {
		return &proof.Record{
			Version: proof.Version,
			Id:      key + kind,
			Scope:   c.Scope,
			Actor:   "replay",
			Reason:  "recorded " + kind,
			State:   witnessPass,
		}
	}
	r := proof.WitnessRun{Expectation: record("expectation"), Current: true, Complete: true, Report: []byte(report)}
	r.Manifest, r.Attempt, r.Observation = record("manifest"), record("attempt"), record("observation")
	r.Expectation.Payload = &v1.ProofRecord_Expectation_{
		Expectation: &v1.ProofRecord_Expectation{
			Consumer:  c,
			Witness:   c.Expectation,
			Member:    member,
			Assertion: slot.Expected,
		},
	}
	r.Manifest.Payload = &v1.ProofRecord_Manifest_{Manifest: manifest}
	a := &v1.ProofRecord_Attempt{
		AttemptId:  r.Attempt.Id,
		ManifestId: r.Manifest.Id,
		Generation: 1,
		Consumers:  []*v1.ProofRecord_Consumer{c},
		Host:       "local",
		Run:        key + "run",
	}
	r.Attempt.Payload = &v1.ProofRecord_Attempt_{Attempt: a}
	r.Output = &v1.ProofRecord_Output{
		Kind:      "log",
		Run:       a.Run,
		Sha256:    replayDigest(report),
		Size:      proto.Int64(int64(len(report))),
		Integrity: witnessPass,
	}
	o := &v1.ProofRecord_Observation{
		AttemptId:  a.AttemptId,
		ManifestId: a.ManifestId,
		ExitCode:   &exit,
		Integrity:  witnessPass,
		Outputs:    []*v1.ProofRecord_Output{r.Output},
		Digest:     r.Output.Sha256,
	}
	r.Observation.Payload = &v1.ProofRecord_Observation_{Observation: o}
	for _, fact := range testfacts.Read(report).Tests {
		state := map[string]v1.ProofRecord_Outcome{"passed": witnessPass, "failed": witnessFail, "skipped": v1.ProofRecord_OUTCOME_SKIPPED}[fact.Result]
		m := &v1.ProofRecord_Member{Name: fact.Name, State: state, Outputs: o.Outputs}
		if m.Name == member {
			m.Witness = c.Expectation
			// These fixtures run sequentially, so the next RUN ends this test's output.
			_, body, _ := strings.Cut(report, "=== RUN   "+member+"\n")
			lines, _, _ := strings.Cut(body, "=== RUN   ")
			for _, field := range strings.Fields(lines) {
				if strings.Contains(field, "=") {
					m.Reason = field
				}
			}
		}
		o.Members = append(o.Members, m)
	}
	if slot.Basis == proof.Direct || slot.Basis == proof.Absence {
		o.Members = []*v1.ProofRecord_Member{
			{
				Name:    member,
				Witness: c.Expectation,
				Reason:  strings.TrimSpace(report),
				State:   witnessPass,
				Outputs: o.Outputs,
			},
		}
	}
	t.Logf(
		"manifest=%s digest=%s tree=%s argv=%q attempt=%s run=%s observation=%s exit=%d members=%v report=%s",
		a.ManifestId,
		manifest.Digest,
		manifest.Tree,
		argv,
		a.AttemptId,
		a.Run,
		r.Observation.Id,
		exit,
		o.Members,
		report,
	)
	return r
}

func (repo witnessRepo) slot(
	t *testing.T,
	inv compose.OverlayInventory,
	basis proof.Basis,
	index uint32,
	member, expected, selector string,
) proof.WitnessSlot {
	t.Helper()
	c := &v1.ProofRecord_Consumer{
		Scope:       proto.CloneOf(repo.scope),
		Requirement: "R6",
		Obligation:  "fleet",
		Expectation: member,
		Task:        "T11",
		TaskVersion: 1,
		TaskTry:     1,
		Slot:        &index,
		Phase:       "red",
		ConsumerId:  member,
	}
	c.Scope.Candidate = inv.Base
	slot := proof.WitnessSlot{Receiver: c, Inventory: inv, Expected: expected, Basis: basis}
	argv := []string{"go", "test", "-count=1", "-v", "-run", selector, "./internal/enginehost"}
	if basis == proof.Direct {
		argv = []string{"cat", "policy"}
	}
	if basis == proof.Absence {
		argv = []string{"sh", "-c", "test ! -e obsolete && echo obsolete=absent"}
	}
	slot.Baseline = repo.record(t, slot, "red", member, argv)
	return slot
}

func (repo witnessRepo) candidate(t *testing.T, slot *proof.WitnessSlot) {
	t.Helper()
	slot.Candidate = repo.record(
		t,
		*slot,
		"green",
		slot.Receiver.Expectation,
		slot.Baseline.Manifest.GetManifest().Argv,
	)
}
