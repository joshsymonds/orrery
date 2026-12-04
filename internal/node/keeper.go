package node

import (
	"context"
	"errors"

	"github.com/joshsymonds/orrery/internal/holder"
)

// keptMessage is the log record an agent writes once a keeper has attached to a holder. Its session attribute names the
// session.
const keptMessage = "node: keeping holder"

// keeper is a keeper that runs: cancel ends it, and done closes once it has ended.
type keeper struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// keep starts the keeper of session id, unless a keeper already runs on it or a splice is open on it. The keeper runs until
// ctx ends, its holder ends, or a splice takes the session.
func (a *Agent) keep(ctx context.Context, id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.splices[id] > 0 || a.keepers[id] != nil {
		return
	}
	dir, err := a.holderOf(id)
	if err != nil {
		if !errors.Is(err, holder.ErrGone) {
			a.cfg.Logger.WarnContext(ctx, "node: find a holder to keep", "session", id, "err", err)
		}
		return
	}
	kctx, cancel := context.WithCancel(ctx)
	k := &keeper{cancel: cancel, done: make(chan struct{})}
	a.keepers[id] = k
	go a.runKeeper(kctx, id, dir, k)
}

// runKeeper keeps the holder in dir attached until k's context ends, the holder ends, or a later attach replaces the keeper.
func (a *Agent) runKeeper(ctx context.Context, id, dir string, k *keeper) {
	defer close(k.done)
	defer k.cancel()
	defer a.forget(id, k)
	kept, err := holder.Keep(ctx, dir, a.cfg.Scope)
	if err != nil {
		if ctx.Err() == nil && !errors.Is(err, holder.ErrGone) {
			a.cfg.Logger.WarnContext(ctx, "node: keep a holder", "session", id, "err", err)
		}
		return
	}
	a.cfg.Logger.InfoContext(ctx, keptMessage, "session", id)
	<-kept.Done()
	if err = kept.Err(); err != nil {
		a.cfg.Logger.WarnContext(ctx, "node: keeper ended", "session", id, "err", err)
	}
}

// forget drops k as the keeper of session id, if it still is one.
func (a *Agent) forget(id string, k *keeper) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.keepers[id] == k {
		delete(a.keepers, id)
	}
}

// beginSplice opens a splice on session id. It ends the session's keeper, if one runs, and returns once that keeper has
// ended, so that the keeper's attach never replaces the splice's.
func (a *Agent) beginSplice(id string) {
	a.mu.Lock()
	a.splices[id]++
	k := a.keepers[id]
	delete(a.keepers, id)
	a.mu.Unlock()
	if k != nil {
		k.cancel()
		<-k.done
	}
}

// endSplice closes a splice on session id, and then keeps the session's holder attached again.
func (a *Agent) endSplice(ctx context.Context, id string) {
	a.releaseSplice(id)
	a.keep(ctx, id)
}

// releaseSplice closes a splice on session id without keeping the session's holder attached, so that a splice that found the
// holder unattachable does not attach it again.
func (a *Agent) releaseSplice(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.splices[id]--
	if a.splices[id] == 0 {
		delete(a.splices, id)
	}
}
