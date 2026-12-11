// Package startctx marks the context of orreryd's start. Begin marks a context as the start's and returns the Start that
// ends the mark; Starting reports whether a context is still marked, and Leave unmarks one for work the start spawns that
// must wait for its host as it does outside the start. Ready ends the start for every context that carries it, so a
// context derived before Ready is not Starting after it. The package imports only the standard library.
package startctx

import (
	"context"
	"sync/atomic"
)

// startKey is the context key Begin marks a context with, and Leave unmarks it with.
type startKey struct{}

// Start is the orreryd start that Begin marked a context with. It is Starting until Ready is called on it.
type Start struct {
	ready atomic.Bool
}

// Begin returns ctx marked as orreryd's start, and the Start that ends the mark. Contexts derived from the returned context,
// including those made with context.WithoutCancel, carry the mark and its Start.
func Begin(ctx context.Context) (context.Context, *Start) {
	s := &Start{}
	return context.WithValue(ctx, startKey{}, s), s
}

// Ready ends the start. Each context that carries s is not Starting from then on, including contexts derived from the
// marked context before Ready was called. Ready is idempotent and safe to call concurrently.
func (s *Start) Ready() {
	s.ready.Store(true)
}

// Starting reports whether ctx carries a Begin mark whose Start has not had Ready called, and that Leave has not unmarked.
func Starting(ctx context.Context) bool {
	s, ok := ctx.Value(startKey{}).(*Start)
	return ok && s != nil && !s.ready.Load()
}

// Leave returns a context that keeps ctx's values and cancellation, with the start mark removed, so Starting reports false
// for it. Work the start spawns runs on it, so that it waits for its host as it does outside the start.
func Leave(ctx context.Context) context.Context {
	return context.WithValue(ctx, startKey{}, (*Start)(nil))
}
