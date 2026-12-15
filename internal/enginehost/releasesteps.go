package enginehost

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

// releaseStepArgv reports whether argv is the argv that carries out a release step (releasestep.Argv): the orrery
// binary of the host the step runs on, then `release-step`. A gate with that argv is a release step's check.
func releaseStepArgv(argv []string) bool {
	return len(argv) >= 2 && argv[0] == hostexec.Orrery && argv[1] == releasestep.Command
}

// ProcessRunKind returns the kind a gate that requests kind and runs argv is recorded as in the process runs: a release
// step for a release step's argv, and otherwise kind. It is the kind of the run a gate's normal run time is read from.
func ProcessRunKind(kind grants.Kind, argv []string) string {
	if releaseStepArgv(argv) {
		return store.ProcessRunReleaseStep
	}
	return string(kind)
}

// storeReleaseStep returns the stored form of a contract's release step: its text, target and undo, and its kind with
// the kind's parameters.
func storeReleaseStep(step *v1.EpicReleaseStep) store.EpicReleaseStep {
	params := step.GetParams()
	return store.EpicReleaseStep{
		Step: step.GetStep(), Target: step.GetTarget(), Undo: step.GetUndo(), Kind: step.GetKind(),
		Params: releasestep.Params{
			Branch: params.GetBranch(), Prefix: params.GetPrefix(), Run: params.GetRun(), Check: params.GetCheck(),
			On: params.GetOn(), Limit: params.GetLimit(),
		},
	}
}

// releaseStepMessage returns the contract form of a stored release step. A step that sets no parameter, which every step
// with no kind is, carries no params message.
func releaseStepMessage(step store.EpicReleaseStep) *v1.EpicReleaseStep {
	message := &v1.EpicReleaseStep{Step: step.Step, Target: step.Target, Undo: step.Undo, Kind: step.Kind}
	params := step.Params
	if params.Branch != "" || params.Prefix != "" || len(params.Run) > 0 || len(params.Check) > 0 || params.On != "" ||
		params.Limit != 0 {
		message.Params = &v1.EpicReleaseParams{
			Branch: params.Branch, Prefix: params.Prefix, Run: params.Run, Check: params.Check, On: params.On,
			Limit: params.Limit,
		}
	}
	return message
}

// SetReleaseFence connects the interpreter before checks start or resume.
// Only the live release owner can supply the expected push target.
func (n *NodeChecks) SetReleaseFence(f func(context.Context, store.NodeCheck) (string, error)) {
	n.releaseFence = f
}

// prepareCheck reconstructs the same envelope on a fresh run and any
// post-restart retry. Neither the model's argv nor the controller flag is a
// release credential. Use the release run's immutable work ID and verify its
// entire invocation against the stored step before exposing that context.
func (n *NodeChecks) prepareCheck(ctx context.Context, gate *gateRun, check store.NodeCheck) error {
	if releaseStepArgv(check.Argv) && check.Step == "" && check.Gate == "" && n.releaseFence != nil {
		gate.releaseFence = func(ctx context.Context) (string, error) { return n.releaseFence(ctx, check) }
	}
	ruled := FleetRuled(n.pools)
	if check.Step != "" {
		sandbox, err := n.sandboxOf(ctx, gate.Host, gate.Dir, check)
		if err != nil {
			if !ruled {
				return err
			}
			gate.work.invalid = true
		} else {
			gate.Argv = testRunSandboxArgv(sandbox)
			gate.work.sandbox = &sandbox
		}
	}
	if !ruled {
		return nil
	}
	gate.work.check = &check
	if check.Step != "" || check.Gate != "" || check.Path == "" {
		return nil
	}
	reader, ok := n.store.(interface {
		EpicFlow(context.Context, string) (store.EpicFlow, error)
	})
	if !ok {
		gate.work.invalid = true
		return nil
	}
	flow, err := reader.EpicFlow(ctx, check.Epic)
	gate.work.invalid = err != nil
	if !gate.work.invalid {
		gate.work.identifyNode(flow)
	}
	return nil
}

func (w *managedWork) identifyNode(flow store.EpicFlow) {
	check := w.check
	for _, a := range flow.Epic.Amendments {
		if a.ReproCheck == check.ID {
			w.original = &store.EvidenceRun{ID: a.RedRun, Epic: a.Epic}
			w.invalid = a.RedRun == ""
			return
		}
	}
	workflow := false
	for _, run := range flow.Runs {
		if run.Path != check.Path {
			continue
		}
		workflow = true
		switch run.Kind {
		case "release":
			w.identifyRelease(flow, run)
		case "integrate":
			w.identifyReproduction(flow, run)
		}
	}
	if workflow {
		return
	}
	// The build runner's reproduction is a direct check at the task path,
	// not an integrate node. ProofRed includes the additional proof position.
	for _, task := range flow.Epic.Tasks {
		if check.Path == fmt.Sprintf("T%d", task.Seq) {
			w.original = task.ProofRed()
			w.invalid = w.original == nil
			return
		}
	}
}

func (w *managedWork) identifyRelease(flow store.EpicFlow, run store.NodeRun) {
	check := w.check
	for i, step := range flow.Epic.ReleaseSteps {
		if !w.matchesWork(
			flow.Checks,
			func(k int) string { return store.ReleaseStepRunID(run, flow.Releases, int64(i+1), k) },
		) {
			continue
		}
		argv := releasestep.Argv(step.Kind, step.Params, check.Revision, flow.Epic.Title)
		controller := releasestep.OnController(step.Kind, step.Params)
		field, _ := releasestep.Problem(step.Kind, step.Params)
		limit := int64(releasestep.Limit(step.Kind, step.Params) / time.Second)
		if field != "" || step.Kind == "" || controller != check.OnController || limit != check.Limit ||
			!slices.Equal(argv, check.Argv) {
			w.invalid = true
			return
		}
		w.release = &step
		return
	}
}

func (w *managedWork) identifyReproduction(flow store.EpicFlow, run store.NodeRun) {
	for _, req := range flow.Epic.Requirements {
		if !w.matchesWork(flow.Checks, func(k int) string {
			return store.NodeWorkID(run.ID, run.Attempt, "repro "+req.ID+strings.Repeat(" rerun", k))
		}) {
			continue
		}
		for _, red := range flow.Evidence {
			if red.Item == req.ID && red.Revision == flow.Epic.Base && red.Phase == evidence.PhaseRed &&
				red.State == "ended" {
				w.original = &red
			}
		}
		w.invalid = w.original == nil
		return
	}
}

// A rerun exists only after the preceding work was stored.
func (w *managedWork) matchesWork(checks []store.NodeCheck, id func(int) string) bool {
	for k := 0; ; k++ {
		work := id(k)
		if work == w.check.ID {
			return true
		}
		if !slices.ContainsFunc(checks, func(row store.NodeCheck) bool { return row.ID == work }) {
			return false
		}
	}
}

// verifyRelease accepts only the running generation and the stored step,
// including the postcondition and target encoded in its launch wrapper.
func (w *managedWork) verifyRelease(flow store.EpicFlow, inv FleetInvocation, out *FleetProvenance) error {
	step := w.release
	if !sameRelease(inv.Release, step) ||
		flow.Epic.Phase != store.PhaseReleasing ||
		!passedCandidate(flow.Releases, inv.Revision) ||
		!slices.Equal(inv.Launch, w.check.Argv) {
		return ErrFleetRoute
	}
	if step.Source != store.ReleaseSourceContract && step.Source != store.ReleaseSourceProject {
		return ErrFleetRoute
	}
	argv := w.check.Argv
	if step.Kind == releasestep.KindCommand {
		argv = step.Params.Run
	}
	if !slices.Equal(argv, inv.Argv) {
		return ErrFleetRoute
	}
	proof := w.runningRelease(flow)
	if proof == nil || inv.Material.Release != nil && *inv.Material.Release != *proof {
		return ErrFleetRoute
	}
	out.Verified.Release = proof
	out.Privileged = step.Kind == releasestep.KindPushMain || step.Kind == releasestep.KindTag ||
		releasestep.OnController(step.Kind, step.Params)
	return nil
}

func (w *managedWork) runningRelease(flow store.EpicFlow) *store.ReleaseProof {
	for _, run := range flow.Runs {
		if run.Kind != "release" || run.Path != w.check.Path || run.State != store.NodeRunning {
			continue
		}
		for i, proof := range store.ReleaseProofs(flow) {
			if proof.State != store.ReleaseRunning ||
				!w.matchesWork(
					flow.Checks,
					func(k int) string { return store.ReleaseStepRunID(run, flow.Releases, int64(i+1), k) },
				) {
				continue
			}
			return &proof
		}
	}
	return nil
}

func sameRelease(offered, stored *store.EpicReleaseStep) bool {
	return offered != nil && offered.Source == stored.Source &&
		proto.Equal(releaseStepMessage(*offered), releaseStepMessage(*stored))
}

// Use the same candidate history as the release interpreter. The epic's
// earlier integration candidate need not be the head that passed release.
func passedCandidate(runs []store.ReleaseRun, revision string) bool {
	replanned := store.LastReplan(runs)
	for _, run := range slices.Backward(runs) {
		if run.Part == store.ReleasePartCandidate && run.Passed && run.Attempt > replanned {
			return revision != "" && run.Head == revision
		}
	}
	return false
}
