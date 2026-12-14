//go:build proofreplay

package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/interpret"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestProofRelease(t *testing.T) {
	t.Run("historical", releaseHistory)
	t.Run("combined", releaseDelivery)
	t.Run("clean-merge-failed-after-release", func(t *testing.T) {
		binaries := buildCutover(t)
		c := versionChange(t, binaries, traceProducer, 0)
		st, path, rows := releasePlan(t, []CutoverCase{c})
		publishChange(t, st, path, binaries, c, rows[0], "clean")
	})
	t.Run("daemon-project-preparation", func(t *testing.T) {
		ctx := t.Context()
		r := &traceReplay{evidenceKillRig: newEvidenceKillRig(t), at: newClockDriver(t).Now()}
		stepReadoptWrite(
			t,
			filepath.Join(r.f.root, "config", "orrery", "role-definitions.toml"),
			roleDefinitionsText(evidenceKillAgent, "verifier"),
		)
		replayWrite(t, r.repo, proof.StagePolicyPath, `version=1
[[bindings]]
stage="release"
scope={required=true, phases=["green"]}
`)
		r.prepare(t)
		st := traceStore(t, r.f.dbPath)
		t.Cleanup(func() { traceCheck(t, st.Close()) })
		e, err := st.Epic(ctx, traceProducer)
		traceCheck(t, err)
		if e.ProofStages == nil {
			t.Fatal("no pinned stages")
		}
		policy, err := e.ProofStages.Policy(e.ProofPin)
		traceCheck(t, err)
		if len(policy.Bindings) != 1 || policy.Bindings[0].Stage != "release" ||
			e.ProofStages.Base != r.producer.scope.Base ||
			e.ProofPin.GitObject != r.producer.pin.GitObject {
			t.Fatal("unexpected pinned policy", policy)
		}
		t.Logf(
			"daemon pinned private release repository=%s base=%s policy=%s declaration=%s",
			e.Repository,
			e.StoredBase,
			e.ProofStages.SHA256,
			e.ProofPin.SHA256,
		)
	})
}

type releaseHost struct {
	*hostexec.Local
	dispatcher string
}

func (h releaseHost) Command(ctx context.Context, call hostexec.CommandCall) ([]byte, error) {
	call.Argv = append(
		[]string{
			"/usr/bin/env",
			"-u",
			"ORRERY_BOX_CACHE",
			"GOFLAGS=",
			"GOWORK=off",
			"REPLAY_DISPATCHER=" + h.dispatcher,
			"REPLAY_PATH=" + os.Getenv("PATH"),
			"ORRERY_PROOF_BWRAP=" + os.Getenv("PROOF_REPLAY_BWRAP"),
			"ORRERY_PROOF_BWRAP_SHA256=" + os.Getenv("PROOF_REPLAY_BWRAP_SHA256"),
		},
		call.Argv...)
	return h.Local.Command(ctx, call)
}

type releaseService struct {
	proof.UnavailableStages
	t            *testing.T
	st           *store.Store
	path         string
	binaries     cutoverBuild
	row          store.ChangeRow
	c            CutoverCase
	spec         proof.ActivationSpec
	auth         proof.RunAuthority
	missing      string
	mode         string
	checkRequest store.NodeCheck
}

func (s *releaseService) Run(_ context.Context, check store.NodeCheck) (store.NodeCheck, error) {
	if s.checkRequest.ID != "" {
		return store.NodeCheck{}, proof.ErrConflict
	}
	s.checkRequest = check
	return check, nil
}

func (s *releaseService) InspectDelivery(
	ctx context.Context,
	a proof.RunAuthority,
	act proof.Activation,
) ([]proof.StageProgress, error) {
	return s.st.InspectDelivery(ctx, a, act)
}

func (s *releaseService) ResolveRelease(
	ctx context.Context,
	q interpret.ReleaseRequest,
) (interpret.ReleasePlan, error) {
	if err := ctx.Err(); err != nil {
		return interpret.ReleasePlan{}, err
	}
	spec := s.spec
	spec.Node, spec.Attempt, spec.Generation, spec.Round = q.Node, q.Attempt, q.NodeMark, q.Round
	spec.InputDigest = q.SelectionDigest
	spec.ResolutionDigest = traceHash([]byte(traceJSON(s.t, q)))
	spec.Candidate = q.Candidate
	spec.Provisional = q.Candidate != s.row.Candidate && q.Candidate != s.row.StoredBase
	p := interpret.ReleasePlan{Authority: s.auth, Spec: spec}
	if !q.AfterRelease {
		p.Solutions = []string{"accepted-claim"}
	}
	return p, nil
}

func (s *releaseService) PrepareStage(
	ctx context.Context,
	a proof.RunAuthority,
	spec proof.ActivationSpec,
	b proof.StageBinding,
) (proof.StageKey, error) {
	key, err := s.st.PrepareStage(ctx, a, spec, b)
	if err == nil && b.Stage != "release" {
		s.check(ctx, a, spec, key, b, "regression")
	}
	return key, err
}

func (s *releaseService) ProveRelease(
	ctx context.Context,
	a proof.RunAuthority,
	key proof.StageKey,
	due []string,
) error {
	var spec proof.ActivationSpec
	if err := json.Unmarshal([]byte(key.Activation.Identity()), &spec); err != nil {
		return err
	}
	policy, err := s.row.ProofStages.Policy(s.row.ProofPin)
	if err != nil {
		return err
	}
	rows, err := s.st.InspectDelivery(ctx, a, key.Activation)
	if err != nil {
		return err
	}
	for _, b := range policy.Bindings {
		if b.Stage != key.Stage || b.Gate != key.Gate {
			continue
		}
	next:
		for _, id := range due {
			if id == s.missing {
				continue
			}
			for _, row := range rows {
				if row.Key == key && row.Obligation == id {
					continue next
				}
			}
			s.check(ctx, a, spec, key, b, id)
		}
		return nil
	}
	return proof.ErrNotFound
}

func (s *releaseService) check(
	ctx context.Context,
	a proof.RunAuthority,
	spec proof.ActivationSpec,
	key proof.StageKey,
	b proof.StageBinding,
	ob string,
) {
	phase := "green"
	argv := []string{"go", "test", "-count=1", "./core"}
	if ob == "accepted-claim" {
		phase = "claim"
		argv = s.row.Requirements[0].Item.Capture
	}
	if ob == "published" {
		phase = "published"
		argv = []string{"sh", "-ec", "test -s core/version.go"}
	}
	pass := true
	if s.mode == "historical" {
		argv = []string{"sh", "-ec", "grep -q TestHostSeam internal/hostexec/seam_test.go"}
		if ob == "accepted-claim" {
			argv = s.row.Requirements[0].Item.Capture
			pass = s.c.Input.Repair
		}
	}
	if s.mode == "clean" && ob == "published" {
		argv = []string{"sh", "-ec", "test -s core/published.go"}
		pass = false
	}
	c := s.c
	c.Candidate = spec.Candidate
	traceCheck(s.t, ctx.Err())
	// Each daemon fixture owns its worktree and cleanup for one obligation.
	m := stageMeasurement{
		path: s.path, st: s.st, build: s.binaries, row: s.row, candidate: c,
		auth: a, spec: spec, key: key, binding: b, obligation: ob, phase: phase, argv: argv, pass: pass,
	}
	if !s.t.Run(s.mode+"-"+b.Stage+"-"+ob, m.run) {
		s.t.FailNow()
	}
}

func publishChange(
	t *testing.T,
	st *store.Store,
	path string,
	binaries cutoverBuild,
	c CutoverCase,
	row store.ChangeRow,
	mode string,
) CutoverCase {
	t.Helper()
	ctx := t.Context()
	at := row.Created
	attempt := int64(1)
	if mode == "repair" {
		attempt = 2
		traceCheck(
			t,
			st.RecordRelease(
				ctx,
				c.ID,
				store.ReleaseRun{Part: store.ReleasePartReplan, Attempt: 1, Reason: "combined versions differ", At: at},
			),
		)
	}
	git := func(args ...string) string { return replayGit(t, c.Repository, args...) }
	git("update-ref", build.BranchRef(c.ID), c.Candidate)
	git("remote", "set-head", "origin", "main")
	origin := git("remote", "get-url", "origin")
	replayGit(t, origin, "symbolic-ref", "HEAD", "refs/heads/main")
	d, err := st.Delivery(ctx, &v1.DeliveryGetRequest{Change: c.ID})
	traceCheck(t, err)
	rev := proof.AgreementRevision{Contract: d.Contract, Version: d.Version, Plan: d.Plan.Revision}
	e, err := st.Epic(ctx, c.ID)
	traceCheck(t, err)
	s := &releaseService{
		mode:     mode,
		t:        t,
		st:       st,
		path:     path,
		binaries: binaries,
		c:        c,
		row:      e,
		auth:     proof.RunAuthority{Access: enginehost.ProofRunAccess(st, "director"), Isolation: c.Repository},
		spec: proof.ActivationSpec{
			Actor:             "director",
			Authority:         row.ProofPin.Authority,
			Host:              testHost,
			Repository:        c.Repository,
			Change:            c.ID,
			Design:            d.Design,
			Snapshot:          d.Snapshot,
			TargetRef:         "main",
			Original:          rev,
			Effective:         rev,
			Authorized:        rev,
			AgreementBase:     c.Base,
			ExecutionBase:     e.StoredBase,
			PolicyDigest:      row.ProofStages.SHA256,
			DeclarationDigest: row.ProofPin.SHA256,
		},
	}
	runner := interpret.New(
		interpret.Config{
			Store:       st,
			Checks:      s,
			Ending:      st,
			Hosts:       hostexec.Map{testHost: hostexec.NewLocal()},
			ProofStages: s,
			Now:         newClockDriver(t).Now,
		},
	)
	if mode == "conflict" || mode == "clean" {
		if mode == "conflict" {
			s.taskAndBatch(runner)
			c = s.c
			git("update-ref", build.BranchRef(c.ID), c.Candidate)
		}
		git("switch", "-qc", "upstream", "origin/main")
		if mode == "conflict" {
			replayWrite(t, c.Repository, "core/value.go", "package core\nconst Value = 2\n")
		} else {
			replayWrite(t, c.Repository, "core/upstream.go", "package core\nconst Upstream = 2\n")
			git("add", "core")
		}
		git("commit", "-qam", "upstream value")
		git("push", "-q", "origin", "HEAD:main")
		git("switch", "--detach", c.Candidate)
	}
	traceCheck(t, st.EndEpic(ctx, c.ID, store.PhaseClean, "reviewed", nil, at))
	traceCheck(t, st.StartRelease(ctx, c.ID, at))
	run := store.NodeRun{
		Path:    "release",
		ID:      "release",
		Node:    "release",
		Kind:    "release",
		Attempt: attempt,
		Mark:    attempt,
	}
	if mode == "repair" {
		run.ID, run.Path = "repair", "repair"
		current, readErr := st.Delivery(ctx, &v1.DeliveryGetRequest{Change: c.ID})
		traceCheck(t, readErr)
		s.spec.Snapshot = current.Snapshot
	}
	traceCheck(t, st.StartNodes(ctx, c.ID, []store.NodeRun{run}, nil, at))
	choice, err := runner.ReplaySelection(ctx, e)
	traceCheck(t, err)
	target := choice.Target
	switch {
	case mode != "clean" && mode != "conflict":
		if choice.Candidate != c.Candidate || target != git("rev-parse", "origin/main") {
			t.Fatal(choice)
		}
	case mode == "clean":
		target = choice.Origin
		if !choice.Behind || len(choice.Conflicts) != 0 {
			t.Fatal(choice)
		}
		git("merge", "-q", "--no-ff", "-m", "merge clean upstream", target)
		c.Candidate = git("rev-parse", "HEAD")
		t.Logf("clean merge tip=%s main=%s head=%s", choice.Tip, target, c.Candidate)
	default:
		target = choice.Origin
		if !choice.Behind || len(choice.Conflicts) != 1 || choice.Conflicts[0] != "core/value.go" {
			t.Fatal(choice)
		}
		mergeConflict(t, c, target)
		replayWrite(t, c.Repository, "core/value.go", "package core\nconst Value = 1\nconst Incoming = 2\n")
		replayWrite(t, c.Repository, "core/merged_test.go", `package core
import "testing"
func TestReleaseEdit(t *testing.T){if Incoming!=2{t.Fatal(Incoming)}}
`)
		git("add", "core")
		git("commit", "-qm", "integrator preserves both values and adds regression")
		c.Candidate = git("rev-parse", "HEAD")
		if git("rev-parse", "HEAD^1") != choice.Tip || git("rev-parse", "HEAD^2") != target {
			t.Fatal("wrong merge parents")
		}
		t.Logf("conflict release-integrator edit tip=%s origin=%s head=%s", choice.Tip, target, c.Candidate)
	}
	traceCheck(t, st.PrepareNode(ctx, c.ID, run.Path, attempt, c.Candidate, ""))
	traceCheck(
		t,
		st.RecordCandidate(
			ctx,
			c.ID,
			store.ReleaseRun{
				Attempt:  attempt,
				Start:    choice.Tip,
				Head:     c.Candidate,
				Passed:   true,
				At:       at,
				Evidence: target + " " + choice.Branch,
			},
		),
	)
	flow, err := st.EpicFlow(ctx, c.ID)
	traceCheck(t, err)
	selection, err := flow.ReleaseSelection(run.Path, attempt, 0, run.Mark)
	traceCheck(t, err)
	if selection.Head != c.Candidate || selection.Origin != target || selection.Tip != choice.Tip {
		t.Fatal(selection)
	}
	t.Logf("stored %s candidate=%s tip=%s origin=%s", mode, selection.Head, selection.Tip, target)
	if mode == "no-merge" || mode == "conflict" {
		s.missing = map[string]string{"no-merge": "regression", "conflict": "accepted-claim"}[mode]
		_, err = runner.ReplayPublication(ctx, c.ID, run, 1, c.Candidate, "main", true)
		if !errors.Is(err, proof.ErrNotFound) || !strings.Contains(err.Error(), s.missing) ||
			git("ls-remote", "origin", "refs/heads/main") != target+"\trefs/heads/main" {
			t.Fatalf("missing %s: %v", s.missing, err)
		}
		t.Logf(
			"withheld missing %s proof (accepted-claim is solution) at %s, origin/main unchanged %s",
			s.missing,
			c.Candidate,
			target,
		)
		s.missing = ""
	}
	traceCheck(t, runner.ReplayPush(ctx, flow, run, c.Candidate))
	if mode == "historical" && !c.Input.Repair {
		reason := releaseStop(t, st, c.ID, "accepted-claim")
		if s.checkRequest.ID != "" || git("ls-remote", "origin", "refs/heads/main") != target+"\trefs/heads/main" {
			t.Fatal("broken candidate reached push")
		}
		t.Logf("publication refused %s main unchanged %s: %s", c.Input.Source, target, reason)
		return c
	}
	if s.checkRequest.Revision != c.Candidate {
		t.Fatal("unproved revision", s.checkRequest)
	}
	live, err := runner.ReplayLaunch(ctx, s.checkRequest)
	traceCheck(t, err)
	if live != target {
		t.Fatal(live, target)
	}
	if mode == "no-merge" {
		traceCheck(
			t,
			st.RecordRelease(
				ctx,
				c.ID,
				store.ReleaseRun{
					Attempt:  1,
					Part:     store.ReleasePartVerify,
					Position: 1,
					Start:    c.Candidate,
					Head:     c.Candidate,
					Passed:   true,
					Evidence: "new verification input",
					At:       at,
				},
			),
		)
		if _, stale := runner.ReplayLaunch(
			ctx,
			s.checkRequest,
		); !errors.Is(stale, proof.ErrStale) &&
			!errors.Is(stale, proof.ErrNotFound) {
			t.Fatalf("changed inputs at fixed HEAD accepted: %v", stale)
		}
		if git("ls-remote", "origin", "refs/heads/main") != target+"\trefs/heads/main" {
			t.Fatal("published stale proof")
		}
		t.Logf("same HEAD %s release inputs moved, launch refused, origin remains %s", c.Candidate, target)
		s.checkRequest = store.NodeCheck{}
		flow, err = st.EpicFlow(ctx, c.ID)
		traceCheck(t, err)
		traceCheck(t, runner.ReplayPush(ctx, flow, run, c.Candidate))
		live, err = runner.ReplayLaunch(ctx, s.checkRequest)
		traceCheck(t, err)
		if live != target {
			t.Fatal("wrong origin after revalidation", live)
		}
	}
	if mode == "historical" {
		t.Logf("repair proved at launch %s against %s", c.Candidate, live)
		return c
	}
	if !t.Run(mode+"-push", func(t *testing.T) {
		t.Chdir(c.Repository)
		args := s.checkRequest.Argv
		var out bytes.Buffer
		if code := releasestep.Main(ctx, append(args[2:], "-expected-origin", live), &out, &out); code != 0 {
			t.Fatal(out.String())
		}
	}) {
		t.FailNow()
	}
	if git("ls-remote", "origin", "refs/heads/main") != c.Candidate+"\trefs/heads/main" {
		t.Fatal("push missing")
	}
	traceCheck(
		t,
		st.RecordRelease(
			ctx,
			c.ID,
			store.ReleaseRun{
				Attempt:  attempt,
				Part:     store.ReleasePartStep,
				Position: 1,
				Start:    c.Candidate,
				Head:     c.Candidate,
				Passed:   true,
				At:       at,
			},
		),
	)
	traceCheck(t, runner.ReplayLanding(ctx, flow.Epic, run))
	if mode == "clean" {
		reason := releaseStop(t, st, c.ID, "published")
		if git("ls-remote", "origin", "refs/heads/main") != c.Candidate+"\trefs/heads/main" {
			t.Fatal("lost published revision")
		}
		t.Logf("failed after-release proof retained on published revision=%s: %s", c.Candidate, reason)
		return c
	}
	released, err := st.Epic(ctx, c.ID)
	traceCheck(t, err)
	if released.Phase != "released" {
		t.Fatal(released.Phase, released.Parked)
	}
	return c
}

func (s *releaseService) taskAndBatch(runner *interpret.Runner) {
	t, st, c := s.t, s.st, s.c
	ctx := t.Context()
	db := traceDB(t, s.path)
	_, err := db.ExecContext(
		ctx,
		`INSERT INTO epic_tasks(epic,seq,turn,title,deliverable,evidence,attempt,base,revision) VALUES (?,1,1,'Version','Export version',?,1,?,?)`,
		c.ID,
		traceJSON(t, s.row.Requirements[0].Item),
		c.Base,
		c.Candidate,
	)
	traceCheck(t, err)
	_, err = db.ExecContext(ctx, "INSERT INTO epic_task_requirements VALUES (?,1,1,'R1')", c.ID)
	traceCheck(t, err)
	e, err := st.Epic(ctx, c.ID)
	traceCheck(t, err)
	spec := s.spec
	spec.Task, spec.Try, spec.TaskVersion, spec.Slot, spec.Requirement = "T1", 1, 1, new(uint32), "R1"
	spec.Candidate, spec.InputDigest, spec.ResolutionDigest = c.Candidate, traceHash(
		[]byte(traceJSON(t, e.Tasks)),
	), traceHash(
		[]byte(c.Base+c.Candidate),
	)
	policy, err := e.ProofStages.Policy(e.ProofPin)
	traceCheck(t, err)
	for _, b := range policy.Bindings {
		if b.Stage == "task" {
			_, err = s.PrepareStage(ctx, s.auth, spec, b)
			traceCheck(t, err)
		}
	}
	at := e.Created
	git := func(args ...string) string { return replayGit(t, c.Repository, args...) }
	for _, stage := range []string{"integrate", "take_main"} {
		before := c.Candidate
		if stage == "integrate" {
			git("switch", "-qc", "batch", c.Base)
			replayWrite(t, c.Repository, "core/value.go", "package core\nconst Value = 3\n")
			git("commit", "-qam", "parallel change")
			mergeConflict(t, c, before)
			replayWrite(t, c.Repository, "core/value.go", "package core\nconst Value = 1\nconst Parallel = 3\n")
			git("add", "core")
			git("commit", "-qm", "resolve conflicting task")
		} else {
			git("switch", "-qc", "advance", c.Base)
			replayWrite(t, c.Repository, "core/sync.go", "package core\nconst Synced = true\n")
			git("add", "core")
			git("commit", "-qm", "advance before sync")
			git("push", "-q", "origin", "HEAD:main")
			git("switch", "--detach", before)
			git("merge", "--no-ff", "-qm", "take main", "origin/main")
		}
		c.Candidate = git("rev-parse", "HEAD")
		s.c = c
		t.Logf(
			"%s before=%s actual merge=%s parents=%s",
			stage,
			before,
			c.Candidate,
			git("show", "-s", "--format=%P", "HEAD"),
		)
		run := store.NodeRun{Path: stage, ID: stage, Node: stage, Kind: stage, Attempt: 1, Mark: 1}
		traceCheck(t, st.StartNodes(ctx, c.ID, []store.NodeRun{run}, nil, at))
		run.Result = traceJSON(t, map[string]string{"base": c.Base, "candidate": c.Candidate})
		traceCheck(t, st.RecordNodeResult(ctx, c.ID, stage, 1, run.Result))
		if stage == "integrate" {
			traceCheck(
				t,
				st.RecordIntegrateRound(
					ctx,
					c.ID,
					store.IntegrateRound{
						Path:        stage,
						Attempt:     1,
						Round:       1,
						Task:        1,
						Head:        c.Candidate,
						Verdict:     "merged",
						Explanation: "retain version",
					},
					at,
				),
			)
			s.inspectComposition(runner, run, "round", 1)
			traceCheck(t, st.ComposeIntegrateRound(ctx, c.ID, stage, 1, 1, 1, c.Candidate, run.Result, at))
		} else {
			traceCheck(t, st.PrepareNode(ctx, c.ID, stage, 1, c.Candidate, ""))
		}
		run.Revision = c.Candidate
		s.inspectComposition(runner, run, stage, 0)
		traceCheck(t, st.EndNodes(ctx, c.ID, []store.NodeEnd{{Path: stage, Outcome: "done"}}, at))
	}
}

func (s *releaseService) inspectComposition(runner *interpret.Runner, run store.NodeRun, stage string, n int64) {
	t := s.t
	e, err := s.st.Epic(t.Context(), s.c.ID)
	traceCheck(t, err)
	report, ok, err := runner.ReplayComposition(t.Context(), e, run, stage, s.c.Candidate, n, n)
	traceCheck(t, err)
	if !ok || !strings.Contains(report, "verdict=") {
		t.Fatalf("%s missing proof: %s", stage, report)
	}
	t.Log(report)
}
func releaseStop(t *testing.T, st *store.Store, id, ob string) string {
	t.Helper()
	flow, err := st.EpicFlow(t.Context(), id)
	traceCheck(t, err)
	for _, run := range flow.Runs {
		if flow.Epic.Phase == "stopped" && run.Kind == "release" && strings.Contains(run.Output, ob) &&
			strings.Contains(run.Output, "OUTCOME_FAILED") {
			return run.Output
		}
	}
	t.Fatalf("expected %s stop, got %s %+v", ob, flow.Epic.Phase, flow.Runs)
	return ""
}

func mergeConflict(t *testing.T, c CutoverCase, target string) {
	t.Helper()
	ctx := t.Context()
	git := func(args ...string) string { return replayGit(t, c.Repository, args...) }
	cmd := exec.CommandContext(ctx, "git", "merge", "--no-commit", target)
	cmd.Dir = c.Repository
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_COMMITTER_NAME=Replay",
		"GIT_COMMITTER_EMAIL=replay@example.invalid",
	}
	out, mergeErr := cmd.CombinedOutput()
	if mergeErr == nil || cmd.ProcessState.ExitCode() != 1 ||
		git("diff", "--name-only", "--diff-filter=U") != "core/value.go" {
		t.Fatalf("missing conflict: %v %s", mergeErr, out)
	}
}
