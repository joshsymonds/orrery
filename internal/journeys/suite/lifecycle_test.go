package suite

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/journeys"
)

// Hold two worlds at the same point after their real edits and before
// shutdown. They use identical sockets, database, device and session IDs.
func (r runner) controls(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	ready := make(chan string, 2)
	release := make(chan struct{})
	for _, mode := range []string{"kill", "guard"} {
		wg.Go(func() {
			name := "runtime-claude"
			if mode == "guard" {
				name = "runtime-codex"
			}
			held := false
			res, err := r.launch(ctx, name, mode, func() {
				held = true
				ready <- mode
				select {
				case <-release:
				case <-ctx.Done():
				}
			})
			if !held {
				cancel()
			}
			if mode == "kill" {
				if !errors.Is(err, errKilled) || res.Passed {
					t.Errorf("lost world did not fail at barrier: %v", err)
				}
			} else if err != nil || res.Passed || res.Failure != "unexpected provider access" || journeys.Verify(session("codex").Required, res.Checks) != nil {
				t.Errorf(
					"ignored provider exit did not invalidate an otherwise complete journey: %v %s",
					err,
					res.Failure,
				)
			}
		})
	}
	for range 2 {
		select {
		case <-ctx.Done():
			t.Error("worlds failed to overlap")
		case mode := <-ready:
			t.Logf("%s reached the live session barrier", mode)
		}
	}
	close(release)
	wg.Wait()
}
