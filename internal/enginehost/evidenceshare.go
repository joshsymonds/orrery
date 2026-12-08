package enginehost

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// captureLineStore is what a capture's line is read with: the host its epic is stored on, and the runs its briefs name.
// *store.Store satisfies it.
type captureLineStore interface {
	EpicHost(ctx context.Context, epic string) (string, error)
	EvidenceRun(ctx context.Context, id string) (store.EvidenceRun, error)
}

// captureLister is what ListCaptures reads with: the captures at a commit, the gatherer a step is, and the lines of those
// captures. The store of an Evidence is one, since *store.Store is.
type captureLister interface {
	captureLineStore
	CapturesAt(ctx context.Context, repository, commit string) ([]store.Capture, error)
	EvidenceGathererOf(ctx context.Context, step string) (store.EvidenceGatherer, bool, error)
}

// worktreeKey names the worktree a capture runs in: the commit's worktree on the host the capture runs on (see captureHosts).
type worktreeKey struct {
	host, repository, commit string
}

// ListCaptures returns the line of each capture at commit, from every epic, oldest first, for the caller session. A
// caller that is not the running gatherer of an epic is refused, and so is a commit that does not resolve in the
// repository of that epic on its host. Both refusals match ErrCapturesRefused. Each line is rendered by renderCaptureLines.
func (e *Evidence) ListCaptures(ctx context.Context, caller, commit string) ([]string, error) {
	if e.briefs == nil {
		return nil, fmt.Errorf("list captures: no briefs store: %w", errors.ErrUnsupported)
	}
	lister, ok := e.store.(captureLister)
	if !ok {
		return nil, fmt.Errorf("list captures: store reads no captures: %w", errors.ErrUnsupported)
	}
	gatherer, recorded, err := lister.EvidenceGathererOf(ctx, caller)
	if err != nil {
		return nil, fmt.Errorf("list captures: gatherer of step %s: %w", caller, err)
	}
	if !recorded {
		return nil, capturesRefused(fmt.Sprintf("caller %s is no evidence gatherer", caller))
	}
	running, found, err := e.briefs.RunningEvidenceGatherer(ctx, gatherer.Epic)
	if err != nil {
		return nil, fmt.Errorf("list captures: gatherer of epic %s: %w", gatherer.Epic, err)
	}
	if !found || running.Step != caller {
		return nil, capturesRefused(
			fmt.Sprintf("caller %s is not the running gatherer of epic %s", caller, gatherer.Epic),
		)
	}
	row, err := e.store.Epic(ctx, gatherer.Epic)
	if err != nil {
		return nil, fmt.Errorf("list captures: epic %s: %w", gatherer.Epic, err)
	}
	host, err := hostOfEpic(ctx, e.store, e.hosts, gatherer.Epic)
	if err != nil {
		return nil, fmt.Errorf("list captures: %w", err)
	}
	resolved, err := stepGitResolve(ctx, host, row.Repository, commit)
	if err != nil {
		return nil, fmt.Errorf(
			"%w: commit %q does not resolve in epic %s: %w", ErrCapturesRefused, commit, gatherer.Epic, err,
		)
	}
	captures, err := lister.CapturesAt(ctx, row.Repository, resolved)
	if err != nil {
		return nil, fmt.Errorf("list captures at %s: %w", resolved, err)
	}
	return renderCaptureLines(ctx, lister, captures)
}

// capturesRefused returns the refusal of a list request for reason, which matches ErrCapturesRefused.
func capturesRefused(reason string) error {
	return fmt.Errorf("%w: %s", ErrCapturesRefused, reason)
}

// renderCaptureLines returns the line of each of captures, in the order given. A line gives the capture's id, its epic,
// argv, runner and the files it keeps, its state (see captureStates), and the briefs it answers, each with its epic, item
// and phase. st reads the hosts of the captures' epics and the briefs they name.
func renderCaptureLines(ctx context.Context, st captureLineStore, captures []store.Capture) ([]string, error) {
	hosts, err := captureHosts(ctx, st, captures)
	if err != nil {
		return nil, err
	}
	states := captureStates(captures, hosts)
	lines := make([]string, 0, len(captures))
	for i, capture := range captures {
		var answers []string
		answers, err = briefAnswers(ctx, st, capture)
		if err != nil {
			return nil, err
		}
		lines = append(lines, fmt.Sprintf(
			"%s: epic %s, argv %s, runner %s, files %s, %s, answers %s",
			capture.ID, capture.Epic, argvText(capture.Argv), capture.Runner, listOrNone(capture.Files), states[i],
			listOrNone(answers),
		))
	}
	return lines, nil
}

// briefAnswers returns each brief capture answers, in the order it names them, as the brief with its epic, item and phase.
func briefAnswers(ctx context.Context, st captureLineStore, capture store.Capture) ([]string, error) {
	answers := make([]string, 0, len(capture.Briefs))
	for _, id := range capture.Briefs {
		run, err := st.EvidenceRun(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("brief %s of capture %s: %w", id, capture.ID, err)
		}
		answers = append(answers, fmt.Sprintf("%s (epic %s, item %s, phase %s)", run.ID, run.Epic, run.Item, run.Phase))
	}
	return answers, nil
}

// captureHosts returns the name of the host each of captures runs on, in the order of captures: its Host when it is set, and
// otherwise the host its epic is stored on. Each epic is read once.
func captureHosts(ctx context.Context, st captureLineStore, captures []store.Capture) ([]string, error) {
	byEpic := map[string]string{}
	hosts := make([]string, len(captures))
	for i, capture := range captures {
		if capture.Host != "" {
			hosts[i] = capture.Host
			continue
		}
		host, ok := byEpic[capture.Epic]
		if !ok {
			var err error
			host, err = st.EpicHost(ctx, capture.Epic)
			if err != nil {
				return nil, fmt.Errorf("host of epic %s: %w", capture.Epic, err)
			}
			byEpic[capture.Epic] = host
		}
		hosts[i] = host
	}
	return hosts, nil
}

// captureStates returns the state of each of captures, in order. hosts[i] is the host the epic of captures[i] is stored on.
// An ended capture is ended at its end, with its exit, whether it timed out, and its not-captured reason when it has one.
// Running captures of one host, repository and commit share one worktree and take turns in it. Their queue holds the granted
// captures first, then the ungranted ones, each in stored order. A granted capture is running since its grant started, or
// since it was created when it has no start. The first ungranted capture of the queue waits for a gate member, and each later
// one is queued behind the capture just before it in the queue.
func captureStates(captures []store.Capture, hosts []string) []string {
	states := make([]string, len(captures))
	worktrees := map[worktreeKey][]int{}
	for i, capture := range captures {
		if !capture.Ended.IsZero() {
			states[i] = endedState(capture)
			continue
		}
		key := worktreeKey{host: hosts[i], repository: capture.Repository, commit: capture.Commit}
		worktrees[key] = append(worktrees[key], i)
	}
	for _, running := range worktrees {
		queue := queueOf(captures, running)
		for pos, i := range queue {
			states[i] = queuedState(captures, queue, pos)
		}
	}
	return states
}

// queueOf returns the running captures of one worktree, given by their indexes in captures, in queue order: the granted ones
// first, then the ungranted ones, each in stored order.
func queueOf(captures []store.Capture, running []int) []int {
	queue := make([]int, 0, len(running))
	for _, i := range running {
		if captures[i].Grant != "" {
			queue = append(queue, i)
		}
	}
	for _, i := range running {
		if captures[i].Grant == "" {
			queue = append(queue, i)
		}
	}
	return queue
}

// queuedState returns the state of the running capture at pos in queue, the queue of its worktree (see queueOf): running since
// its grant started when it holds a grant, waiting for a gate member when it heads an ungranted queue, and queued behind the
// capture just before it otherwise.
func queuedState(captures []store.Capture, queue []int, pos int) string {
	capture := captures[queue[pos]]
	switch {
	case capture.Grant != "":
		since := capture.Started
		if since.IsZero() {
			since = capture.Created
		}
		return "running since " + since.UTC().Format(time.RFC3339)
	case pos == 0:
		return "waiting for a gate member"
	default:
		return "queued behind capture " + captures[queue[pos-1]].ID + " for the commit's worktree"
	}
}

// endedState returns the state of an ended capture: when it ended, its exit, whether it timed out, and its not-captured
// reason when it has one.
func endedState(capture store.Capture) string {
	state := fmt.Sprintf(
		"ended at %s, exit %d, timed out %t",
		capture.Ended.UTC().Format(time.RFC3339), capture.Exit, capture.TimedOut,
	)
	if capture.NotCaptured != "" {
		state += ", not captured: " + capture.NotCaptured
	}
	return state
}
