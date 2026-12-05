package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/joshsymonds/orrery/internal/closurejudge"
	"github.com/joshsymonds/orrery/internal/daemon"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/stamp"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/summary"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// verdictStore writes a closure verdict. *store.Store satisfies it.
type verdictStore interface {
	SetClosureVerdict(ctx context.Context, verdict store.ClosureVerdict, at time.Time) error
}

// paneKeyReader reads a pane's store id and change time, its @orrery_id and @orrery_changed options, from the tmux
// server of a transition.
type paneKeyReader func(ctx context.Context, server tmuxctl.Server, pane string) (id, changed string, err error)

// closureSite is what a closure check reads of a pane. key returns the pane's store id and change time. files is the
// file system the context stamp and the transcript are read through, and recent renders the transcript's recent text
// through it. The controller's own panes read the controller's files, and a remote pane reads its host's.
type closureSite struct {
	key    func(ctx context.Context) (id, changed string, err error)
	files  stamp.Files
	recent func(ctx context.Context, transcript, lastMessage string) (string, error)
}

// newClosureJudge returns the judge of closed conversations, which asks claude for each verdict under the per-context
// models.
func newClosureJudge(claude string, models map[string]string) *closurejudge.Judge {
	return closurejudge.New(enginehost.NewHaiku(enginehost.HaikuConfig{Claude: claude, Environ: os.Environ()}), models)
}

// attachVerdicts hands the relay the store its closure verdicts are written to, once the store opens. A nil store
// attaches nothing, so the closure checks store nothing.
func (r *relay) attachVerdicts(st *store.Store) {
	if st == nil {
		return
	}
	var writer verdictStore = st
	r.verdicts.Store(&writer)
}

// checkClosure starts the closure check of a transition to done in its own goroutine, and returns a channel that
// closes when the check ends. Any other transition starts nothing and returns nil.
func (r *relay) checkClosure(ctx context.Context, transition daemon.Transition) <-chan struct{} {
	if transition.To != protocol.StateDone {
		return nil
	}
	return r.startClosure(ctx, func(ctx context.Context) {
		r.judgeClosure(ctx, transition, r.localSite(transition))
	})
}

// startClosure runs check in its own goroutine, which relay.wait waits for, and returns a channel that closes when
// check ends.
func (r *relay) startClosure(ctx context.Context, check func(ctx context.Context)) <-chan struct{} {
	done := make(chan struct{})
	r.closing.Go(func() {
		defer close(done)
		check(ctx)
	})
	return done
}

// localSite is the closureSite of the controller's own pane of transition: its key is read through closureKey, and its
// transcript and context stamp are read from this machine.
func (r *relay) localSite(transition daemon.Transition) closureSite {
	return closureSite{
		key: func(ctx context.Context) (string, string, error) {
			return r.closureKey(ctx, transition)
		},
		files: stamp.OSFiles{},
		recent: func(_ context.Context, transcript, lastMessage string) (string, error) {
			return closureRecentText(transcript, lastMessage)
		},
	}
}

// judgeClosure asks the closure judge whether the conversation of a done transition is closed, and stores the verdict
// under the pane's id and change time, which site reads. With no store attached it reads and asks nothing. A pane with
// no id stores nothing without a call. A failed read, call or write is logged and stores nothing. The write ignores
// ctx's cancellation, so a stop that lands after a reply still stores it.
func (r *relay) judgeClosure(ctx context.Context, transition daemon.Transition, site closureSite) {
	writer := r.verdicts.Load()
	if writer == nil {
		return
	}
	id, changed, err := site.key(ctx)
	if err != nil {
		r.logger.ErrorContext(ctx, "read closure pane key", "pane", transition.PaneID, "error", err)
		return
	}
	if id == "" {
		return
	}
	changedAt, err := strconv.ParseInt(changed, 10, 64)
	if err != nil {
		r.logger.ErrorContext(ctx, "parse closure change time", "pane", transition.PaneID, "error", err)
		return
	}
	recent, err := site.recent(ctx, transition.Transcript, transition.LastMessage)
	if err != nil {
		r.logger.ErrorContext(ctx, "read closure transcript", "pane", transition.PaneID, "error", err)
		return
	}
	baseURL, env, err := r.accountOf(ctx, site.files, transition)
	if err != nil {
		r.logger.ErrorContext(ctx, "closure account", "pane", transition.PaneID, "error", err)
		return
	}
	verdict, err := r.closures.Closed(ctx, baseURL, env, recent)
	if err != nil {
		r.logger.ErrorContext(ctx, "closure judge", "pane", transition.PaneID, "error", err)
		return
	}
	err = (*writer).SetClosureVerdict(context.WithoutCancel(ctx), store.ClosureVerdict{
		Session: id, Changed: changedAt, Closed: verdict.Closed, Why: verdict.Why,
	}, r.clock())
	if err != nil {
		r.logger.ErrorContext(ctx, "store closure verdict", "pane", transition.PaneID, "error", err)
	}
}

// closureKey returns the pane's store id and change time through paneKeys when it is set, and through tmux otherwise.
func (r *relay) closureKey(ctx context.Context, transition daemon.Transition) (string, string, error) {
	if r.paneKeys != nil {
		return r.paneKeys(ctx, transition.Server, transition.PaneID)
	}
	return readPaneKey(ctx, transition.Server, transition.PaneID)
}

// readPaneKey reads pane's @orrery_id and @orrery_changed options on its tmux server, in one tmux invocation.
func readPaneKey(ctx context.Context, server tmuxctl.Server, pane string) (string, string, error) {
	client, err := tmuxClient(server)
	if err != nil {
		return "", "", err
	}
	values, err := client.PaneValues(ctx, pane, protocol.OptionID, protocol.OptionChanged)
	if err != nil {
		return "", "", fmt.Errorf("read pane %s key: %w", pane, err)
	}
	return values[0], values[1], nil
}

// closureRecentText returns the recent text of transcript, through lastMessage, its turn's last assistant message, as
// the summarizer reads it from this machine.
func closureRecentText(transcript, lastMessage string) (string, error) {
	excerpt, err := summary.ReadExcerpt(transcript, lastMessage)
	if err != nil {
		return "", fmt.Errorf("read transcript excerpt: %w", err)
	}
	return excerpt.Text, nil
}

// accountOf returns the base URL and env a call for transition runs under, resolved as the done judge resolves its
// account: the context stamp in effect for the transition's cwd under the relay's home, read through files, or else the
// transition's base URL, with that URL as the env. A stamp that cannot be read is an error, and no call is made.
func (r *relay) accountOf(
	ctx context.Context, files stamp.Files, transition daemon.Transition,
) (string, map[string]string, error) {
	found, err := stamp.Find(ctx, files, r.home, transition.Cwd)
	if err != nil {
		return "", nil, fmt.Errorf("find context stamp: %w", err)
	}
	if found.Folder != "" {
		return found.BaseURL(), found.Env, nil
	}
	baseURL := transition.BaseURL
	if baseURL == "" {
		return "", nil, nil
	}
	return baseURL, map[string]string{envAnthropicBaseURL: baseURL}, nil
}
