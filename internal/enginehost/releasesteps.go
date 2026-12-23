package enginehost

import (
	"context"
	"fmt"

	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/kinds"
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
	if err := n.setCheckFence(gate, check); err != nil {
		return err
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
		case "integrate", store.TakeMainKind:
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
	matches := func(ref string) bool {
		return w.matchesWork(flow.Checks, func(k int) string {
			return store.NodeWorkID(run.ID, run.Attempt, "repro "+ref+strings.Repeat(" rerun", k))
		})
	}
	for _, req := range flow.Epic.Requirements {
		if !matches(req.ID) {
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
	// A supplementary overlay reproduces a node check, whose fleet key is a gate.
	for _, task := range kinds.Comparisons(flow.Epic).Tasks {
		for pos := range 1 + len(task.AdditionalEvidence) {
			if matches(kinds.ComparisonRef(task.Seq, pos)) {
				red := store.OrdinaryBaseline(flow.Checks, task)[pos]
				w.invalid = red.ID == "" || red.Epic != w.check.Epic || red.TimedOut ||
					red.Limit != w.check.Limit || !slices.Equal(red.Argv, w.check.Argv)
				w.baseline = &red
				return
			}
		}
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

const gitNoOptionalLocks = "--no-optional-locks"

// verifyMergeCheckout runs after admission, including on a recovered launch.
// A fresh detached checkout should have no local inputs, even ignored ones.
func verifyMergeCheckout(ctx context.Context, plan gatePlan, revision string) error {
	head, err := stepGitResolve(ctx, plan.host, plan.workdir, "HEAD")
	if err != nil {
		return fmt.Errorf("merge gate HEAD: %w", err)
	}
	if head != revision {
		return fmt.Errorf("merge gate HEAD %s differs from %s", head, revision)
	}
	dirty, err := stepGit(
		ctx,
		plan.host,
		plan.workdir,
		gitNoOptionalLocks,
		"status",
		"--porcelain=v1",
		"-z",
		"--untracked-files=all",
		"--ignored",
		"--ignore-submodules=none",
	)
	if err != nil {
		return fmt.Errorf("merge gate checkout: %w", err)
	}
	if dirty != "" {
		return fmt.Errorf("merge gate checkout at %s changed before launch", revision)
	}
	return nil
}

// mergeCheckout is the detached worktree NodeChecks adds for one merge check
// under its own state directory. launched records that an attempt passed the
// launch fence there, so ignored output found later is that attempt's.
type mergeCheckout struct {
	path, repo string
	launched   bool
}

// On recovery only a confirmed stop establishes a previous attempt here.
// An old grant alone cannot authorize cleanup or another launch.
func (c *mergeCheckout) noteLaunch(dir string) {
	if c != nil && c.path == dir {
		c.launched = true
	}
}

// readyMergeCheckout runs after the release fence authorizes a launch. On a
// relaunch in the same dedicated checkout it removes exactly the entries the
// repository ignores, and only when the registered linked worktree is at
// revision with nothing else changed. Anything else is left as it is and
// refused. A first launch, or one in another directory, is left to
// verifyMergeCheckout.
func readyMergeCheckout(ctx context.Context, checkout *mergeCheckout, plan gatePlan, revision string) error {
	if checkout == nil || !checkout.launched || plan.workdir != checkout.path {
		return nil
	}
	leftover, err := InspectWorktreePath(ctx, plan.host, checkout.repo, checkout.path)
	if err != nil {
		return fmt.Errorf("merge gate relaunch: %w", err)
	}
	if leftover != WorktreeLeftoverSound {
		return fmt.Errorf("merge gate relaunch: %s is %s, not its worktree", checkout.path, leftover)
	}
	if err = checkWritingWorkspace(ctx, plan.host, checkout.path); err != nil {
		return fmt.Errorf("merge gate relaunch: %w", err)
	}
	head, err := stepGitResolve(ctx, plan.host, checkout.path, "HEAD")
	if err != nil {
		return fmt.Errorf("merge gate HEAD: %w", err)
	}
	if head != revision {
		return fmt.Errorf("merge gate HEAD %s differs from %s; checkout left as it is", head, revision)
	}
	ignored, err := mergeCheckoutIgnored(ctx, plan.host, checkout.path, revision)
	if err != nil || len(ignored) == 0 {
		return err
	}
	if _, err = plan.host.Git(ctx, hostexec.GitCall{
		Dir:  checkout.path,
		Args: append([]string{"clean", "-f", "-d", "-X", "--"}, ignored...),
		Env:  []string{"GIT_LITERAL_PATHSPECS=1"},
	}); err != nil {
		return fmt.Errorf("merge gate checkout: remove ignored output of the stopped attempt: %w", err)
	}
	return nil
}

// mergeCheckoutIgnored lists the ignored entries in dir, each wholly ignored
// directory once. Any other change refuses the relaunch.
func mergeCheckoutIgnored(ctx context.Context, host hostexec.Host, dir, revision string) ([]string, error) {
	status, err := host.Git(ctx, hostexec.GitCall{Dir: dir, Args: []string{
		gitNoOptionalLocks,
		gitStatusCommand,
		"--porcelain=v1",
		"-z",
		"--untracked-files=normal",
		"--ignored=traditional",
		"--ignore-submodules=none",
	}})
	if err != nil {
		return nil, fmt.Errorf("merge gate checkout: %w", err)
	}
	var ignored []string
	for entry := range strings.SplitSeq(string(status), "\x00") {
		if entry == "" {
			continue
		}
		path, ok := strings.CutPrefix(entry, "!! ")
		if !ok {
			return nil, fmt.Errorf("merge gate checkout at %s changed beyond ignored output; left as it is", revision)
		}
		ignored = append(ignored, path)
	}
	return ignored, nil
}

func (n *NodeChecks) setCheckFence(gate *gateRun, check store.NodeCheck) error {
	merge := store.IsOrdinaryMergeCheck(check)
	if merge && (n.releaseFence == nil || check.Gate == "" || check.Step != "") {
		return fmt.Errorf("merge gate %s lacks a release fence", check.ID)
	}
	step := releaseStepArgv(check.Argv) && check.Step == "" && check.Gate == ""
	if merge || step && n.releaseFence != nil {
		gate.releaseFence = func(ctx context.Context) (string, error) { return n.releaseFence(ctx, check) }
	}
	return nil
}
