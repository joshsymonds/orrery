package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"time"

	"github.com/joshsymonds/orrery/internal/closurejudge"
	"github.com/joshsymonds/orrery/internal/daemon"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/stamp"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/telemetry"
)

// verdictStore writes a closure verdict. *store.Store satisfies it.
type verdictStore interface {
	SetClosureVerdict(ctx context.Context, verdict store.ClosureVerdict, at time.Time) error
}

// closureSite is what a closure check reads of a pane. key returns the pane's store id and change time. files is the
// file system the context stamp and the transcript are read through, and recent renders the transcript's recent text
// through it. The controller's own panes read the controller's files, and a remote pane reads its host's.
type closureSite struct {
	key    func(ctx context.Context) (id, changed string, err error)
	files  stamp.Files
	recent func(ctx context.Context, transcript, lastMessage string) (string, error)
}

// newClosureJudge returns the judge of closed conversations, which asks claude for each verdict under the per-context
// models, and observes each verdict's prompt on metrics.
func newClosureJudge(
	claude string,
	models map[string]string,
	metrics *telemetry.Daemon,
	usage *ledger.Ledger, logger *slog.Logger,
) *closurejudge.Judge {
	return closurejudge.New(enginehost.NewHaiku(enginehost.HaikuConfig{Logger: logger,
		Claude: claude, Environ: os.Environ(), Metrics: metrics, Usage: usage,
	}), models)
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

// accountOf returns the base URL and env a call for transition runs under, resolved as the done judge resolves its
// account: the context stamp in effect for the transition's cwd under the relay's home, read through files, or else
// the transition's base URL, with that URL as the env. A stamp that cannot be read is an error, and no call is made.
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
