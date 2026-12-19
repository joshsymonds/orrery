package interpret

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

func TestShipperWaitBeforeCandidate(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	log := w.pass()
	for _, id := range []string{runEpic, releaseSecondEpic} {
		flow := w.flowOf(id)
		if len(releaseRunsOf(flow.Releases, store.ReleasePartCandidate)) != 0 || flow.Runs[0].Result != "" {
			t.Fatalf("%s prepared before selection: %+v %s", id, flow.Releases, log)
		}
	}
	calls := w.fakes.steps.calls
	if len(calls) != 1 || !calls[0].ReadOnly || !strings.Contains(calls[0].Prompt, releaseSecondEpic) ||
		!strings.Contains(calls[0].Prompt, runEpic) {
		t.Fatalf("want one Shipper decision, got %+v %s", calls, log)
	}
	w.endStep(
		calls[0].ID,
		"done",
		"done",
		map[string]any{
			"status":     "done",
			"members":    []string{},
			"reason":     "await interface",
			"reconsider": runClock().Unix() + 600,
		},
	)
	w.pass()
	w.pass()
	if len(w.fakes.steps.calls) != 1 {
		t.Fatal("reopened a wait without an event")
	}
}

type shippingLedger struct{ *mergeLedger }

func (l shippingLedger) MergeAgreement(ctx context.Context, e store.ChangeRow) (proof.ActivationSpec, error) {
	spec, err := l.mergeLedger.MergeAgreement(ctx, e)
	spec.Change = e.ID
	spec.AgreementBase = e.ProofPin.Base
	spec.Design = "design-" + e.ID
	return spec, err
}

func shippingPair(t *testing.T, afterPush ...store.EpicReleaseStep) (*releaseWorld, string, string, string) {
	t.Helper()
	w, origin, first, second := pendingPair(t, afterPush...)
	log := w.pass()
	if calls := w.fakes.steps.calls; len(calls) != 1 || calls[0].Role != "shipper" {
		t.Fatalf("missing decision %+v %s", calls, log)
	}
	return w, origin, first, second
}

func pendingPair(t *testing.T, afterPush ...store.EpicReleaseStep) (*releaseWorld, string, string, string) {
	t.Helper()
	w := newReleaseWorld(t, nil)
	w.runner.ending = w.s
	origin := mergeRemote(t, w.repo)
	first := nodeEpicBranch(t, w.repo, "first.txt")
	nodeGit(t, w.repo, "branch", "-m", nodeBranchName, releaseSecondBranch)
	second := nodeEpicBranch(t, w.repo, "second.txt")
	for id, tip := range map[string]string{runEpic: second, releaseSecondEpic: first} {
		w.createEpicOn(
			releaseFlow,
			tip,
			id,
			store.PhaseClean,
			append([]store.EpicReleaseStep{pushMainStep()}, afterPush...)...)
		execStoreFile(t, w.path, "UPDATE epics SET stored_base=$1 WHERE id=$2", tip, id)
	}
	ledger := activateMerge(w, second)
	w.runner.proofStages = enginehost.NewProofStages(shippingLedger{ledger})
	return w, origin, first, second
}

func passShippingGates(t *testing.T, w *releaseWorld, ids []string, first, second string) string {
	t.Helper()
	ctx := t.Context()
	w.endStep(
		w.fakes.steps.calls[0].ID,
		"done",
		"done",
		map[string]any{"status": "done", "members": ids, "reason": "deliver compatible interfaces together"},
	)
	log := w.pass()
	checks := w.fakes.checks.calls
	if len(checks) != 2 || checks[0].Gate != integrateDoneGate || checks[1].Gate != integrateDoneGate ||
		checks[0].Epic == checks[1].Epic ||
		checks[0].Revision != checks[1].Revision {
		t.Fatalf(
			"need separate gate receipts on combined merge, got %+v %s peer %+v",
			checks,
			log,
			w.flowOf(releaseSecondEpic).Releases,
		)
	}
	head := checks[0].Revision
	if !containsCommit(t, w.repo, first, head) || !containsCommit(t, w.repo, second, head) {
		t.Fatal("missing contribution")
	}
	for _, c := range checks {
		if err := w.s.SetNodeCheckGrant(ctx, c.ID, "grant-"+c.ID, "holder-"+c.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := w.runner.releaseLaunch(ctx, c); err != nil {
			t.Fatal(err)
		}
		w.endCheck(c.ID, 0, "verified "+head, "")
	}
	return head
}

func TestShipperOnePushTwoReceivers(t *testing.T) {
	w, origin, first, second := shippingPair(t)
	ctx := t.Context()
	ids := []string{runEpic, releaseSecondEpic}
	head := passShippingGates(t, w, ids, first, second)
	log := w.pass()

	if got := w.fakes.checks.calls; len(got) != 3 || got[2].Epic != runEpic || got[2].Revision != head {
		t.Fatalf("one publication expected: %+v %s %+v", got, log, w.flowOf(runEpic).Releases)
	}
	push := w.fakes.checks.calls[2]
	if _, err := w.runner.releaseLaunch(ctx, push); err != nil {
		t.Fatal(err)
	}
	execStoreFile(t, w.path, "UPDATE epics SET paused=1 WHERE id=$1", releaseSecondEpic)
	if _, err := w.runner.releaseLaunch(ctx, push); err == nil {
		t.Fatal("publication launched despite peer hold")
	}
	execStoreFile(t, w.path, "UPDATE epics SET paused=0 WHERE id=$1", releaseSecondEpic)
	carryPush(t, w, 2, head, 0)
	if got := nodeGit(t, origin, "rev-parse", "main"); got != head {
		t.Fatalf("unexpected destination %s", got)
	}
	for _, id := range ids {
		flow := w.flowOf(id)
		steps := releaseRunsOf(flow.Releases, store.ReleasePartStep)
		if flow.Epic.Phase != "released" || len(steps) != 1 || !steps[0].Passed || steps[0].Head != head ||
			steps[0].Evidence == "" {
			t.Fatalf("lost attribution %s %s %+v %s", id, flow.Epic.Phase, steps, w.logs)
		}
		for _, after := range []bool{false, true} {
			if !slices.ContainsFunc(
				w.ledger.requests,
				func(r ReleaseRequest) bool { return r.Change == id && r.Candidate == head && r.AfterRelease == after },
			) {
				t.Fatalf("missing proof for %s after=%t", id, after)
			}
		}
	}
	if len(w.fakes.checks.calls) != 3 {
		t.Fatal("repeated the shared effect")
	}
}

func TestShipperIncompatibleEffectsReopenChoice(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	if err := w.s.ReplaceReleaseSteps(
		t.Context(),
		releaseSecondEpic,
		[]store.EpicReleaseStep{pushMainStep()},
		releaseThen,
	); err != nil {
		t.Fatal(err)
	}
	w.pass()
	initial := w.fakes.steps.calls[0]
	w.endStep(
		initial.ID,
		"done",
		"done",
		map[string]any{"status": "done", "members": []string{runEpic, releaseSecondEpic}, "reason": "try combining"},
	)
	log := w.pass()
	if calls := w.fakes.steps.calls; len(calls) != 2 || calls[1].Role != "shipper" ||
		!strings.Contains(calls[1].Prompt, "incompatible") ||
		initial.ID == calls[1].ID {
		t.Fatalf("no fresh judgment after incompatible selection: %+v %s", calls, log)
	}
	if len(w.fakes.checks.calls) != 0 {
		t.Fatal("launched before selecting compatible effects")
	}
	w.endStep(
		w.fakes.steps.calls[1].ID,
		"done",
		"done",
		map[string]any{"status": "done", "members": []string{releaseSecondEpic}, "reason": "isolate second publisher"},
	)
	w.pass()
	if got := w.fakes.checks.calls; len(got) != 1 || got[0].Epic != releaseSecondEpic {
		t.Fatalf("isolation failed %+v %s", got, w.logs)
	}
}

// A controller may lose the result after the remote accepted the push.
// A later push must not cause this Change to integrate or push again.
func TestShipperReconcileNewerDestination(t *testing.T) {
	w := newReleaseWorld(t, nil)
	w.runner.ending = w.s
	origin := mergeRemote(t, w.repo)
	head := nodeEpicBranch(t, w.repo, "one.txt")
	w.createEpicOn(releaseFlow, head, runEpic, store.PhaseClean, pushMainStep())
	w.pass()
	if len(w.fakes.checks.calls) != 1 {
		t.Fatalf("no push: %s", w.logs)
	}
	push := w.fakes.checks.calls[0]
	if _, err := w.runner.releaseLaunch(t.Context(), push); err != nil {
		t.Fatal(err)
	}
	nodeGit(t, w.repo, "push", "-q", "origin", head+":refs/heads/main")
	newer := mergeOriginCommit(t, origin, "other.txt")
	if err := w.s.EndNodeCheck(
		t.Context(),
		push.ID,
		store.NodeCheckEnd{NotRun: store.LostAtRestart},
		runClock(),
	); err != nil {
		t.Fatal(err)
	}
	recovered, err := store.Open(t.Context(), w.path, storetest.NoSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := recovered.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	w.runner.store = recovered
	log := w.pass()
	effects := releaseRunsOf(w.flowOf(runEpic).Releases, store.ReleasePartStep)
	if len(w.fakes.steps.calls) != 0 || len(w.fakes.checks.calls) != 1 || len(effects) != 1 || !effects[0].Passed ||
		!strings.Contains(effects[0].Evidence, newer) ||
		effects[0].Head != head ||
		w.flowOf(runEpic).Epic.Phase != "released" {
		t.Fatalf("lost push not reconciled: %+v %s %+v", effects, log, w.flowOf(runEpic).Releases)
	}
	if got := nodeGit(t, origin, "rev-parse", "main"); got != newer {
		t.Fatalf("rewound %s", got)
	}
}

func TestShipperTargetMovedDuringGroupGates(t *testing.T) {
	t.Parallel()
	w, origin, first, second := shippingPair(t)
	ids := []string{runEpic, releaseSecondEpic}
	head := passShippingGates(t, w, ids, first, second)
	neighbor := mergeOriginCommit(t, origin, "neighbor.txt")
	log := w.pass()
	calls := w.fakes.steps.calls
	if len(calls) != 2 || calls[1].Role != "shipper" || !strings.Contains(calls[1].Prompt, neighbor) ||
		!strings.Contains(calls[1].Prompt, "moved") ||
		len(w.fakes.checks.calls) != 2 {
		t.Fatalf("did not reconsider group %+v %s", calls, log)
	}
	for _, id := range ids {
		flow := w.flowOf(id)
		if flow.Runs[0].Revision != "" || len(releaseRunsOf(flow.Releases, store.ReleasePartVerify)) != 1 {
			t.Fatalf("%s retained stale merge %s: %+v", id, head, flow.Releases)
		}
	}
}

func TestShipperInstructionFencesQueuedEffect(t *testing.T) {
	t.Parallel()
	w := newKindWorld(t, nil, pushMainStep())
	var note string
	w.pass()
	check := w.fakes.checks.calls[0]
	note = "Group this release with the interface."
	if err := w.s.SetShippingInstruction(
		t.Context(),
		runEpic,
		note,
		time.Time{},
		store.Maker{By: store.MakerOwner},
		runClock(),
	); err != nil {
		t.Fatal(err)
	}
	if _, err := w.runner.releaseLaunch(t.Context(), check); err == nil {
		t.Fatal("ignored owner instruction while queued")
	}
}

func TestShipperWaitDeadlineAndInstructions(t *testing.T) {
	t.Parallel()
	for _, event := range []string{"deadline", "owner", "arrival"} {
		t.Run(event, func(t *testing.T) {
			t.Parallel()
			w := twoReleaseWorld(t)
			var note string
			now := runClock()
			w.runner.now = func() time.Time { return now }
			var fire func()
			w.runner.afterFunc = func(_ time.Duration, f func()) { fire = f }
			w.pass()
			first := w.fakes.steps.calls[0]
			w.endStep(
				first.ID,
				"done",
				"done",
				map[string]any{
					"status":     "done",
					"members":    []string{},
					"reason":     "wait for shared interface",
					"reconsider": now.Add(time.Hour).Unix(),
				},
			)
			w.pass()
			if fire == nil {
				t.Fatal("no reconsideration deadline")
			}
			switch event {
			case "deadline":
				now = now.Add(time.Hour)
				fire()
				if !slices.Contains(w.runner.takeWoken(), first.Epic) {
					t.Fatal("no deadline wake")
				}
			case "owner":
				note = "expedite this Change"
				if err := w.s.SetShippingInstruction(
					t.Context(),
					runEpic,
					note,
					time.Time{},
					store.Maker{By: store.MakerOwner},
					runClock(),
				); err != nil {
					t.Fatal(err)
				}
			case "arrival":
				w.createEpic("orrery-1a2b3c4/another", store.PhaseClean, tagStep())
			}
			w.pass()
			calls := w.fakes.steps.calls
			if len(calls) != 2 || calls[1].ID == first.ID || !strings.Contains(calls[1].Prompt, note) {
				t.Fatalf("no fresh choice %+v", calls)
			}
		})
	}
}

func TestShipperSerializesSeparateCheckouts(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"shared origin", "shared deployment", "independent"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			w := newReleaseWorld(t, nil)
			origin := mergeRemote(t, w.repo)
			nodeEpicBranch(t, w.repo, "one")
			first, second := pushMainStep(), pushMainStep()
			if mode == "shared deployment" {
				first = sourceCommand("deploy")
				second = first
			}
			w.createEpic(runEpic, store.PhaseClean, first)
			w.pass()
			if len(w.fakes.checks.calls) != 1 {
				t.Fatalf("no first effect %s", w.logs)
			}
			w.repo = mergeRepo(t)
			if mode == "shared origin" {
				nodeGit(t, w.repo, "remote", "add", "origin", origin)
			} else {
				mergeRemote(t, w.repo)
			}
			nodeEpicBranch(t, w.repo, "two")
			nodeGit(t, w.repo, "branch", "-m", nodeBranchName, releaseSecondBranch)
			w.createEpic(releaseSecondEpic, store.PhaseClean, second)
			log := w.pass()
			if mode == "independent" {
				if len(w.fakes.checks.calls) != 2 {
					t.Fatalf("independent target blocked: %s", log)
				}
			} else if len(w.fakes.checks.calls) != 1 || w.flowOf(releaseSecondEpic).Runs[0].Result != "" {
				t.Fatalf("overlapped publication: %s %+v", log, w.fakes.checks.calls)
			}
		})
	}
}

func TestShipperDoesNotDriveUnrelatedReleases(t *testing.T) {
	t.Parallel()
	w := newKindWorld(t, nil, pushMainStep())
	w.pass()
	w.repo = mergeRepo(t)
	w.createEpic(releaseSecondEpic, store.PhaseClean, tagStep())
	if got := w.runner.openWoken(
		t.Context(),
		[]string{releaseSecondEpic},
	); len(got) != 1 ||
		got[0].ID != releaseSecondEpic {
		t.Fatalf("unrelated release woke on another checkout")
	}
}

func TestShipperDestinationSwapBeforeLaunch(t *testing.T) {
	t.Parallel()
	w := newKindWorld(t, nil, pushMainStep())
	w.pass()
	other := t.TempDir()
	nodeGit(t, w.repo, "clone", "--bare", w.repo, other)
	nodeGit(t, other, "symbolic-ref", "HEAD", "refs/heads/main")
	nodeGit(t, w.repo, "remote", "set-url", "origin", other)
	if _, err := w.runner.releaseLaunch(t.Context(), w.fakes.checks.calls[0]); err == nil {
		t.Fatal("same commit on a different destination accepted")
	}
}

func TestShipperSelectsAnotherCheckout(t *testing.T) {
	t.Parallel()
	w := newReleaseWorld(t, nil)
	paths := make(map[string]string)
	for _, id := range []string{runEpic, releaseSecondEpic} {
		if id == releaseSecondEpic {
			w.repo = mergeRepo(t)
		}
		paths[id] = w.repo
		mergeRemote(t, w.repo)
		nodeEpicBranch(t, w.repo, "file")
		if id == releaseSecondEpic {
			nodeGit(t, w.repo, "branch", "-m", nodeBranchName, releaseSecondBranch)
		}
		w.createEpic(id, store.PhaseClean, sourceCommand("deploy"))
	}
	log := w.pass()
	if len(w.fakes.steps.calls) != 1 {
		t.Fatalf("want one decision: %s", log)
	}
	call := w.fakes.steps.calls[0]
	other := runEpic
	if call.Epic == runEpic {
		other = releaseSecondEpic
	}
	w.endStep(
		call.ID,
		"done",
		"done",
		map[string]any{"status": "done", "members": []string{other}, "reason": "unblock critical dependency"},
	)
	log = w.pass()
	if len(w.fakes.checks.calls) != 1 || w.fakes.checks.calls[0].Epic != other {
		t.Fatalf("not dispatched to chosen checkout %s: %s %+v", paths[other], log, w.flowOf(call.Epic).Releases)
	}
}

func TestShipperRecentReleaseAndFleet(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	for host, build := range map[string]string{"a": "prior-running", "b": "current-running"} {
		raw, err := proto.Marshal(&fleetv1.Heartbeat{Build: build})
		if err != nil {
			t.Fatal(err)
		}
		if err = w.s.SaveHostReport(t.Context(), host, runClock(), raw); err != nil {
			t.Fatal(err)
		}
	}
	const earlier = "orrery-1a2b3c4/earlier"
	w.createEpic(earlier, "released", pushMainStep())
	execStoreFile(
		t,
		w.path,
		"UPDATE epics SET release_tag='v1.3.5',landing=$1 WHERE id=$2",
		runClock().Unix()-50,
		earlier,
	)
	log := w.pass()
	if len(w.fakes.steps.calls) != 1 {
		t.Fatalf("want one fresh decision %s", log)
	}
	for _, fact := range []string{"prior-running", "current-running", "v1.3.5", earlier} {
		if !strings.Contains(w.fakes.steps.calls[0].Prompt, fact) {
			t.Fatalf("missing %q", fact)
		}
	}
}

func TestShipperGroupRestartBeforeTag(t *testing.T) {
	for _, steer := range []bool{false, true} {
		name := "original direction"
		if steer {
			name = "changed direction in flight"
		}
		t.Run(name, func(t *testing.T) { restartGroupBeforeTag(t, steer) })
	}
}

func restartGroupBeforeTag(t *testing.T, steer bool) {
	t.Helper()
	w, origin, first, second := shippingPair(t, tagKindStep())
	ids := []string{releaseSecondEpic, runEpic}
	head := passShippingGates(t, w, ids, first, second)
	w.pass()
	push := w.fakes.checks.calls[2]
	if _, err := w.runner.releaseLaunch(t.Context(), push); err != nil {
		t.Fatal(err)
	}
	if steer {
		owner := store.Maker{By: store.MakerOwner}
		if err := w.s.SetShippingInstruction(
			t.Context(),
			ids[1],
			"prioritize this",
			time.Time{},
			owner,
			runClock(),
		); err != nil {
			t.Fatal(err)
		}
	}
	nodeGit(t, w.repo, "push", "-q", "origin", head+":refs/heads/main")
	if err := w.s.EndNodeCheck(
		t.Context(),
		push.ID,
		store.NodeCheckEnd{NotRun: store.LostAtRestart},
		runClock(),
	); err != nil {
		t.Fatal(err)
	}
	recovered, err := store.Open(t.Context(), w.path, storetest.NoSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := recovered.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	w.fakes = newNodeFakes(recovered)
	cfg := nodeConfig(recovered, w.fakes)
	cfg.StateDir, cfg.Getenv, cfg.Ending = w.state, releaseRoles(t), recovered
	next := New(cfg)
	next.proofStages = w.runner.proofStages
	w.runner = next
	w.pass()
	if len(w.fakes.steps.calls) != 0 || len(w.fakes.checks.calls) != 1 {
		t.Fatalf("want only tag after restart, got %+v %+v", w.fakes.checks.calls, w.fakes.steps.calls)
	}
	tag := w.fakes.checks.calls[0]
	if tag.Epic != ids[0] || tag.Revision != head || tag.Argv[2] != "tag" {
		t.Fatalf("wrong tag %+v", tag)
	}
	if _, err = w.runner.releaseLaunch(t.Context(), tag); err != nil {
		t.Fatal(err)
	}
	nodeGit(t, origin, "tag", "-a", "v1.2.3", "-m", "published", head)
	dir := t.TempDir()
	nodeGit(t, w.repo, "worktree", "add", "-q", "--detach", dir, head)
	t.Chdir(dir)
	var stdout, stderr bytes.Buffer
	if code := releasestep.Main(t.Context(), tag.Argv[2:], &stdout, &stderr); code != 0 {
		t.Fatalf("recover tag: %s", &stderr)
	}
	w.endCheck(tag.ID, 0, stdout.String(), stderr.String())
	w.pass()
	for _, id := range ids {
		flow := w.flowOf(id)
		runs := releaseRunsOf(flow.Releases, store.ReleasePartStep)
		if steer && len(runs) > 0 && !strings.Contains(runs[0].Evidence, "instruction") {
			t.Fatal("lost push receipt should explain the changed timing instruction")
		}
		if flow.Epic.ReleaseTag != "v1.2.3" || len(runs) != 2 || !strings.Contains(runs[0].Evidence, "Reconciled") ||
			!runs[1].Passed ||
			flow.Epic.Phase != "released" {
			t.Fatalf("lost group effects %s %s %q %+v", id, flow.Epic.Phase, flow.Epic.ReleaseTag, runs)
		}
	}
}

func TestShipperReopensWaitOnChangedDestination(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	w.pass()
	first := w.fakes.steps.calls[0]
	w.endStep(
		first.ID,
		"done",
		"done",
		map[string]any{
			"status":     "done",
			"members":    []string{},
			"reason":     "await moved dependency",
			"reconsider": runClock().Add(time.Hour).Unix(),
		},
	)
	w.pass()
	head := mergeOriginCommit(t, nodeGit(t, w.repo, "remote", "get-url", "origin"), "dependency")
	w.runner.Wake([]string{first.Epic})
	log := w.pass()
	if got := w.fakes.steps.calls; len(got) != 2 || got[1].ID == first.ID || !strings.Contains(got[1].Prompt, head) {
		t.Fatalf("stale wait across destination event %s", log)
	}
}

func TestShipperCombinedReviewEvidence(t *testing.T) {
	t.Parallel()
	w, _, first, second := shippingPair(t)
	ids := []string{runEpic, releaseSecondEpic}
	head := passShippingGates(t, w, ids, first, second)
	w.pass()
	ctx := t.Context()
	for _, id := range ids {
		flow := w.flowOf(id)
		run := flow.Runs[0]
		spec, err := w.runner.mergeAgreement(ctx, flow.Epic)
		if err != nil {
			t.Fatal(err)
		}
		sel, err := flow.ReleaseSelection(run.Path, run.Attempt, run.Round, run.Mark)
		if err != nil {
			t.Fatal(err)
		}
		spec.Node, spec.Round, spec.Generation = run.Path, run.Round, run.Mark
		spec.Attempt, spec.InputDigest, spec.Candidate = run.Attempt, sel.Digest, head
		checks, err := MergeGateEvidence(ctx, w.runner.hosts, flow, run, spec)
		if err != nil || len(checks) != 1 || checks[0].Epic != id || checks[0].Revision != head {
			t.Fatalf("missing combined review evidence for %s: %v %+v", id, err, checks)
		}
		flow.Checks = nil
		if _, err = MergeGateEvidence(ctx, w.runner.hosts, flow, run, spec); err == nil {
			t.Fatalf("accepted missing gate for %s", id)
		}
	}
}
